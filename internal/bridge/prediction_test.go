package bridge

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

func TestPredictionSavedOptInAfterWorkStartup(t *testing.T) {
	archive := os.Getenv("KWP_TEST_WORK_ASAR")
	if archive == "" {
		t.Skip("requires the verified Work installation")
	}
	f := newTakeoverFixture(t, true)
	s := f.n.controller.Settings()
	s.Installation = kimi.Installation{Archive: archive, Platform: runtime.GOOS, Version: "3.2.35", Application: kimi.ExecutableCandidates(archive, runtime.GOOS)[0]}
	if err := f.n.controller.Configure(s); err != nil {
		t.Fatal(err)
	}
	_, rev, err := f.n.service.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.n.service.Store.Update(rev, func(d core.Document) error {
		d[core.PromptPredictionKey] = core.Document{"enabled": true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.c.attemptedSig, f.c.lastAttemptAt = "starting", f.now
	f.n.refreshPredictionAvailability()
	if f.n.controller.Settings().PromptPrediction || f.c.attemptedSig != "starting" {
		t.Fatal("prediction enabled before Work was ready")
	}
	dir := filepath.Join(f.home, "runtime", "kimi-code", "home")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[models]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.home, kimi.NativeWorkConfig), []byte(`{"credentials":{"kimiWeb":{"userId":"test-account"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	f.n.refreshPredictionAvailability()
	if !f.n.controller.Settings().PromptPrediction {
		t.Fatalf("opt-in not restored: %s", f.n.controller.PredictionUnavailableReason())
	}
	if f.c.attemptedSig != "" || !f.c.lastAttemptAt.IsZero() {
		t.Fatal("startup attempt still blocks prediction takeover")
	}
	f.c.attemptedSig, f.c.lastAttemptAt = "ready", f.now
	f.n.refreshPredictionAvailability()
	config := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(config, nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.n.refreshPredictionAvailability()
	if err := os.WriteFile(config, []byte("[models]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.n.refreshPredictionAvailability()
	if f.c.attemptedSig != "ready" || f.c.lastAttemptAt.IsZero() || !f.n.controller.Settings().PromptPrediction {
		t.Fatal("temporary config change lost prediction or rearmed the same takeover")
	}
}

func TestPredictionPreferenceExplicitAndIndependent(t *testing.T) {
	svc, _, _, _ := newV12TestService(t)
	_, state := v12Request(t, svc, http.MethodGet, "/api/state", nil)
	pref := core.Object(state[core.PromptPredictionKey])
	if pref["enabled"] != false || pref["available"] != false {
		t.Fatal("unknown Work must default to inactive")
	}
	post := func(body core.Document) (int, core.Document) {
		return v12Request(t, svc, http.MethodPost, "/api/prompt-prediction", body)
	}
	if code, _ := post(core.Document{"enabled": true}); code != 409 {
		t.Fatal(code)
	}
	if code, _ := post(core.Document{"enabled": "true", "revision": state["revision"]}); code == 200 {
		t.Fatal("invalid preference accepted")
	}
	_, res := v12Request(t, svc, http.MethodPost, "/api/sidebar-menu", core.Document{"enabled": true, "revision": state["revision"]})
	rev := core.Object(res["state"])["revision"]
	code, res := post(core.Document{"enabled": true, "revision": rev})
	if code != 200 || res["syncRequired"] != false || core.Object(core.Object(res["state"])[core.PromptPredictionKey])["enabled"] != true {
		t.Fatalf("save = %d", code)
	}
	if code, _ := post(core.Document{"enabled": false, "revision": rev}); code != 409 {
		t.Fatal("stale write accepted")
	}
	d, saved, err := svc.Store.Read()
	if err != nil || !core.PromptPrediction(d) || !core.ReadSidebarMenuSettings(d).Enabled {
		t.Fatal("unrelated setting changed")
	}
	portable := core.SanitizeBackupConfig(d)
	if !core.SummarizeBackup(core.BackupPayload{Config: portable}).PromptPredictionEnabled {
		t.Fatal("missing in backup")
	}
	copy := core.Document{}
	applyBackupReplace(copy, portable)
	applyBackupMerge(copy, core.Document{})
	if !core.PromptPrediction(copy) {
		t.Fatal("merge of old backup lost opt-in")
	}
	applyBackupReplace(copy, core.Document{})
	if core.PromptPrediction(copy) {
		t.Fatal("old replacement did not default off")
	}
	if code, _ := post(core.Document{"enabled": false, "revision": saved}); code != 200 {
		t.Fatal(code)
	}
	d, _, _ = svc.Store.Read()
	if _, exists := d[core.PromptPredictionKey]; exists || !core.ReadSidebarMenuSettings(d).Enabled {
		t.Fatal("off must remove only this preference")
	}
	for _, bad := range []any{true, nil, core.Document{"enabled": 1}, core.Document{"enabled": true, "model": "other"}} {
		d[core.PromptPredictionKey] = bad
		if core.Validate(d) == nil {
			t.Fatal("unsupported prediction configuration accepted")
		}
	}
}
