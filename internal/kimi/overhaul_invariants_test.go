package kimi

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"
)

func TestCompatCacheInvalidation_Property(t *testing.T) {
	SetCompatRulesOverride(nil)
	t.Cleanup(func() { SetCompatRulesOverride(nil) })
	main, err := os.ReadFile("testdata/fixtures/bundle-0.js")
	if err != nil {
		t.Fatal(err)
	}
	archive := buildTestAsar(t, map[string]string{
		"package.json":                       `{"version":"3.2.29"}`,
		EntryPath:                            string(main),
		"out/preload/preload-kimi-agent.mjs": `contextBridge.exposeInMainWorld("fixtureAgent",{getUserProfile:()=>{},byokSources:{list:()=>{}}})`,
		"out/preload/preload-claw.mjs":       `contextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{},preview:()=>{},save:()=>{}}})`,
	})
	state, work := t.TempDir(), t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(state, compatCacheName)
	store := filepath.Join(work, NativeWorkStore)
	options := CompatibilityOptions{Installation: Installation{Archive: archive}, WorkHome: work, StateDir: state}
	check := func() CompatibilityReport {
		t.Helper()
		report, contract := CheckCompatibility(context.Background(), options)
		if report.ArchiveSHA256 == "" || !cacheableContract(contract) {
			t.Fatalf("fixture produced an uncacheable result: %+v", contract)
		}
		return report
	}
	readDisk := func() []byte {
		t.Helper()
		data, err := os.ReadFile(cache)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	first := check()
	original := readDisk()
	if first.Checks.AccountAPI.GetUserProfile {
		t.Fatal("unknown preload alias passed before the override")
	}
	if err := os.WriteFile(store, []byte(`{"v":3,"accounts":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if fresh := check(); fresh.Checks.StoreFormat.Format != StoreFormatAccounts || !bytes.Equal(original, readDisk()) {
		t.Fatal("mutable store format was cached with the official archive")
	}
	SetCompatRulesOverride(&CompatRulesOverride{ExtraAgentAPISymbols: []string{"fixtureAgent"}})
	if updated := check(); !updated.Checks.AccountAPI.GetUserProfile || updated.ArchiveSHA256 != first.ArchiveSHA256 || bytes.Equal(original, readDisk()) {
		t.Fatal("compatibility rule change was hidden by the cache")
	}
	clearMemory := func() {
		compatProbes.Lock()
		defer compatProbes.Unlock()
		for key := range compatProbes.entries {
			if key.stateDir == state {
				delete(compatProbes.entries, key)
			}
		}
	}
	clearMemory()
	if err := os.WriteFile(cache, []byte(`{"Schema":1,"Digest":"broken"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if refreshed := check(); !refreshed.Checks.AccountAPI.GetUserProfile || bytes.Contains(readDisk(), []byte("broken")) {
		t.Fatal("corrupt disk cache was not rebuilt")
	}
	info, err := os.Stat(archive)
	if err != nil {
		t.Fatal(err)
	}
	newTime := info.ModTime().Add(time.Second)
	if err := os.Chtimes(archive, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	before := check()
	if before.ArchiveSHA256 != first.ArchiveSHA256 {
		t.Fatal("touching the file changed its content hash")
	}
	if err := os.Truncate(archive, info.Size()+1); err != nil {
		t.Fatal(err)
	}
	if after := check(); after.ArchiveSHA256 == before.ArchiveSHA256 {
		t.Fatal("archive size and content change failed to invalidate the cache")
	}
}

func TestControllerGenerationAndHostRace(t *testing.T) {
	h := newAccountHarness(t)
	h.writeConfig(t, accountConfigFixture("original", "old-access", "old-refresh"))
	h.page.put("kimi-1", "msh_user_id", "original")
	h.page.runtimeWatch, h.page.runtimeTransition = true, true
	h.page.onActivation = func() {
		h.writeConfig(t, accountConfigFixture("target", "new-access", "new-refresh"))
	}
	_, toPage := io.Pipe()
	fromPage, pageWriter := io.Pipe()
	pipe := NewPipe(fromPage, toPage)
	defer pageWriter.Close()
	defer pipe.Dispose()
	host := NewHost(pipe, InjectionOptions{Payload: testPayload, Revision: "race"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	var workers sync.WaitGroup
	workers.Go(func() {
		<-start
		for range 20 {
			_ = h.controller.Reconcile()
		}
	})
	workers.Go(func() {
		<-start
		activation, err := h.controller.ActivateAccount(ctx, AccountSession{SchemaVersion: 1, UserID: "target",
			KimiWeb: map[string]any{"userId": "target", "accessToken": "new-access"}})
		if err != nil || !activation.Verified {
			t.Errorf("concurrent activation: %+v, %v", activation, err)
		}
	})
	workers.Go(func() { <-start; host.WithdrawAll(ctx) })
	for range 8 {
		workers.Go(func() {
			<-start
			if _, err := pipe.Send(ctx, "Runtime.enable", nil, "", time.Second); !errors.Is(err, ErrPipeClosed) {
				t.Errorf("send during shutdown: %v", err)
			}
		})
	}
	workers.Go(func() { <-start; pipe.Dispose() })
	close(start)
	done := make(chan struct{})
	go func() { workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("concurrent operations stalled")
	}
	host.DetachAll(ctx)
	if account := AccountScope(h.home); account != sha256Hex("target") {
		t.Fatal("an obsolete generation replaced the activated account")
	}
}

func TestPipeClosesAtFrameLimitWithoutTerminator(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	_, output := io.Pipe()
	pipe := NewPipe(reader, output)
	defer pipe.Dispose()
	go func() { _, _ = writer.Write(bytes.Repeat([]byte{'x'}, MaxFrameBytes+1)) }()
	select {
	case <-pipe.Done():
		if _, reason := pipe.Closed(); reason != ErrMessageTooLarge.Error() {
			t.Fatalf("wrong closure reason: %s", reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unterminated oversized frame did not close the pipe")
	}
	frame := append(bytes.Repeat([]byte{'x'}, MaxFrameBytes-1), 0)
	if result, err := readCDPFrame(bufio.NewReader(bytes.NewReader(frame))); err != nil || len(result) != MaxFrameBytes-1 {
		t.Fatalf("largest valid frame failed: %d, %v", len(result), err)
	}
}

func TestByokGatewayOwnershipExpression(t *testing.T) {
	for _, tc := range []struct {
		url   string
		valid bool
	}{
		{"http://127.0.0.1:43117/v1", true},
		{"http://[::1]:43117/v1/models/api.json/", true},
		{"http://localhost:43117/v1/", true},
		{"http://localhost:43117/other", false},
		{"http://localhost:43117/v1?redirect=external", false},
		{"http://localhost:70000/v1", false},
		{"http://127.0.0.1.example:43117/v1", false},
	} {
		vm := goja.New()
		value, err := vm.RunString(jsByokGatewayOwnership + "\nloopback(" + quoteJS(tc.url) + ")")
		if err != nil || value.ToBoolean() != tc.valid {
			t.Errorf("ownership for %q: %v, %v", tc.url, value, err)
		}
	}
}
