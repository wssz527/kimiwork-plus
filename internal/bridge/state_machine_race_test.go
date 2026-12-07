package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/ledger"
)

func readSSEFrame(r *bufio.Reader) (string, error) {
	var frame strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		if line == "\n" {
			return frame.String(), nil
		}
		frame.WriteString(line)
	}
}

func TestStateCacheAndSSEConsistencyRace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	store, err := core.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := NewRuntime(dir, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: store, StateDir: dir, OnConfig: gateway.Apply}
	s.SetGateway(gateway)
	native := &Native{service: s}
	s.OnClose = native.Close
	watchStopped := make(chan struct{})
	native.startBackground(func(ctx context.Context) { <-ctx.Done(); close(watchStopped) })
	if err := s.Start("0"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 32}}
	defer client.CloseIdleConnections()
	request := func(ctx context.Context, method, path string, payload []byte, headers map[string]string) (*http.Response, error) {
		r, err := http.NewRequestWithContext(ctx, method, s.Endpoint.URL+path, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		r.Header.Set("Authorization", "Bearer "+s.Endpoint.Key)
		if method == http.MethodPost {
			r.Header.Set("Origin", s.Endpoint.URL)
			r.Header.Set("Content-Type", "application/json")
		}
		for key, value := range headers {
			r.Header.Set(key, value)
		}
		return client.Do(r)
	}
	for _, path := range []string{"/api/state", "/api/events?token=" + s.Endpoint.Key, "/api/events?key=" + s.Endpoint.Key} {
		r := httptest.NewRequest(http.MethodGet, s.Endpoint.URL+path, nil)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s returned %d", r.URL.Path, w.Code)
		}
	}
	type stream struct {
		body   io.ReadCloser
		reader *bufio.Reader
		cancel context.CancelFunc
	}
	streams := make([]stream, 0, eventLimit)
	defer func() {
		for _, stream := range streams {
			stream.cancel()
			_ = stream.body.Close()
		}
	}()
	for i := 0; i < eventLimit; i++ {
		streamCtx, stopStream := context.WithCancel(ctx)
		res, err := request(streamCtx, http.MethodGet, "/api/events", nil, map[string]string{"Last-Event-ID": "0"})
		if err != nil {
			stopStream()
			t.Fatal(err)
		}
		reader := bufio.NewReader(res.Body)
		streams = append(streams, stream{res.Body, reader, stopStream})
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" || res.Header.Get("X-Accel-Buffering") != "no" || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("stream headers: %d %v", res.StatusCode, res.Header)
		}
		hello, err := readSSEFrame(reader)
		if err != nil || !strings.HasPrefix(hello, "retry: 3000\nid: ") || !strings.Contains(hello, "\nevent: hello\ndata: ") || !strings.Contains(hello, `"buildId"`) {
			t.Fatalf("hello frame %q: %v", hello, err)
		}
		resync, err := readSSEFrame(reader)
		if err != nil || !strings.Contains(resync, `"topics":["resync"]`) {
			t.Fatalf("resync frame %q: %v", resync, err)
		}
	}
	limited, err := request(ctx, http.MethodGet, "/api/events", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	limitBody, err := io.ReadAll(limited.Body)
	_ = limited.Body.Close()
	if err != nil || limited.StatusCode != 503 || !bytes.Contains(limitBody, []byte(`"events_limit_reached"`)) {
		t.Fatalf("limit response: %d %s, %v", limited.StatusCode, limitBody, err)
	}
	var readers sync.WaitGroup
	updates := make(chan stateEvent, 128)
	for i, stream := range streams {
		readers.Go(func() {
			var last uint64
			for {
				frame, err := readSSEFrame(stream.reader)
				if err != nil {
					return
				}
				_, raw, ok := strings.Cut(frame, "\ndata: ")
				var event stateEvent
				if !ok || json.Unmarshal([]byte(raw), &event) != nil || event.Version < last || strings.Contains(frame, s.Endpoint.Key) {
					t.Errorf("invalid state frame: %s", frame)
					return
				}
				last = event.Version
				if i == 0 {
					select {
					case updates <- event:
					case <-ctx.Done():
						return
					}
				} else if i%3 == 0 {
					stream.cancel()
					return
				}
			}
		})
	}
	getState := func(tag string) (stateSnapshot, error) {
		res, err := request(ctx, http.MethodGet, "/api/state", nil, map[string]string{"If-None-Match": tag})
		if err != nil {
			return stateSnapshot{}, err
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		current := res.Header.Get("ETag")
		version, versionErr := strconv.ParseUint(res.Header.Get("X-State-Version"), 10, 64)
		if versionErr != nil || err != nil || res.Header.Get("Cache-Control") != "no-store" {
			return stateSnapshot{}, fmt.Errorf("bad state headers: %v", res.Header)
		}
		switch res.StatusCode {
		case http.StatusNotModified:
			if current != tag || len(body) != 0 {
				return stateSnapshot{}, fmt.Errorf("304 for %s with validator %s and %d body bytes", tag, current, len(body))
			}
		case http.StatusOK:
			if hashETag("s", body) != current || !json.Valid(body) {
				return stateSnapshot{}, fmt.Errorf("invalid snapshot JSON or validator %s", current)
			}
		default:
			return stateSnapshot{}, fmt.Errorf("status %d: %s", res.StatusCode, body)
		}
		return stateSnapshot{version: version, etag: current, body: body}, nil
	}
	var polls sync.WaitGroup
	for i := 0; i < 16; i++ {
		polls.Go(func() {
			var tag string
			var version uint64
			for j := 0; j < 12; j++ {
				if j%3 == 0 {
					tag = ""
				}
				snap, err := getState(tag)
				if err != nil || snap.version < version {
					t.Errorf("snapshot version %d after %d: %v", snap.version, version, err)
					return
				}
				tag, version = snap.etag, snap.version
			}
		})
	}
	for i := 0; i < 9; i++ {
		_, rev, err := store.Read()
		if err != nil {
			t.Fatal(err)
		}
		var path string
		in := core.Document{"revision": rev}
		switch i % 3 {
		case 0:
			path, in["models"] = "/api/models", []any{}
		case 1:
			path, in["connections"] = "/api/connections", []any{}
		case 2:
			path = "/api/translation"
			in["enabled"] = i != 5
		}
		body, _ := json.Marshal(in)
		res, err := request(ctx, http.MethodPost, path, body, nil)
		if err != nil {
			t.Fatal(err)
		}
		result, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("write %s: %d %s", path, res.StatusCode, result)
		}
	}
	polls.Wait()
	_, rev, _ := store.Read()
	if _, _, err := store.Update(rev, func(d core.Document) error { d[core.AutoTakeoverKey] = false; return nil }); err != nil {
		t.Fatal(err)
	}
	final, err := getState("")
	if err != nil {
		t.Fatal(err)
	}
	conditional, err := getState(final.etag)
	if err != nil || len(conditional.body) != 0 {
		t.Fatalf("current snapshot was not reusable: %+v, %v", conditional, err)
	}
	fresh, err := s.State()
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(fresh)
	if !bytes.Equal(append(encoded, '\n'), final.body) {
		t.Fatal("cached JSON differs from a fresh state after writes")
	}
	s.HotpatchApplied([]string{"frontend"})
	for {
		select {
		case event := <-updates:
			if event.Version >= final.version && event.ETag == final.etag && slices.Contains(event.Topics, "hotpatch") && event.ReloadUI != nil && *event.ReloadUI {
				goto caughtUp
			}
		case <-ctx.Done():
			t.Fatal("stream did not reach the final state and hotpatch event")
		}
	}
caughtUp:
	started := time.Now()
	deadline, finish := context.WithTimeout(context.Background(), 2*time.Second)
	defer finish()
	if err := s.Close(deadline); err != nil || time.Since(started) >= 500*time.Millisecond {
		t.Fatalf("close took %v: %v", time.Since(started), err)
	}
	readers.Wait()
	select {
	case <-watchStopped:
	default:
		t.Fatal("native worker remained running after Service.Close")
	}
}

func TestAutoSyncOperationSlotStateMachineRace(t *testing.T) {
	h := newAutoSyncHarness(t, false, autoSyncGatewayDoc())
	n := h.n
	h.set(func(h *autoSyncHarness) { h.running, h.managed = true, true })
	n.autoTakeover = newAutoTakeoverCoordinator(n)
	n.autoTakeover.managedPID = func(context.Context) int { return 1 }
	n.autoSync.debounce = 800 * time.Millisecond
	base := h.doc(t)
	next := cloneDocument(base)
	next["models"] = append(core.Rows(next["models"]), autoSyncModel("gpt-new", "New"))
	n.autoSync.schedule("/api/models", base, next)
	n.autoSync.mu.Lock()
	firstTimer := n.autoSync.timer
	n.autoSync.mu.Unlock()
	for i := 0; i < 20; i++ {
		n.autoSync.kickIfReady()
	}
	n.autoSync.mu.Lock()
	sameTimer := firstTimer != nil && firstTimer == n.autoSync.timer
	n.autoSync.mu.Unlock()
	if !sameTimer || h.counts() != 0 {
		t.Fatal("watch kicks interrupted an active debounce window")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	rng := rand.New(rand.NewPCG(91, 42))
	var workers sync.WaitGroup
	for i := 0; i < 200; i++ {
		action := rng.IntN(7)
		workers.Go(func() {
			switch action {
			case 0:
				n.autoSync.schedule("/api/models", base, next)
			case 1:
				n.autoSync.kickIfReady()
			case 2, 3, 4:
				kind := []string{"connect-kimi", "account-switch", "disconnect-models"}[action-2]
				id, err := n.beginOperation(ctx, kind)
				if err == nil {
					n.mu.Lock()
					owned := n.operation["id"] == id && n.operation["state"] == "running"
					n.mu.Unlock()
					if !owned {
						t.Error("a concurrent worker displaced a running manual operation")
					}
					n.finishOperation(id, "done", nil, nil)
				}
			case 5:
				n.autoTakeover.observe(ctx, []int{1}, true, kimi.Installation{})
			case 6:
				_ = n.State()
			}
		})
	}
	for i := 0; i < 100; i++ {
		workers.Go(func() { _ = n.State() })
	}
	complete := make(chan struct{})
	go func() { workers.Wait(); close(complete) }()
	select {
	case <-complete:
	case <-ctx.Done():
		t.Fatal("operation and state readers did not drain")
	}
	if err := n.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if n.isOperationRunning() {
		t.Fatal("close left an operation in the running slot")
	}
}

func TestWorkUsageIncrementalEquivalenceProperty(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "runtime", "kimi-code", "home", "sessions")
	now := time.Now().UnixMilli()
	usage := [2]*ledger.Ledger{}
	collectors := [2]*workUsageCollector{}
	for i := range collectors {
		dir := filepath.Join(t.TempDir(), "state")
		store, err := core.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		usage[i], err = ledger.New(ledger.Options{File: filepath.Join(dir, "usage", "ledger.jsonl"), Now: func() int64 { return now }})
		if err != nil {
			t.Fatal(err)
		}
		collectors[i] = newWorkUsageCollector(dir, home, usage[i], store, nil)
		collectors[i].now = func() int64 { return now }
	}
	rng := rand.New(rand.NewPCG(18, 42))
	appendLine := func(file, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(text); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for step := 0; step < 75; step++ {
		now += int64(rng.IntN(2000) + 1)
		session := filepath.Join(root, fmt.Sprint(rng.IntN(7)), "agents", "main")
		wire := filepath.Join(session, "wire.jsonl")
		line := fmt.Sprintf(`{"type":"usage.record","agentId":"main","model":"k3-agent","time":%d,"usage":{"inputOther":4,"output":2}}`, now)
		switch rng.IntN(7) {
		case 0:
			appendLine(wire, "\n"+line+"\n")
		case 1:
			appendLine(wire, "\n"+line)
		case 2:
			appendLine(wire, "\n")
		case 3:
			if err := os.Remove(wire); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		case 4:
			for _, c := range collectors {
				c.MarkCleared(nil, "UTC")
			}
		case 5, 6:
			for _, l := range usage {
				in, out := int64(4), int64(2)
				l.Record(ledger.Entry{OperationID: fmt.Sprint(step), Source: "gateway", At: now, Status: "completed", ModelID: optional("k3-agent"), InputTokens: &in, OutputTokens: &out})
			}
			appendLine(wire, "\n"+line+"\n")
		}
		collectors[0].SyncBackground()
		collectors[0].Sync()
		collectors[1].dirCache = nil
		collectors[1].Sync()
		if a, b := usage[0].Records(), usage[1].Records(); !reflect.DeepEqual(a, b) {
			t.Fatalf("step %d changed imported records: got %d, want %d", step, len(a), len(b))
		}
	}
	c := collectors[0]
	c.Flush()
	before, err := os.Stat(c.cursorPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		c.SyncBackground()
	}
	c.Flush()
	after, err := os.Stat(c.cursorPath)
	if err != nil || !sameFileVersion(before, after) {
		t.Fatal("a no-op scan rewrote the cursor")
	}
}

func TestDiagnosticsIncludeNativeDispatchActions(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "native.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, declaration := range file.Decls {
		fn, ok := declaration.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Action" {
			continue
		}
		for _, statement := range fn.Body.List {
			dispatch, ok := statement.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			for _, node := range dispatch.Body.List {
				for _, action := range node.(*ast.CaseClause).List {
					var name string
					switch value := action.(type) {
					case *ast.BasicLit:
						name, _ = strconv.Unquote(value.Value)
					case *ast.Ident:
						if value.Name == "recoverIntegrationAction" {
							name = recoverIntegrationAction
						}
					}
					if name == "" || diagnosticAction(name) != name {
						t.Errorf("native action missing from diagnostics: %v", action)
					}
				}
			}
			for _, stage := range []string{diagnosticStageRedetect, diagnosticStageCompatibility, diagnosticStageTakeover} {
				if diagnosticStage(stage) != stage {
					t.Errorf("recovery stage missing from diagnostics: %s", stage)
				}
			}
			if diagnosticAction("rebind-conversations") != "rebind-conversations" {
				t.Error("conversation rebind action missing from diagnostics")
			}
			return
		}
	}
	t.Fatal("Native.Action dispatch not found")
}
