package bridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/appupdate"
	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

func waitNativeOperation(t *testing.T, n *Native, id string) core.Document {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		n.mu.Lock()
		op := core.Document{}
		for k, v := range n.operation {
			op[k] = v
		}
		n.mu.Unlock()
		if op["id"] == id && op["state"] != "running" {
			return op
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("operation %s did not settle", id)
	return nil
}

func TestNativeCompatibilityWriteGuards(t *testing.T) {
	stateDir := t.TempDir()
	ctrl, err := kimi.NewController(kimi.ControllerSettings{
		StateDir:     stateDir,
		UserDataDir:  stateDir,
		LoginDataDir: stateDir,
		ProfileMode:  kimi.ProfileModeOfficial,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("model sync guard blocks connect and prepare only", func(t *testing.T) {
		n := &Native{
			service:    &Service{StateDir: stateDir},
			controller: ctrl,
			compatibility: kimi.CompatibilityReport{
				Status:  kimi.CompatStatusDegraded,
				Summary: "模型同步不可用",
				Guards:  kimi.CompatibilityGuards{ModelSyncWriteBlocked: true},
			},
		}
		for _, action := range []string{"connect-kimi", "prepare-native"} {
			res, err := n.Action(context.Background(), core.Document{"action": action})
			if err != nil {
				t.Fatalf("%s returned sync err: %v", action, err)
			}
			op := core.Object(core.Object(res)["operation"])
			done := waitNativeOperation(t, n, core.String(op["id"]))
			if done["state"] != "failed" || done["reason"] != kimi.CompatErrModelSyncBlocked {
				t.Fatalf("%s expected %s, got %+v", action, kimi.CompatErrModelSyncBlocked, done)
			}
		}
		if n.accountSwitchWriteBlocked() {
			t.Fatal("account switch should remain unblocked when only model sync failed")
		}
	})

	t.Run("account switch guard blocks account writes but not model sync", func(t *testing.T) {
		n := &Native{
			service:    &Service{StateDir: stateDir},
			controller: ctrl,
			compatibility: kimi.CompatibilityReport{
				Status:  kimi.CompatStatusDegraded,
				Summary: "账号切换不可用",
				Guards:  kimi.CompatibilityGuards{AccountSwitchWriteBlocked: true},
			},
		}
		for _, action := range []string{"account-capture", "account-begin-add", "account-complete-add", "account-cancel-add", "account-switch"} {
			res, err := n.Action(context.Background(), core.Document{"action": action})
			if err != nil {
				t.Fatalf("%s returned sync err: %v", action, err)
			}
			op := core.Object(core.Object(res)["operation"])
			done := waitNativeOperation(t, n, core.String(op["id"]))
			if done["state"] != "failed" || done["reason"] != kimi.CompatErrAccountSwitchBlocked {
				t.Fatalf("%s expected %s, got %+v", action, kimi.CompatErrAccountSwitchBlocked, done)
			}
		}
		// account-remove only touches local keychain, not official Kimi.
		res, err := n.Action(context.Background(), core.Document{"action": "account-remove"})
		if err != nil {
			t.Fatalf("account-remove sync err: %v", err)
		}
		op := core.Object(core.Object(res)["operation"])
		done := waitNativeOperation(t, n, core.String(op["id"]))
		if done["reason"] == kimi.CompatErrAccountSwitchBlocked {
			t.Fatalf("account-remove must not be blocked by official compatibility guard: %+v", done)
		}
		if n.modelSyncWriteBlocked() {
			t.Fatal("model sync should remain unblocked when only account switch failed")
		}
	})
}

func TestCompatibilityUpgradeClearsAttemptAndCatchesUpManagedModels(t *testing.T) {
	install := kimi.Installation{Archive: recoveryArchive(t, "kimiAgentAPI", "clawBridgeAPI"), Version: "4.1.0"}
	n := newRecoveryNative(t, install, true)
	n.autoTakeover.attemptedSig = "old-version"
	n.autoTakeover.lastAttemptAt = time.Now()
	if err := kimi.SaveOfficialObservation(n.service.StateDir, kimi.CompatibilityReport{
		OfficialVersion: "3.2.29", Status: kimi.CompatStatusVerified,
	}); err != nil {
		t.Fatal(err)
	}
	n.autoSync.suspend()
	defer n.autoSync.resume()
	n.autoSyncReconcile = func(context.Context) kimi.IntegrationResult {
		return kimi.IntegrationResult{State: kimi.IntegrationNeedsImport, Reason: "profile_store_missing"}
	}
	report := n.runCompatibilityCheck(context.Background(), nil, true)
	if report.Status != kimi.CompatStatusVerified || !report.VersionChanged || report.PreviousVersion != "3.2.29" {
		t.Fatalf("unexpected upgrade report: %+v", report)
	}
	if n.autoTakeover.attemptedSig != "" || !n.autoTakeover.lastAttemptAt.IsZero() || n.autoSync.status()["pending"] != true {
		t.Fatalf("takeover attempt or missing models were not reset: %+v", n.autoSync.status())
	}
}

func observeRecoveryUpdateRequests(t *testing.T, n *Native) <-chan struct{} {
	t.Helper()
	requests := make(chan struct{}, 1)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		select {
		case requests <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(feed.Close)
	updates, err := appupdate.NewManager(appupdate.Options{
		StateDir: t.TempDir(), CurrentVersion: "1.0.0", FeedURL: feed.URL + "/manifest.json",
		HTTPClient: feed.Client(), DisableAutoRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(updates.Close)
	n.service.Updates = updates
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := n.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return requests
}

func TestDegradedCompatibilityChecksForAppUpdate(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook func(context.Context) bool
	}{
		{name: "no rules hook"},
		{name: "no new rules", hook: func(context.Context) bool { return false }},
		{name: "new rules still degraded", hook: func(context.Context) bool { return true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			install := kimi.Installation{Archive: recoveryArchive(t, "futureAgentAPI", "futureClawAPI"), Version: "4.1.0"}
			n := newRecoveryNative(t, install, false)
			requests := observeRecoveryUpdateRequests(t, n)
			n.SetRecoveryCheckHook(tc.hook)
			if err := kimi.SaveOfficialObservation(n.service.StateDir, kimi.CompatibilityReport{
				OfficialVersion: "3.2.29", Status: kimi.CompatStatusVerified,
			}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			n.maybeRecheckCompatibility(ctx)
			cancel()
			select {
			case <-requests:
			case <-time.After(2 * time.Second):
				t.Fatal("degraded official upgrade did not check for an app update")
			}
			if !n.modelSyncWriteBlocked() {
				t.Fatal("model writes were unblocked by an incompatible upgrade")
			}
		})
	}
}

func TestDegradedCompatibilityAppliesRulesInBackgroundAndRechecks(t *testing.T) {
	defer kimi.SetCompatRulesOverride(nil)
	install := kimi.Installation{Archive: recoveryArchive(t, "futureAgentAPI", "futureClawAPI"), Version: "4.1.0"}
	n := newRecoveryNative(t, install, false)
	requests := observeRecoveryUpdateRequests(t, n)
	started, applied := make(chan struct{}), make(chan struct{})
	n.SetRecoveryCheckHook(func(ctx context.Context) bool {
		close(started)
		select {
		case <-applied:
		case <-ctx.Done():
			return false
		}
		kimi.SetCompatRulesOverride(&kimi.CompatRulesOverride{
			ExtraAgentAPISymbols: []string{"futureAgentAPI"}, ExtraClawAPISymbols: []string{"futureClawAPI"},
		})
		return true
	})
	ctx, cancel := context.WithCancel(context.Background())
	report := n.runCompatibilityCheck(ctx, nil, true)
	cancel()
	if report.Status != kimi.CompatStatusDegraded || !report.Guards.ModelSyncWriteBlocked {
		t.Fatalf("expected first check to report the compatibility guard: %+v", report)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("rules check was not scheduled in the background")
	}
	close(applied)
	deadline := time.Now().Add(time.Second)
	for n.modelSyncWriteBlocked() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	n.mu.Lock()
	report = n.compatibility
	n.mu.Unlock()
	if report.Status != kimi.CompatStatusVerified || report.Guards.ModelSyncWriteBlocked {
		t.Fatalf("background rules were not rechecked: %+v", report)
	}
	select {
	case <-requests:
		t.Fatal("successful rules recovery also checked for an app update")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCompatibilityRedetectsMissingInstallationAtInterval(t *testing.T) {
	stateDir := t.TempDir()
	ctrl, err := kimi.NewController(kimi.ControllerSettings{StateDir: stateDir, UserDataDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	var installs []kimi.Installation
	n := &Native{
		service: &Service{StateDir: stateDir}, controller: ctrl,
		discoverInstallation: func() []kimi.Installation { calls++; return installs },
	}
	ctx := context.Background()
	n.runCompatibilityCheck(ctx, &kimi.ContractResult{State: kimi.StateUnavailable}, false)
	if calls != 1 {
		t.Fatalf("startup discovery calls = %d", calls)
	}
	install := kimi.Installation{Archive: filepath.Join(stateDir, "app.asar"), Version: "3.2.29"}
	installs = []kimi.Installation{install}
	n.maybeRecheckCompatibility(ctx)
	if calls != 1 || ctrl.Settings().Installation.Archive != "" {
		t.Fatalf("installation discovery ran before its interval: calls=%d install=%+v", calls, ctrl.Settings().Installation)
	}
	n.compatLastMissingCheck = time.Now().Add(-30 * time.Second)
	n.maybeRecheckCompatibility(ctx)
	if calls != 2 || ctrl.Settings().Installation != install || n.compatFingerprint.ArchivePath != install.Archive {
		t.Fatalf("installation was not picked up at the next interval: calls=%d install=%+v", calls, ctrl.Settings().Installation)
	}
}

func TestRecoveryRulesPanicReleasesWaiters(t *testing.T) {
	n := &Native{}
	n.SetRecoveryCheckHook(func(context.Context) bool { panic("broken recovery hook") })
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if n.tryRecoveryRules(ctx) || ctx.Err() != nil {
		t.Fatal("panicking hook left a waiter behind")
	}
	n.SetRecoveryCheckHook(func(context.Context) bool { return true })
	if !n.tryRecoveryRules(ctx) {
		t.Fatal("a later recovery hook could not run")
	}
	if err := n.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
