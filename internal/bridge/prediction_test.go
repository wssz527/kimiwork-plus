package bridge

import (
	"net/http"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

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
