package bridge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

const autoTakeoverAction = "auto-takeover"

type autoTakeoverSnapshot struct {
	Enabled       bool   `json:"enabled"`
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	UpdatedAt     int64  `json:"updatedAt,omitempty"`
	LastSuccessAt int64  `json:"lastSuccessAt,omitempty"`
}

type autoTakeoverCoordinator struct {
	native            *Native
	now               func() time.Time
	managedPID        func(context.Context) int
	integrationStatus func(context.Context) *kimi.IntegrationResult
	restartFn         func(context.Context) error
	graceWindow       time.Duration
	cooldown          time.Duration

	mu                 sync.Mutex
	wg                 sync.WaitGroup
	stopped            bool
	cancel             context.CancelFunc
	snapshot           autoTakeoverSnapshot
	unmanagedSig       string
	unmanagedInstall   string
	unmanagedPIDs      map[int]bool
	unmanagedFirstSeen time.Time
	attemptedSig       string
	lastAttemptAt      time.Time
}

func newAutoTakeoverCoordinator(n *Native) *autoTakeoverCoordinator {
	return &autoTakeoverCoordinator{
		native: n, now: time.Now, graceWindow: 2500 * time.Millisecond, cooldown: 30 * time.Second,
		managedPID:        func(ctx context.Context) int { return n.controller.Status(ctx).ManagedPID },
		integrationStatus: func(ctx context.Context) *kimi.IntegrationResult { return n.controller.Status(ctx).Integration },
		restartFn:         n.controller.RestartOfficial,
		snapshot:          autoTakeoverSnapshot{State: "disabled"},
	}
}

func (c *autoTakeoverCoordinator) status(enabled bool) autoTakeoverSnapshot {
	if c == nil {
		return autoTakeoverSnapshot{State: "disabled"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot := c.snapshot
	if enabled != snapshot.Enabled {
		snapshot.Enabled, snapshot.Reason = enabled, ""
		snapshot.State = "disabled"
		if enabled {
			snapshot.State = "watching"
		}
	}
	return snapshot
}

func (c *autoTakeoverCoordinator) stop() {
	c.mu.Lock()
	c.stopped = true
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	c.wg.Wait()
}

func (c *autoTakeoverCoordinator) setStateLocked(state, reason string) {
	if state != c.snapshot.State || reason != c.snapshot.Reason {
		c.snapshot.State, c.snapshot.Reason = state, reason
		c.snapshot.UpdatedAt = c.now().UnixMilli()
		c.native.invalidateState("autotakeover")
	}
}

func (c *autoTakeoverCoordinator) clearUnmanagedLocked() {
	c.unmanagedSig, c.unmanagedInstall, c.attemptedSig = "", "", ""
	c.unmanagedPIDs = nil
	c.unmanagedFirstSeen = time.Time{}
}

func (c *autoTakeoverCoordinator) forgetAttempt() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attemptedSig = ""
	c.lastAttemptAt = time.Time{}
}

func (c *autoTakeoverCoordinator) recoverySucceeded(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearUnmanagedLocked()
	c.lastAttemptAt = time.Time{}
	c.snapshot.Enabled = enabled
	c.snapshot.LastSuccessAt = c.now().UnixMilli()
	if enabled {
		c.setStateLocked("recovered", "")
	} else {
		c.setStateLocked("disabled", "")
	}
}

func (c *autoTakeoverCoordinator) observe(ctx context.Context, pids []int, known bool, install kimi.Installation) {
	n := c.native
	d, _, err := n.service.Store.Read()
	if err != nil {
		return
	}
	enabled := core.AutoTakeover(d)
	unmanaged := enabled && known && len(pids) != 0 && c.managedPID(ctx) <= 0
	var sig, installSig, waiting string
	if unmanaged {
		installSig = installSignature(install)
		sig = unmanagedSignature(pids, install)
		switch {
		case n.autoSync.isDisconnected():
			waiting = "disconnected"
		case n.modelSyncWriteBlocked():
			waiting = "model_sync_write_blocked"
		case c.healthyUnmanaged(ctx, d):
			waiting = "healthy_unmanaged"
		}
	}
	now := c.now()
	activeSig, ok := c.readyToScan(ctx, enabled, unmanaged, pids, sig, installSig, waiting, now)
	if !ok {
		return
	}
	sig = activeSig
	waiting = c.busyReason(now)
	var id string
	if waiting == "" {
		var ok bool
		id, ok = n.tryBeginBackgroundOperation(autoTakeoverAction)
		if !ok {
			waiting = "operation_busy"
		}
	}
	c.mu.Lock()
	if c.stopped || ctx.Err() != nil || c.cancel != nil || !c.snapshot.Enabled || c.unmanagedSig != sig || c.attemptedSig == sig || (c.snapshot.State == "watching" && c.snapshot.Reason != "") {
		c.mu.Unlock()
		if id != "" {
			n.releaseOperation(id)
		}
		return
	}
	if waiting != "" {
		c.setStateLocked("waiting_idle", waiting)
		c.mu.Unlock()
		return
	}
	c.attemptedSig, c.lastAttemptAt = sig, now
	c.setStateLocked("taking_over", "")
	ctx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	c.wg.Add(1)
	c.mu.Unlock()
	go c.takeOver(ctx, cancel, id)
}

func (c *autoTakeoverCoordinator) readyToScan(ctx context.Context, enabled, unmanaged bool, pids []int, sig, installSig, waiting string, now time.Time) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || ctx.Err() != nil {
		return "", false
	}
	c.snapshot.Enabled = enabled
	if !enabled {
		c.clearUnmanagedLocked()
		c.setStateLocked("disabled", "")
		return "", false
	}
	if c.cancel != nil {
		return "", false
	}
	if !unmanaged {
		c.clearUnmanagedLocked()
		if c.snapshot.State != "recovered" || c.snapshot.LastSuccessAt == 0 {
			c.setStateLocked("watching", "")
		}
		return "", false
	}
	if waiting != "" {
		c.setStateLocked("watching", waiting)
		return "", false
	}
	// On Windows, Electron spawns renderer/GPU/utility child processes with the
	// same Kimi.exe image path. Routine helper PID churn inside the same live
	// instance still overlaps on the long-lived browser PID, so preserve the
	// current instance signature and grace timer rather than looping restarts.
	sameInstance := c.unmanagedSig != "" && installSig == c.unmanagedInstall && pidsOverlap(pids, c.unmanagedPIDs)
	if sameInstance {
		sig = c.unmanagedSig
		c.unmanagedPIDs = pidSet(pids)
	} else {
		c.unmanagedSig, c.unmanagedInstall, c.unmanagedFirstSeen = sig, installSig, now
		c.unmanagedPIDs = pidSet(pids)
	}
	if sig == c.attemptedSig {
		return "", false
	}
	if now.Sub(c.unmanagedFirstSeen) < c.graceWindow {
		c.setStateLocked("waiting_idle", "settling")
		return "", false
	}
	if !c.lastAttemptAt.IsZero() && now.Sub(c.lastAttemptAt) < c.cooldown {
		c.setStateLocked("waiting_idle", "cooldown")
		return "", false
	}
	if c.snapshot.State == "watching" && c.snapshot.Reason != "" {
		c.setStateLocked("waiting_idle", "")
	}
	return sig, true
}

func (c *autoTakeoverCoordinator) healthyUnmanaged(ctx context.Context, d core.Document) bool {
	if c.integrationStatus == nil || translationEnabled(d) || sidebarMenuEnabled(d) ||
		(core.PromptPrediction(d) && c.native.controller.PredictionAvailable()) || c.native.autoSync.hasPending() {
		return false
	}
	if c.native.accounts != nil && core.String(c.native.accounts.State()["pendingAccountId"]) != "" {
		return false
	}
	integration := c.integrationStatus(ctx)
	if integration == nil || !integration.Applied || integration.NeedsNativeImport() ||
		integration.GatewayProviderMismatch != "" || integration.RouteCleanupPending {
		return false
	}
	if core.IntegrationMode(d) == core.IntegrationModeDirect {
		return integration.Mode == kimi.IntegrationModeDirect
	}
	return integration.Mode != kimi.IntegrationModeDirect
}

func translationEnabled(d core.Document) bool {
	cfg, err := core.TranslationSettings(d["translation"])
	return err == nil && cfg.Enabled
}

func sidebarMenuEnabled(d core.Document) bool {
	return core.ReadSidebarMenuSettings(d).Enabled
}

func (c *autoTakeoverCoordinator) busyReason(now time.Time) string {
	n := c.native
	if n.isOperationRunning() {
		return "operation_busy"
	}
	if n.gatewayActiveRequests != nil && n.gatewayActiveRequests() > 0 {
		return "gateway_requests_active"
	}
	workHome, _ := n.controller.WorkHome()
	if workActivityBusy(workHome, now, 20*time.Second) {
		return "work_activity_recent"
	}
	return ""
}

func (c *autoTakeoverCoordinator) takeOver(ctx context.Context, cancel context.CancelFunc, id string) {
	defer c.wg.Done()
	defer cancel()
	deadline, cancelTimeout := context.WithTimeout(ctx, 60*time.Second)
	defer cancelTimeout()

	n := c.native
	if deadline.Err() == nil {
		_ = n.refreshControllerInstallationForce()
	}
	d, _, err := n.service.Store.Read()
	if err != nil || !core.AutoTakeover(d) || n.autoSync.isDisconnected() || n.modelSyncWriteBlocked() || c.managedPID(deadline) > 0 || c.healthyUnmanaged(deadline, d) {
		n.releaseOperation(id)
		c.mu.Lock()
		c.cancel = nil
		c.attemptedSig = ""
		c.lastAttemptAt = time.Time{}
		if c.snapshot.Enabled {
			c.setStateLocked("watching", "")
		}
		c.mu.Unlock()
		return
	}
	n.logOperationStarted(id, autoTakeoverAction)
	err = deadline.Err()
	if err == nil {
		err = c.restartFn(deadline)
	}
	if err == nil {
		_ = n.syncWorkHome()
		if n.compatibilityFingerprintChanged() {
			n.runCompatibilityCheck(deadline, nil, true)
		}
		n.scheduleCompatibilityCatchUp(deadline)
	}

	n.finishOperation(id, "done", nil, err)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancel = nil
	if err == nil {
		c.snapshot.LastSuccessAt = c.now().UnixMilli()
	}
	if !c.snapshot.Enabled {
		return
	}
	if err != nil {
		c.setStateLocked("failed", core.ErrorCode(err))
		return
	}
	c.setStateLocked("recovered", "")
}

func installSignature(install kimi.Installation) string {
	var modified int64
	if info, err := os.Stat(install.Archive); err == nil {
		modified = info.ModTime().UnixNano()
	}
	return fmt.Sprintf("%q %d %q", install.Archive, modified, install.Version)
}

func unmanagedSignature(pids []int, install kimi.Installation) string {
	pids = slices.Clone(pids)
	slices.Sort(pids)
	return fmt.Sprintf("%v %s", pids, installSignature(install))
}

func pidSet(pids []int) map[int]bool {
	out := make(map[int]bool, len(pids))
	for _, pid := range pids {
		out[pid] = true
	}
	return out
}

func pidsOverlap(pids []int, seen map[int]bool) bool {
	for _, pid := range pids {
		if seen[pid] {
			return true
		}
	}
	return false
}

func workActivityBusy(workHome string, now time.Time, activityWindow time.Duration) bool {
	if workHome == "" {
		return false
	}
	cutoff := now.Add(-activityWindow)
	mainSessions := filepath.Join(workHome, "agents", "main", "sessions")
	database := filepath.Join(mainSessions, "hosted-logical", "conversations.sqlite")
	for _, path := range []string{database, database + "-wal", database + "-shm"} {
		if recentSessionFile(path, cutoff) {
			return true
		}
	}
	remaining := 1000
	for _, root := range []string{
		filepath.Join(workHome, "sessions"),
		mainSessions,
		filepath.Join(workHome, "runtime", "kimi-code", "home", "sessions"),
	} {
		if recentSessionActivity(root, cutoff, 4, &remaining) {
			return true
		}
	}
	return false
}

func recentSessionActivity(root string, cutoff time.Time, depth int, remaining *int) bool {
	if *remaining == 0 {
		return false
	}
	dir, err := os.Open(root)
	if err != nil {
		return false
	}
	defer dir.Close()
	for *remaining > 0 {
		entries, _ := dir.ReadDir(min(64, *remaining))
		if len(entries) == 0 {
			return false
		}
		for _, entry := range entries {
			if *remaining == 0 {
				return false
			}
			*remaining -= 1
			if entry.IsDir() {
				if depth > 0 && recentSessionActivity(filepath.Join(root, entry.Name()), cutoff, depth-1, remaining) {
					return true
				}
				continue
			}
			switch entry.Name() {
			case "conversations.sqlite", "conversations.sqlite-wal", "conversations.sqlite-shm", "wire.jsonl":
				if entry.Type().IsRegular() {
					if info, err := entry.Info(); err == nil && !info.ModTime().Before(cutoff) {
						return true
					}
				}
			}
		}
	}
	return false
}

func recentSessionFile(path string, cutoff time.Time) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && !info.ModTime().Before(cutoff)
}
