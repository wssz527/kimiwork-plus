package bridge

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

func TestTuningResetRefusesConflictBeforeRestoringContext(t *testing.T) {
	s, rt, _, dir := newV12TestService(t)
	p, err := newIsolatedTestPolicies(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := p.subagents.ConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[image]\nmax_edge_px = 1600\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.saveNativeContext(p, core.Document{"policy": core.Document{"mode": "custom", "triggerRatio": 0.75}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, rev, _ := s.Store.Read()
	if core.Object(rt.State()["connections"])["restartRequired"] != false {
		t.Fatal("native-only policy requested a gateway restart")
	}
	result, err := s.saveNativeKernelTuning(p, core.Document{"resetAll": true, "revision": rev})
	if err != nil {
		t.Fatal(err)
	}
	if core.Object(result.(core.Document)["kernelTuning"])["status"] != kimi.NativeStateConflict {
		t.Fatal(result)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("partial reset on conflicting TOML")
	}
	if _, actual, _ := s.Store.Read(); actual != rev {
		t.Fatal("unexpected gateway write")
	}
}

func TestConfigureRevertsOnlyManagedTuningWhenRemoved(t *testing.T) {
	p, err := newIsolatedTestPolicies(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := p.subagents.ConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := "[image]\nread_byte_budget = 260000\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	d := core.Document{"context": core.Document{"mode": "custom", "triggerRatio": 0.75}, "kernelTuning": core.Document{"imageMode": "custom", "imageMaxEdgePx": 1500}}
	if err := p.Configure(d); err != nil {
		t.Fatal(err)
	}
	if p.context.State().State != kimi.NativeStateFileApplied || p.kernelTuning.State().State != kimi.NativeStateFileApplied {
		t.Fatal("expected both policies applied")
	}
	if err := p.Configure(core.Document{}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != original {
		t.Fatalf("restore changed existing TOML %q, %v", got, err)
	}
}
