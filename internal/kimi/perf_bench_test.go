package kimi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func benchmarkWrite(b *testing.B, path string, data []byte) {
	b.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkReadAsarEntry_SingleVsHandle(b *testing.B) {
	files := make(map[string]string, 500)
	for i := 0; i < 500; i++ {
		files[fmt.Sprintf("out/%03d.js", i)] = "const ok = true;"
	}
	archive := buildTestAsar(b, files)
	entries := []string{"out/000.js", "out/100.js", "out/200.js", "out/300.js", "out/400.js"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		handle, err := openAsar(archive)
		if err != nil {
			b.Fatal(err)
		}
		for _, entry := range entries {
			if _, err := handle.ReadEntry(entry); err != nil {
				_ = handle.file.Close()
				b.Fatal(err)
			}
		}
		if err := handle.file.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func benchmarkOfficialPackage(b *testing.B) CompatibilityOptions {
	b.Helper()
	source, err := os.ReadFile("testdata/fixtures/bundle-0.js")
	if err != nil {
		b.Fatal(err)
	}
	files := map[string]string{
		"package.json":                       `{"version":"3.2.29"}`,
		EntryPath:                            string(source) + "\n/*" + strings.Repeat("a", 10<<20) + "*/",
		"out/preload/preload-kimi-agent.mjs": `contextBridge.exposeInMainWorld("kimiAgentAPI",{getUserProfile:()=>{},byokSources:{list:()=>{}}})`,
		"out/preload/preload-claw.mjs":       `contextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{},preview:()=>{},save:()=>{}}})`,
	}
	for i := 0; i < 12000; i++ {
		files[fmt.Sprintf("out/fixture/%05d.js", i)] = "x"
	}
	archive := buildTestAsar(b, files)
	if err := os.Truncate(archive, 200<<20); err != nil {
		b.Fatal(err)
	}
	workHome := b.TempDir()
	benchmarkWrite(b, filepath.Join(workHome, NativeWorkStore), []byte(`{"v":3,"accounts":{}}`))
	benchmarkWrite(b, filepath.Join(filepath.Dir(archive), "resources", "daimon-bundle", "bundle.json"), []byte(`{"version":"1.0.14","kernelCommit":"303f4196e"}`))
	return CompatibilityOptions{Installation: Installation{Archive: archive, Version: "3.2.29"}, WorkHome: workHome}
}

func BenchmarkReadOfficialFingerprint_Hot(b *testing.B) {
	opts := benchmarkOfficialPackage(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if got := ReadOfficialFingerprint(opts.Installation, opts.WorkHome); got.OfficialVersion != "3.2.29" || got.KernelCommit == "" {
			b.Fatalf("unexpected fingerprint: %+v", got)
		}
	}
}

func BenchmarkCheckCompatibility_CacheHit(b *testing.B) {
	opts := benchmarkOfficialPackage(b)
	ctx := context.Background()
	_, want := CheckCompatibility(ctx, opts)
	if want.SHA256 == "" || want.State == StateUnavailable {
		b.Fatalf("fixture is unavailable: %+v", want)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		report, result := CheckCompatibility(ctx, opts)
		if result.State != want.State || report.ArchiveSHA256 != want.SHA256 || report.Checks.StoreFormat.Format != StoreFormatAccounts {
			b.Fatalf("unexpected compatibility: %+v", report)
		}
	}
}

func BenchmarkCheckCompatibility_ColdCombined(b *testing.B) {
	opts := benchmarkOfficialPackage(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		info, err := os.Stat(opts.Installation.Archive)
		if err != nil {
			b.Fatal(err)
		}
		next := info.ModTime().Add(1e9)
		if err := os.Chtimes(opts.Installation.Archive, next, next); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		report, _ := CheckCompatibility(ctx, opts)
		launch := InspectLaunchContract(ctx, ProbeOptions{Archive: opts.Installation.Archive})
		if report.ArchiveSHA256 == "" || launch.State == "" {
			b.Fatalf("unexpected compatibility: %+v, launch: %+v", report, launch)
		}
	}
}

func BenchmarkProbeWorkCapabilities_CacheHit(b *testing.B) {
	archive := filepath.Join(b.TempDir(), "app.asar")
	bundle := filepath.Join(filepath.Dir(archive), "resources", "daimon-bundle")
	benchmarkWrite(b, filepath.Join(bundle, "bundle.json"), []byte(`{"version":"1.0.14","kernelCommit":"303f4196e"}`))
	benchmarkWrite(b, filepath.Join(bundle, filepath.FromSlash(capabilityKernel)), make([]byte, 16<<20))
	install := Installation{Archive: archive, Version: "3.2.29"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if got := ProbeWorkCapabilities(install); got.State != "inspected" {
			b.Fatalf("unexpected capabilities: %+v", got)
		}
	}
}

func benchmarkManagedStore(b *testing.B, accounts, models int) (string, string, string) {
	b.Helper()
	const gateway = "http://127.0.0.1:9100/v1"
	state := b.TempDir()
	home := filepath.Join(state, "work")
	scope := sha256Hex("benchmark-account")
	rows := make([]map[string]any, models)
	for i := range rows {
		rows[i] = map[string]any{"alias": fmt.Sprintf("model-%03d", i), "model": fmt.Sprintf("upstream-%03d", i)}
	}
	all := make(map[string]any, accounts)
	for i := range accounts {
		key := sha256Hex(fmt.Sprintf("benchmark-account-%d", i))
		if i == accounts-1 {
			key = scope
		}
		all[key] = map[string]any{"sources": []any{map[string]any{
			"kind": "kth", "id": "byok-kth", "registryUrl": gateway + "/models/api.json", "models": rows,
			"providers": []any{map[string]any{"baseUrl": gateway, "models": rows}},
		}}}
	}
	data, err := json.Marshal(map[string]any{"v": 3, "accounts": all})
	if err != nil {
		b.Fatal(err)
	}
	benchmarkWrite(b, filepath.Join(home, NativeWorkStore), data)
	benchmarkWrite(b, filepath.Join(home, NativeWorkConfig), []byte(`{"credentials":{"kimiWeb":{"userId":"benchmark-account"}}}`))
	return state, home, scope
}

func BenchmarkNativeReadback_Hot(b *testing.B) {
	state, home, scope := benchmarkManagedStore(b, 1, 100)
	native, err := NewNativeIntegration(state, home, "bench")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if got := native.ReadbackMode(scope, IntegrationModeGateway, ""); !got.StorePresent || !got.ConfigPresent {
			b.Fatalf("unexpected readback: %+v", got)
		}
	}
}

func BenchmarkHasActiveManagedStoreSources_Hot(b *testing.B) {
	state, home, scope := benchmarkManagedStore(b, 1, 100)
	if AccountScope(home) != scope {
		b.Fatal("fixture must resolve current account")
	}
	controller := &Controller{settings: ControllerSettings{StateDir: state, UserDataDir: state, KimiHome: home, GatewayURL: "http://127.0.0.1:9100/v1"}}
	b.Run("Active", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, verified := controller.HasActiveManagedStoreSources(); !verified {
				b.Fatal("fixture must resolve managed store")
			}
		}
	})
	b.Run("Managed", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = controller.HasManagedModelSources()
		}
	})
}

func BenchmarkDirectGatewayRemains_Hot(b *testing.B) {
	_, home, scope := benchmarkManagedStore(b, 50, 1)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !DirectGatewayRemains(home, scope, "http://127.0.0.1:9100/v1") {
			b.Fatal("fixture gateway not detected")
		}
	}
}
