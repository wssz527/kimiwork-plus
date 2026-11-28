package bridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

func recoveryArchive(t *testing.T, agentSymbol, clawSymbol string) string {
	t.Helper()
	agent := `contextBridge.exposeInMainWorld("` + agentSymbol + `", {getUserProfile(){}, getByokProfile(){}});`
	claw := `contextBridge.exposeInMainWorld("` + clawSymbol + `", {importByokModels(){}});`
	header := []byte(fmt.Sprintf(`{"files":{"out":{"files":{"preload":{"files":{
"preload-kimi-agent.mjs":{"size":%d,"offset":"0"}, "preload-claw.mjs":{"size":%d,"offset":"%d"}
}}}}}}`, len(agent), len(claw), len(agent)))
	padded := (len(header) + 3) &^ 3
	archive := make([]byte, 16+padded)
	binary.LittleEndian.PutUint32(archive[0:], 4)
	binary.LittleEndian.PutUint32(archive[4:], uint32(8+padded))
	binary.LittleEndian.PutUint32(archive[8:], uint32(4+padded))
	binary.LittleEndian.PutUint32(archive[12:], uint32(len(header)))
	copy(archive[16:], header)
	archive = append(archive, agent...)
	archive = append(archive, claw...)
	path := filepath.Join(t.TempDir(), "app.asar")
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func recoveryStage(n *Native) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return core.String(n.operation["stage"])
}

func newRecoveryNative(t *testing.T, install kimi.Installation, hasModels bool) *Native {
	t.Helper()
	n := newBYOKTestNative(t)
	home := newManagedKimiHome(t, n, map[string]any{"profiles": map[string]any{}})
	stateDir := filepath.Join(n.controller.Settings().StateDir, "bridge-state")
	store, err := core.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if hasModels {
		_, revision, err := store.Read()
		if err != nil {
			t.Fatal(err)
		}
		d := autoSyncGatewayDoc()
		if _, _, err := store.Update(revision, func(saved core.Document) error {
			saved["models"], saved["connections"] = d["models"], d["connections"]
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	n.service = &Service{StateDir: stateDir, Store: store, Keys: CacheKeys(testKeys{})}
	n.policies, err = newNativePolicies(stateDir, home)
	if err != nil {
		t.Fatal(err)
	}
	n.discoverInstallation = func() []kimi.Installation { return []kimi.Installation{install} }
	n.inspectCompatibilityContract = func(_ context.Context, opts kimi.ProbeOptions) kimi.ContractResult {
		if opts.Archive != install.Archive {
			t.Errorf("probed archive = %q, want %q", opts.Archive, install.Archive)
		}
		return kimi.ContractResult{State: kimi.StateVerified, Version: install.Version, Reason: "models_accepted"}
	}
	n.managedProbe = func() bool { return true }
	n.autoSync = newAutoSyncCoordinator(context.Background(), n)
	n.autoTakeover = newAutoTakeoverCoordinator(n)
	t.Cleanup(n.autoSync.stop)
	return n
}

func waitRecoveryOperation(t *testing.T, n *Native) (core.Document, nativeRecoveryResult) {
	t.Helper()
	n.service.Extra = func(ctx context.Context, _ string, in core.Document) (any, error) { return n.Action(ctx, in) }
	response, err := n.service.action(context.Background(), "POST", "/api/actions", core.Document{"action": recoverIntegrationAction})
	if err != nil {
		t.Fatal(err)
	}
	initial := core.Object(core.Object(response)["operation"])
	if initial["action"] != recoverIntegrationAction || initial["state"] != "running" {
		t.Fatalf("initial operation = %+v", initial)
	}
	done := waitNativeOperation(t, n, core.String(initial["id"]))
	result, ok := done["result"].(nativeRecoveryResult)
	if !ok {
		t.Fatalf("missing recovery result: %+v", done)
	}
	return done, result
}

func TestRecoverIntegrationDirectMode(t *testing.T) {
	install := kimi.Installation{Archive: recoveryArchive(t, "kimiAgentAPI", "clawBridgeAPI"), Version: "4.1.0"}
	n := newRecoveryNative(t, install, false)
	_, rev, err := n.service.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.service.Store.Update(rev, func(d core.Document) error {
		d["integrationMode"] = core.IntegrationModeDirect
		if _, err := core.MergeConnections(d, []any{directConnection("ds", "DeepSeek", "deepseek", "https://api.deepseek.com/v1", "chat")}); err != nil {
			return err
		}
		return core.MergeModels(d, []any{directModel("kimi-ds", "ds", "chat", "tools", true)})
	}); err != nil {
		t.Fatal(err)
	}
	n.service.Keys = CacheKeys(testKeys{"KIMI_WORK_DS_KEY": "test-key"})
	settings := n.controller.Settings()
	settings.IntegrationMode = kimi.IntegrationModeDirect
	if err := n.controller.Configure(settings); err != nil {
		t.Fatal(err)
	}
	n.byokPrepare = func(context.Context) error { return nil }
	n.importModels = func(context.Context) (kimi.ImportResult, error) {
		t.Error("direct recovery used the gateway import")
		return kimi.ImportResult{}, nil
	}
	n.importDirectModels = func(_ context.Context, req kimi.DirectImportRequest) (kimi.ImportResult, error) {
		if len(req.Models) != 1 || recoveryStage(n) != "import-models" {
			t.Error("direct recovery did not use the saved model and import stage")
		}
		return kimi.ImportResult{OK: true, State: kimi.ImportStateApplied, Applied: true, Adopted: true}, nil
	}
	op, result := waitRecoveryOperation(t, n)
	if op["state"] != "prepared" || result.ImportResult == nil || !result.Applied {
		t.Fatalf("direct recovery = %+v", op)
	}
}

func TestRecoverIntegration(t *testing.T) {
	for _, tc := range []struct {
		name        string
		models      bool
		unmanaged   bool
		offline     bool
		aliased     bool
		applyRules  bool
		staleDNS    bool
		importFails bool
		wantStages  []string
	}{
		{name: "managed gateway", models: true, wantStages: []string{"redetect-install", "check-compatibility", "prepare-byok", "import-models"}},
		{name: "unmanaged takeover", models: true, unmanaged: true, wantStages: []string{"redetect-install", "check-compatibility", "prepare-byok", "takeover-kimi", "import-models"}},
		{name: "unmanaged takeover then failed import", models: true, unmanaged: true, importFails: true, wantStages: []string{"redetect-install", "check-compatibility", "prepare-byok", "takeover-kimi", "import-models"}},
		{name: "no models starts official", offline: true, wantStages: []string{"redetect-install", "check-compatibility", "prepare-byok", "takeover-kimi"}},
		{name: "applies rules before probing", models: true, aliased: true, applyRules: true, wantStages: []string{"redetect-install", "check-compatibility", "prepare-byok", "import-models"}},
		{name: "still blocked after checking rules", models: true, aliased: true, wantStages: []string{"redetect-install", "check-compatibility"}},
		{name: "clears stale DNS once", models: true, staleDNS: true, wantStages: []string{"redetect-install", "check-compatibility", "prepare-byok", "import-models", "import-models", "import-models"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent, claw := "kimiAgentAPI", "clawBridgeAPI"
			if tc.aliased {
				agent, claw = "nextAgentAPI", "nextClawAPI"
			}
			install := kimi.Installation{Archive: recoveryArchive(t, agent, claw), Version: "4.1.0", Application: "test-official"}
			n := newRecoveryNative(t, install, tc.models)
			n.compatibility = kimi.CompatibilityReport{Status: kimi.CompatStatusDegraded, Guards: kimi.CompatibilityGuards{ModelSyncWriteBlocked: true}}
			n.autoSync.state, n.autoSync.reason, n.autoSync.disconnected = autoSyncFailed, "previous_sync_failed", true
			n.autoTakeover.attemptedSig = "old-attempt"
			n.autoTakeover.snapshot = autoTakeoverSnapshot{Enabled: true, State: "failed", Reason: "previous_takeover_failed"}
			var stages []string
			mark := func() { stages = append(stages, recoveryStage(n)) }
			n.discoverInstallation = func() []kimi.Installation {
				if recoveryStage(n) == "redetect-install" {
					mark()
				}
				return []kimi.Installation{install}
			}
			t.Cleanup(func() { kimi.SetCompatRulesOverride(nil) })
			n.OnBeforeRecoveryCheck = func(ctx context.Context) bool {
				mark()
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 8*time.Second {
					t.Error("rules hook is missing its short deadline")
				}
				if tc.applyRules {
					kimi.SetCompatRulesOverride(&kimi.CompatRulesOverride{ExtraAgentAPISymbols: []string{agent}, ExtraClawAPISymbols: []string{claw}})
				}
				return tc.applyRules
			}
			n.byokPrepare = func(context.Context) error { mark(); return nil }
			managed := !tc.unmanaged && !tc.offline
			n.managedProbe = func() bool { return managed }
			n.runningProbe = func() bool { return tc.unmanaged }
			n.restartOfficial = func(context.Context) error {
				mark()
				managed = true
				return nil
			}
			if tc.offline {
				n.autoLaunch = func(context.Context) error { mark(); return nil }
			}
			if tc.staleDNS {
				revealBYOKFlag(t, n)
			}
			imports := 0
			n.importModels = func(context.Context) (kimi.ImportResult, error) {
				mark()
				imports++
				if tc.staleDNS && imports == 1 {
					return kimi.ImportResult{State: kimi.ImportStateFailed, Reason: "native_import_feature-disabled"}, nil
				}
				if tc.importFails {
					return kimi.ImportResult{State: kimi.ImportStateFailed, Reason: "native_import_failed"}, nil
				}
				return kimi.ImportResult{OK: true, State: kimi.ImportStateApplied, Applied: true, Adopted: true, Models: 1}, nil
			}
			home, err := n.controller.WorkHome()
			if err != nil {
				t.Fatal(err)
			}
			files := []string{filepath.Join(home, kimi.NativeWorkConfig), filepath.Join(home, kimi.NativeWorkStore)}
			before := make([][]byte, len(files))
			for i, path := range files {
				before[i], err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
			}

			op, result := waitRecoveryOperation(t, n)
			if !slices.Equal(stages, tc.wantStages) {
				t.Fatalf("stages = %v, want %v", stages, tc.wantStages)
			}
			if tc.aliased && !tc.applyRules {
				if op["state"] != "failed" || op["reason"] != kimi.CompatErrModelSyncBlocked || result.Compatibility.Status != kimi.CompatStatusDegraded ||
					result.ImportResult != nil || !strings.Contains(result.Compatibility.DiagnosticFingerprint, "model_sync") {
					t.Fatalf("blocked operation = %+v", op)
				}
				for i, path := range files {
					after, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(after, before[i]) {
						t.Fatalf("blocked recovery changed %v: %v", path, err)
					}
				}
				return
			}
			if tc.importFails {
				if !managed || op["state"] != "failed" || op["reason"] != "native_import_failed" || result.ImportResult == nil {
					t.Fatalf("expected failed import after successful takeover: %+v", op)
				}
				if snap := n.autoTakeover.status(true); snap.State != "recovered" || snap.Reason != "" || snap.LastSuccessAt == 0 {
					t.Fatalf("successful takeover kept the previous failure: %+v", snap)
				}
				return
			}
			if op["state"] != "prepared" || result.Compatibility.Status != kimi.CompatStatusVerified || (result.ImportResult != nil) != tc.models {
				t.Fatalf("recovery operation = %+v", op)
			}
			if tc.models {
				body, err := json.Marshal(result)
				if err != nil || !result.Applied || !result.Adopted || !strings.Contains(string(body), `"models":1`) || !strings.Contains(string(body), `"compatibility":{`) {
					t.Fatalf("recovery receipt = %s, err = %v", body, err)
				}
			}
			want := autoSyncIdle
			if tc.models {
				want = autoSyncSynced
			}
			deadline := time.Now().Add(time.Second)
			for n.autoSync.status()["state"] != want && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if n.autoSync.status()["state"] != want || n.autoSync.isDisconnected() || n.autoTakeover.status(true).State != "recovered" {
				t.Fatalf("sync = %+v, takeover = %+v", n.autoSync.status(), n.autoTakeover.status(true))
			}
		})
	}
}
