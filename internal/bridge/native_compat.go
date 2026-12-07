package bridge

import (
	"context"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

func initialCompatibilityReport() kimi.CompatibilityReport {
	return kimi.CompatibilityReport{
		Status:           kimi.CompatStatusChecking,
		Summary:          "正在检查官方 Kimi 兼容性",
		VerifiedVersions: append([]string(nil), kimi.VerifiedOfficialVersions...),
		AffectedFeatures: []kimi.AffectedFeature{},
	}
}

func (n *Native) compatibilitySnapshot() kimi.CompatibilityReport {
	report := n.compatibility
	report.VerifiedVersions = slices.Clone(report.VerifiedVersions)
	report.AffectedFeatures = slices.Clone(report.AffectedFeatures)
	if report.VerifiedVersions == nil {
		report.VerifiedVersions = append([]string(nil), kimi.VerifiedOfficialVersions...)
	}
	if report.AffectedFeatures == nil {
		report.AffectedFeatures = []kimi.AffectedFeature{}
	}
	return report
}

func (n *Native) modelSyncWriteBlocked() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.compatibility.Guards.ModelSyncWriteBlocked
}

func (n *Native) accountSwitchWriteBlocked() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.compatibility.Guards.AccountSwitchWriteBlocked
}

func currentEnvMap() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if k, v, ok := strings.Cut(entry, "="); ok {
			env[k] = v
		}
	}
	return env
}

func forceRefreshKimiInstallation(settings kimi.ControllerSettings, discover func() []kimi.Installation) kimi.ControllerSettings {
	if installs := discover(); len(installs) > 0 {
		settings.Installation = installs[0]
	}
	return settings
}

func (n *Native) refreshControllerInstallationForce() error {
	discover := n.discoverInstallation
	if discover == nil {
		discover = func() []kimi.Installation { return kimi.Detect(runtime.GOOS, currentEnvMap()) }
	}
	installs := discover()
	n.mu.Lock()
	defer n.mu.Unlock()
	settings := n.controller.Settings()
	refreshed := forceRefreshKimiInstallation(settings, func() []kimi.Installation { return installs })
	if refreshed.Installation != settings.Installation {
		return n.controller.Configure(refreshed)
	}
	return nil
}

// runCompatibilityCheck runs the read-only self-check suite and records the
// resulting guards. When reuseContract is non-nil, it skips a duplicate
// Inspect subprocess run.
func (n *Native) runCompatibilityCheck(ctx context.Context, reuseContract *kimi.ContractResult, forceRedetect bool) kimi.CompatibilityReport {
	n.compatMu.Lock()

	install := n.controller.Settings().Installation
	if forceRedetect || install.Archive == "" {
		if install.Archive == "" {
			n.compatLastMissingCheck = time.Now()
		}
		_ = n.refreshControllerInstallationForce()
		install = n.controller.Settings().Installation
	}

	capabilities := kimi.ProbeWorkCapabilities(install)
	if n.policies != nil {
		n.policies.setCapabilities(capabilities.Subagents)
	}
	workHome, _ := n.controller.WorkHome()
	previous := kimi.LoadOfficialObservation(n.service.StateDir)

	var liveAPIs *kimi.AccountAPICompatCheck
	status := n.controller.Status(ctx)
	livePID := 0
	if status.ManagedPID > 0 && status.State == kimi.StateReady {
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if probed, ok := n.controller.ProbeAccountAPIsLive(probeCtx); ok {
			liveAPIs = probed
			livePID = status.ManagedPID
		}
		cancel()
	}

	if reuseContract == nil && n.inspectCompatibilityContract != nil {
		contract := n.inspectCompatibilityContract(ctx, kimi.ProbeOptions{Archive: install.Archive})
		reuseContract = &contract
	}
	opts := kimi.CompatibilityOptions{
		Installation: install,
		WorkHome:     workHome,
		Contract:     reuseContract,
		Capabilities: &capabilities,
		LiveAPIs:     liveAPIs,
		Previous:     previous,
	}
	report, contract := kimi.CheckCompatibility(ctx, opts)
	fp := kimi.ReadOfficialFingerprint(install, workHome)
	_ = kimi.SaveOfficialObservation(n.service.StateDir, report)

	n.mu.Lock()
	priorStatus := n.compatibility.Status
	if !reflect.DeepEqual(n.compatibility, report) {
		n.invalidateState("integration")
	}
	var action string
	if n.operation["state"] == "running" {
		action = core.String(n.operation["action"])
	}
	contractCopy := contract
	n.contract = &contractCopy
	n.workCapabilities = capabilities
	n.compatibility = report
	n.compatFingerprint = fp
	if livePID > 0 {
		n.compatLiveProbedPID = livePID
	}
	n.mu.Unlock()
	n.compatMu.Unlock()
	n.handleCompatibilityResult(ctx, report, priorStatus, action, status.ManagedPID > 0 || n.managedKimiRunning())
	return report
}

func (n *Native) handleCompatibilityResult(ctx context.Context, report kimi.CompatibilityReport, priorStatus, action string, managed bool) {
	if report.Status == kimi.CompatStatusVerified && (report.VersionChanged || priorStatus == kimi.CompatStatusDegraded) {
		if n.autoTakeover != nil {
			n.autoTakeover.forgetAttempt()
		}
		if managed && action != recoverIntegrationAction && action != autoTakeoverAction {
			n.scheduleCompatibilityCatchUp(ctx)
		}
	}
	if action != recoverIntegrationAction && report.Status == kimi.CompatStatusDegraded && (priorStatus != report.Status || report.VersionChanged) {
		n.mu.Lock()
		fingerprint := n.compatFingerprint
		fingerprint.OfficialVersion = report.OfficialVersion
		if n.degradedFingerprint != nil && *n.degradedFingerprint == fingerprint {
			n.mu.Unlock()
			return
		}
		n.degradedFingerprint = &fingerprint
		n.mu.Unlock()
		n.startBackground(func(parent context.Context) {
			checkCtx, cancel := context.WithTimeout(parent, 30*time.Second)
			defer cancel()
			status := report.Status
			if n.tryRecoveryRules(checkCtx) && checkCtx.Err() == nil {
				status = n.runCompatibilityCheck(checkCtx, nil, true).Status
			}
			if status == kimi.CompatStatusDegraded && checkCtx.Err() == nil {
				n.checkRecoveryAppUpdate(checkCtx)
			}
		})
	}
}

type recoveryRulesCheck struct {
	done    chan struct{}
	applied bool
}

func (n *Native) SetRecoveryCheckHook(hook func(context.Context) bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.OnBeforeRecoveryCheck = hook
}

func (n *Native) tryRecoveryRules(ctx context.Context) bool {
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	n.mu.Lock()
	check := n.recoveryRules
	if check == nil {
		hook := n.OnBeforeRecoveryCheck
		if hook == nil || deadline.Err() != nil {
			n.mu.Unlock()
			return false
		}
		check = &recoveryRulesCheck{done: make(chan struct{})}
		n.recoveryRules = check
		if !n.startBackground(func(context.Context) {
			defer func() {
				_ = recover()
				n.mu.Lock()
				n.recoveryRules = nil
				close(check.done)
				n.mu.Unlock()
			}()
			check.applied = hook(deadline)
		}) {
			n.recoveryRules = nil
			n.mu.Unlock()
			return false
		}
	}
	n.mu.Unlock()
	select {
	case <-check.done:
		return check.applied
	case <-deadline.Done():
		return false
	}
}

func (n *Native) checkRecoveryAppUpdate(parent context.Context) {
	if n.service == nil || n.service.Updates == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	_, _ = n.service.Updates.CheckNow(ctx)
}

func (n *Native) scheduleCompatibilityCatchUp(ctx context.Context) {
	c := n.autoSync
	if c == nil || c.isDisconnected() || n.modelSyncWriteBlocked() || ctx.Err() != nil || n.service == nil || n.service.Store == nil {
		return
	}
	d, _, err := n.service.Store.Read()
	if err != nil || len(core.Rows(d["models"])) == 0 {
		return
	}
	if current := c.reconcile(ctx); current.Applied && current.Adopted {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.disconnected || ctx.Err() != nil {
		return
	}
	c.synced, c.syncedAdopted = "", false
	c.pending, c.repairOnly = true, false
	c.setStateLocked(autoSyncScheduled, "")
	c.armLocked(0)
}

func (c *autoSyncCoordinator) settleRecovery(startedDigest string, imported *kimi.ImportResult) {
	if c == nil || startedDigest == "" || c.native.currentSurfaceDigest() != startedDigest {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || (c.pending && c.target != "" && c.target != startedDigest) {
		return
	}
	if imported == nil && !c.pending {
		c.synced, c.syncedAdopted = "", false
		c.setStateLocked(autoSyncIdle, "")
	} else if imported == nil {
		return
	} else if imported.State == kimi.ImportStateWaitingLogin {
		c.setStateLocked(autoSyncWaitingLogin, firstCode(imported.Reason, kimi.NativeWaitingLogin))
	} else if imported.State == kimi.ImportStateAccepted && !imported.Applied && !imported.RequiresRestart {
		c.setStateLocked(autoSyncIdle, "")
	}
}

func (n *Native) compatibilityFingerprintChanged() bool {
	install := n.controller.Settings().Installation
	workHome, _ := n.controller.WorkHome()
	fp := kimi.ReadOfficialFingerprint(install, workHome)
	n.mu.Lock()
	defer n.mu.Unlock()
	return fp != n.compatFingerprint
}

// maybeRecheckCompatibility checks lightweight stat/metadata fingerprints on
// each watch tick. It re-runs the full self-check only when the official
// install, kernel commit, or BYOK store changed, or when a newly ready managed
// Kimi child has not yet been live-probed for page APIs.
func (n *Native) maybeRecheckCompatibility(ctx context.Context) {
	if !n.compatMu.TryLock() {
		return
	}
	install := n.controller.Settings().Installation
	missing := install.Archive == ""
	if missing && time.Since(n.compatLastMissingCheck) < 30*time.Second {
		n.compatMu.Unlock()
		return
	}
	workHome, _ := n.controller.WorkHome()
	fp := kimi.ReadOfficialFingerprint(install, workHome)

	n.mu.Lock()
	prevFP := n.compatFingerprint
	prevPID := n.compatLiveProbedPID
	cachedContract := n.contract
	caps := n.workCapabilities
	n.mu.Unlock()

	if missing || fp != prevFP {
		n.compatMu.Unlock()
		checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		n.runCompatibilityCheck(checkCtx, nil, true)
		return
	}

	status := n.controller.Status(ctx)
	if status.ManagedPID > 0 && status.State == kimi.StateReady && status.ManagedPID != prevPID && cachedContract != nil {
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		live, ok := n.controller.ProbeAccountAPIsLive(probeCtx)
		cancel()
		if ok {
			previous := kimi.LoadOfficialObservation(n.service.StateDir)
			report, _ := kimi.CheckCompatibility(ctx, kimi.CompatibilityOptions{
				Installation: install,
				WorkHome:     workHome,
				Contract:     cachedContract,
				Capabilities: &caps,
				LiveAPIs:     live,
				Previous:     previous,
			})
			_ = kimi.SaveOfficialObservation(n.service.StateDir, report)
			n.mu.Lock()
			priorStatus := n.compatibility.Status
			if !reflect.DeepEqual(n.compatibility, report) {
				n.invalidateState("integration")
			}
			var action string
			if n.operation["state"] == "running" {
				action = core.String(n.operation["action"])
			}
			n.compatibility = report
			n.compatLiveProbedPID = status.ManagedPID
			n.mu.Unlock()
			n.compatMu.Unlock()
			n.handleCompatibilityResult(ctx, report, priorStatus, action, true)
			return
		}
	}
	n.compatMu.Unlock()
}
