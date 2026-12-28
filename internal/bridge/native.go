package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/byokdns"
	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/platform"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

const recoverIntegrationAction = "recover-integration"

type Native struct {
	OnBeforeRecoveryCheck  func(context.Context) bool
	recoveryRules          *recoveryRulesCheck
	bgMu                   sync.Mutex
	rootCtx                context.Context
	rootCancel             context.CancelFunc
	bgWG                   sync.WaitGroup
	closed                 chan struct{}
	degradedFingerprint    *kimi.OfficialFingerprint
	mu                     sync.Mutex
	compatMu               sync.Mutex
	profileMu              sync.Mutex
	profileReason          string
	service                *Service
	gateway                *Runtime
	controller             *kimi.Controller
	process                core.Document
	contract               *kimi.ContractResult
	compatibility          kimi.CompatibilityReport
	compatFingerprint      kimi.OfficialFingerprint
	compatLiveProbedPID    int
	compatLastMissingCheck time.Time
	operation              core.Document
	opIdle                 chan struct{}
	opWaiter               bool
	opSuspended            bool
	receipt                *nativeImportReceipt
	jobs                   chan struct{}
	policies               *nativePolicies
	web                    *webService
	webKeys                *webKey
	mcp                    *kimi.MCPManager
	dns                    byokDNS
	probe                  *byokdns.Probe
	admin                  byokdns.Administrator
	dnsReason              string
	resolverPath           string
	// hostsPath overrides the static hosts file a Direct Mode prepare writes. It
	// exists so a test never writes the machine's real /etc/hosts.
	hostsPath          string
	workCapabilities   kimi.WorkCapabilities
	quota              *nativeQuota
	accounts           *accountManager
	accountQuotas      *accountQuotaCache
	accountActivation  core.Document
	accountReason      string
	accountSyncID      string
	accountSyncAt      time.Time
	pendingAccountID   string
	pendingFailures    int
	pendingRetryAt     time.Time
	swarm              kimi.SwarmSnapshot
	workUsage          *workUsageCollector
	diagnostics        *diagnosticsLog
	autoLaunch         func(context.Context) error
	autoOpenWork       func(context.Context) error
	importModels       func(context.Context) (kimi.ImportResult, error)
	importDirectModels func(context.Context, kimi.DirectImportRequest) (kimi.ImportResult, error)
	disconnectModels   func(context.Context) (kimi.DisconnectResult, error)
	// byokPrepare and restartOfficial exist so a test can settle the BYOK gates
	// and clear the official build's cached answer without elevating or stopping
	// a real Kimi.
	byokPrepare     func(context.Context) error
	restartOfficial func(context.Context) error
	// The probes below exist so a test can place the process and the readback
	// without starting or touching a real Kimi.
	inspectCompatibilityContract func(context.Context, kimi.ProbeOptions) kimi.ContractResult
	discoverInstallation         func() []kimi.Installation
	managedProbe                 func() bool
	runningProbe                 func() bool
	staticHostsProbe             func() bool
	autoSyncReconcile            func(context.Context) kimi.IntegrationResult
	autoSync                     *autoSyncCoordinator
	autoTakeover                 *autoTakeoverCoordinator
	gatewayActiveRequests        func() int
	// operationStart holds the saved surface digest a manual prepare started
	// from, keyed by operation id. It is private: the published operation keeps
	// its existing shape, and the entry is dropped when that operation finishes.
	operationStart      map[string]string
	hostsCache          fileCache[bool]
	byokCache           fileCache[byokdns.Status]
	routeCache          fileCache[bool]
	instructionsCache   fileCache[bool]
	toolsCache          fileCache[core.Document]
	toolsPath           string
	lastUpdates         core.Document
	lastAccounts        core.Document
	lastPrediction      map[string]any
	watchWake           chan struct{}
	predictionAvailable bool
	predictionStarted   bool
}

func AttachNative(ctx context.Context, s *Service, gateway *Runtime) (*Native, error) {
	installs := kimi.Detect(runtime.GOOS, currentEnvMap())
	install := kimi.Installation{}
	if len(installs) > 0 {
		install = installs[0]
	}
	profile, e := kimi.OfficialProfileDirectory()
	if e != nil {
		return nil, e
	}
	controller, e := kimi.NewController(kimi.ControllerSettings{Installation: install, StateDir: s.StateDir, UserDataDir: profile, LoginDataDir: profile, ProfileMode: kimi.ProfileModeOfficial, GatewayURL: s.Endpoint.URL + "/v1", GatewayToken: gateway.Token()})
	if e != nil {
		return nil, e
	}
	home, e := controller.WorkHome()
	if e != nil {
		return nil, e
	}
	policies, e := newNativePolicies(s.StateDir, home)
	if e != nil {
		return nil, e
	}
	capabilities := kimi.ProbeWorkCapabilities(install)
	policies.capabilities = capabilities.Subagents
	n := &Native{service: s, gateway: gateway, controller: controller, policies: policies, process: core.Document{"running": nil, "state": "unknown"}, compatibility: initialCompatibilityReport(), jobs: make(chan struct{}, 2), workCapabilities: capabilities, accountQuotas: newAccountQuotaCacheWithStore(s.StateDir), watchWake: make(chan struct{}, 1)}
	n.accountQuotas.diskTokensForAccount = n.diskWorkWebTokensForAccount
	n.autoLaunch = n.startManagedOfficial
	n.autoOpenWork = controller.OpenWork
	n.diagnostics = newDiagnosticsLog(s.StateDir)
	n.workUsage = newWorkUsageCollector(s.StateDir, home, gateway.usage, s.Store, gateway.budget)
	n.workUsage.Sync()
	n.quota = newNativeQuota(s, controller.KimiCodeKey, kimi.LocalKimiCodeKey)
	if err := n.initAccounts(gateway); err != nil {
		n.accountReason = core.ErrorCode(err)
	}
	n.quota.configureWorkHooks(controller.AccountQuotaStatus, n.currentWorkWebTokens, n.currentAccountDisplayName, n.recordCurrentWorkMonthlyWindows, n.cachedCurrentWorkMonthlyWindows)
	n.initBYOK()
	n.autoSync = newAutoSyncCoordinator(n.backgroundContext(ctx), n)
	n.gatewayActiveRequests = gateway.ActiveRequests
	s.OnClose = n.Close
	n.autoTakeover = newAutoTakeoverCoordinator(n)
	kimi.CleanupPredictionHomes(s.StateDir)
	controller.SetPredictionConsent(n.predictionConsent)
	controller.SetTranslationHandler(n.translate)
	controller.SetSidebarMenuHandler(n.handleSidebarMenuAction)
	s.BackupExportExtra = n.exportWebProvider
	s.BackupImportExtra = n.importWebProviderLocked
	d, _, e := s.Store.Read()
	if e != nil {
		return nil, e
	}
	if e = n.Configure(d); e != nil {
		return nil, e
	}
	s.OnConfig = func(d core.Document) error {
		n.mu.Lock()
		n.predictionAvailable = n.controller.PredictionAvailable()
		n.mu.Unlock()
		if !core.PromptPrediction(d) {
			n.mu.Lock()
			settings := n.controller.Settings()
			if settings.PromptPrediction {
				settings.PromptPrediction = false
				_ = n.controller.Configure(settings)
			}
			n.mu.Unlock()
		}
		if e := gateway.Apply(d); e != nil {
			return e
		}
		if e := n.Configure(d); e != nil {
			return e
		}
		if n.quota != nil && n.quota.code != nil {
			_, _ = n.quota.code.Action(context.Background(), "detect", nil)
			n.invalidateState("quota")
		}
		return nil
	}
	s.nativeWithDoc = n.StateWithDoc
	gateway.mu.Lock()
	gateway.invalidate = s.InvalidateState
	gateway.mu.Unlock()
	s.NativeState = n.State
	s.OnInjectionHotpatch = func() {
		if n.controller.RefreshInjectionPayloads() {
			n.invalidateState("integration")
		}
	}
	s.ScheduleAutoSync = n.ScheduleAutoSync
	s.autoSync = n.autoSync
	s.Extra = func(ctx context.Context, path string, in core.Document) (any, error) {
		switch path {
		case "/api/actions":
			return n.Action(ctx, in)
		case "/api/diagnostics/export":
			return n.diagnosticsExport(), nil
		case "/api/context":
			return s.saveNativeContext(n.policies, in)
		case "/api/kernel-tuning":
			return s.saveNativeKernelTuning(n.policies, in)
		case "/api/tools":
			return n.toolsAction(ctx, in)
		case "/api/web-tools":
			return n.webAction(in)
		case "/api/quota/code", "/api/quota/magpie":
			res, err := n.quota.Action(ctx, path, in)
			if err == nil {
				n.invalidateState("quota")
			}
			return res, err
		case "/api/accounts":
			return core.Document{"accounts": n.accountsState()}, nil
		case "/api/accounts/quotas":
			return n.readAccountQuotas(ctx, false)
		case "/api/accounts/quotas/refresh":
			return n.readAccountQuotas(ctx, true)
		case "/api/work/swarm":
			return n.readSwarm(ctx)
		case "/api/work/conversations":
			return n.readWorkConversations(ctx)
		case "/api/work/conversations/rebind":
			return n.rebindWorkConversations(ctx, in)
		case "/api/work/conversations/search":
			return n.searchWorkConversations(ctx, in)
		case "/api/work/conversations/export":
			return n.exportWorkConversation(ctx, in)
		case "/api/work/conversations/open-workspace":
			return n.openWorkConversationWorkspace(ctx, in)
		case "/api/usage/query", "/api/usage/export":
			if n.workUsage != nil {
				if n.workUsage.Sync() > 0 {
					s.InvalidateState("usage")
				}
			}
		case "/api/usage/clear":
			return gateway.clearUsage(in, n.workUsage)
		}
		return gateway.Action(ctx, path, in)
	}
	n.startBackground(n.watch)
	return n, nil
}
func (n *Native) Configure(d core.Document) error {
	if e := n.syncWorkHome(); e != nil {
		return e
	}
	raw, _ := json.Marshal(d["models"])
	var models []kimi.Model
	if e := json.Unmarshal(raw, &models); e != nil {
		return e
	}
	translation, e := savedTranslationSettings(d)
	if e != nil {
		return e
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	settings := n.controller.Settings()
	if core.KimiK3Compatibility(d) {
		for i := range models {
			models[i].CatalogID = protocol.KimiCompatibleModelID(models[i].ID)
		}
	}
	settings.Models = models
	mode := core.IntegrationMode(d)
	settings.IntegrationMode = mode
	settings.ConversationDirectSpec = nil
	if mode == core.IntegrationModeDirect {
		settings.DirectSpec = buildDirectSpec(d, n.credentialAvailability(d))
	} else {
		settings.DirectSpec = nil
		settings.ConversationDirectSpec = buildDirectSpecForPlan(buildDirectPlan(d))
	}
	nextSidebar := core.ReadSidebarMenuSettings(d).Enabled
	n.predictionAvailable = n.controller.PredictionAvailable()
	nextPrediction := core.PromptPrediction(d) && n.predictionAvailable
	enablingInjection := (!settings.Translation.Enabled && translation.Enabled) || (!settings.SidebarMenu && nextSidebar) || (!settings.PromptPrediction && nextPrediction)
	settings.Translation = kimi.TranslationSettings{Enabled: translation.Enabled, Provider: translation.Provider, TargetLanguage: translation.TargetLanguage, View: translation.View}
	settings.SidebarMenu = nextSidebar
	settings.PromptPrediction = nextPrediction
	if e := n.controller.Configure(settings); e != nil {
		return e
	}
	n.predictionStarted = core.PromptPrediction(d) && (n.predictionStarted || nextPrediction)
	if enablingInjection {
		if n.autoTakeover != nil {
			n.autoTakeover.forgetAttempt()
		}
		if n.watchWake != nil {
			select {
			case n.watchWake <- struct{}{}:
			default:
			}
		}
	}
	if runtime.GOOS == "darwin" && mode == core.IntegrationModeDirect && n.dns != nil && n.directDNSCanStop() {
		_ = n.dns.Close()
	}
	if n.web == nil {
		if e := n.initEnhancements(); e != nil {
			return e
		}
	}
	return n.policies.Configure(d)
}

// Re-evaluate independently of preference changes: a Work update, account
// switch or official rollout can retire a previously enabled renderer.
func (n *Native) predictionConsent() bool {
	d, _, err := n.service.Store.Read()
	return err == nil && core.PromptPrediction(d)
}

func (n *Native) refreshPredictionAvailability() {
	n.mu.Lock()
	defer n.mu.Unlock()
	optedIn := n.predictionConsent()
	available := n.controller.PredictionAvailable()
	settings := n.controller.Settings()
	if enabled := optedIn && available; settings.PromptPrediction != enabled {
		settings.PromptPrediction = enabled
		if n.controller.Configure(settings) != nil {
			return
		}
		// Re-arm once for a saved opt-in that became usable after startup.
		if enabled && !n.predictionStarted {
			n.predictionStarted = true
			if n.autoTakeover != nil {
				n.autoTakeover.forgetAttempt()
			}
		}
	}
	if available != n.predictionAvailable {
		n.predictionAvailable = available
		n.invalidateState("integration")
	}
}

func (n *Native) refreshPredictionDiagnostics() {
	diagnostics := n.controller.PredictionDiagnostics()
	n.mu.Lock()
	defer n.mu.Unlock()
	if !reflect.DeepEqual(n.lastPrediction, diagnostics) {
		n.lastPrediction = diagnostics
		n.invalidateState("integration")
	}
}

func (n *Native) watch(ctx context.Context) {
	native := n.controller.NativeState(ctx)
	n.mu.Lock()
	n.contract = native.Contract
	n.process = processView(native.Application)
	n.mu.Unlock()
	n.runCompatibilityCheck(ctx, native.Contract, false)
	if !n.modelSyncWriteBlocked() {
		// An installation upgraded from the Node prototype carries dead
		// `byok-kwp-*` providers that no store owns, so nothing else will ever
		// remove them.
		n.cleanupOrphanedLegacy()
	}
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	var configObserved os.FileInfo
	for {
		select {
		case <-ctx.Done():
			return
		case <-n.watchWake:
			configObserved = n.watchStep(ctx, configObserved)
		case <-ticker.C:
			configObserved = n.watchStep(ctx, configObserved)
		}
	}
}

func (n *Native) watchStep(ctx context.Context, configObserved os.FileInfo) os.FileInfo {
	n.mu.Lock()
	action := ""
	if n.operation["state"] == "running" {
		action = core.String(n.operation["action"])
	}
	n.mu.Unlock()
	recovering := action == recoverIntegrationAction
	restarting := recovering || action == autoTakeoverAction
	if !restarting {
		n.maybeRecheckCompatibility(ctx)
	}
	modelBlocked := n.modelSyncWriteBlocked()
	accountBlocked := n.accountSwitchWriteBlocked()
	n.mu.Lock()
	settings := n.controller.Settings()
	n.mu.Unlock()

	var checkedProcess core.Document
	var pids []int
	var known bool
	if settings.Installation.Application != "" {
		var reason string
		pids, known, reason = kimi.WithIdentityTimeout(settings.Installation.Application)
		if !known {
			checkedProcess = core.Document{"running": nil, "state": "unknown", "reason": reason}
		} else {
			checkedProcess = core.Document{"running": len(pids) > 0, "state": "checked"}
		}
	}
	if checkedProcess != nil {
		n.mu.Lock()
		if !maps.Equal(n.process, checkedProcess) {
			n.process = checkedProcess
			n.invalidateState("integration")
		}
		n.mu.Unlock()
	}

	n.refreshPredictionAvailability()
	before := n.controller.Status(ctx)
	n.controller.Tick(ctx)
	n.refreshPredictionDiagnostics()
	if !modelBlocked && !restarting {
		// The readback answers for the document it was made against. Two saves
		// can land between it and the read below, so the store revision has to be
		// the same on both sides before the readback settles anything.
		_, revBefore, beforeErr := n.service.Store.Read()
		integration := n.controller.ReconcileWithReadback(ctx)
		n.controller.RepairIntegration(ctx, integration)
		if d, revAfter, err := n.service.Store.Read(); err == nil && beforeErr == nil && revAfter == revBefore {
			n.autoSync.observe(&integration, d)
		}
		n.autoSync.kickIfReady()
	}
	if n.autoTakeover != nil {
		n.autoTakeover.observe(ctx, pids, known, settings.Installation)
	}
	if !recovering {
		if err := n.syncWorkHome(); err == nil {
			configObserved = n.reconcile(configObserved)
		}
	}
	if n.workUsage.SyncBackground() > 0 {
		n.invalidateState("usage")
	}
	if !accountBlocked {
		n.observeAccounts(ctx)
	}
	after := n.controller.Status(ctx)
	if before.State != after.State || before.ManagedPID != after.ManagedPID || !reflect.DeepEqual(before.Integration, after.Integration) || !reflect.DeepEqual(before.Translation, after.Translation) || !reflect.DeepEqual(before.SidebarMenu, after.SidebarMenu) {
		n.invalidateState("integration")
	}
	accounts := n.accountsState()
	n.mu.Lock()
	if !reflect.DeepEqual(n.lastAccounts, accounts) {
		n.lastAccounts = accounts
		n.invalidateState("accounts")
	}
	n.mu.Unlock()
	if n.service.Updates != nil {
		updates := n.service.Updates.State()
		n.mu.Lock()
		if !reflect.DeepEqual(n.lastUpdates, updates) {
			n.lastUpdates = updates
			n.invalidateState("updates")
		}
		n.mu.Unlock()
	}
	return configObserved
}
func processView(state kimi.RunningState) core.Document {
	if state == kimi.Running {
		return core.Document{"running": true, "state": "checked"}
	}
	if state == kimi.NotRunning {
		return core.Document{"running": false, "state": "checked"}
	}
	return core.Document{"running": nil, "state": "unknown"}
}
func (n *Native) UpdateIdleCheck(gateway *Runtime) (bool, string) {
	if gateway != nil && gateway.ActiveRequests() > 0 {
		return false, "网关仍有正在传输的模型请求，等待完成后再更新。"
	}
	if n == nil {
		return true, ""
	}
	n.mu.Lock()
	operating := n.operation != nil && n.operation["state"] == "running"
	status := n.controller.Status(context.Background())
	n.mu.Unlock()
	if operating {
		return false, "后台正在执行 Kimi 接入或维护操作，等待完成后再更新。"
	}
	if status.ManagedPID > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		busy, err := n.controller.AccountWorkBusy(ctx)
		cancel()
		if err == nil && busy {
			return false, "Kimi Work 仍有正在进行的任务，等待任务结束后再替换。"
		}
	}
	return true, ""
}

func nativeDesktopState(status kimi.ControllerStatus) core.Document {
	desktop := core.Document{"state": string(status.State), "reason": status.Reason, "managed": status.ManagedPID > 0}
	if status.Native != nil && status.Reason == "" {
		desktop["reason"] = status.Native.Reason
	}
	return desktop
}

// settledImportReason reports whether a reason only says the import is still
// waiting for its evidence on disk. A readback that holds and has adopted the
// import resolves exactly these.
func settledImportReason(reason string) bool {
	switch reason {
	case "", "route_cleanup_pending", "native_import_not_verified", kimi.NativeRequiresRestart,
		"config_not_generated", "credential_not_generated", "config_missing", "native_profile_pending":
		return true
	}
	return false
}

// settledNativeImportReceipt reads a receipt against what the profile now holds.
// The receipt is the newer evidence only for the parts a readback cannot answer:
// a refused import is never promoted, and an accepted one is only settled when
// the readback both holds it and the running application loaded it.
func settledNativeImportReceipt(current *kimi.IntegrationResult, receipt kimi.ImportResult) kimi.ImportResult {
	if current == nil {
		return receipt
	}
	// Whether the previous source is still connected is a readback fact, so it is
	// settled for every receipt. It never says the import itself succeeded.
	if current.Applied && !current.RouteCleanupPending {
		receipt.RouteCleanupPending = false
		if receipt.Reason == "route_cleanup_pending" {
			receipt.Reason = ""
		}
	}
	if !receipt.OK || (receipt.State != kimi.ImportStateAccepted && receipt.State != kimi.ImportStateRequiresRestart && receipt.State != kimi.ImportStateApplied) {
		// A refused or account-mismatched import says nothing about what is on
		// disk. An adopted readback must not report it as an applied import.
		return receipt
	}
	if !current.Adopted {
		return receipt
	}
	receipt.RequiresRestart = false
	receipt.RestartDeferred = false
	receipt.Applied = current.Applied
	receipt.Adopted = true
	if receipt.State == kimi.ImportStateRequiresRestart {
		receipt.State = kimi.ImportStateApplied
		if receipt.Reason == kimi.NativeRequiresRestart {
			receipt.Reason = ""
		}
	}
	if receipt.State == kimi.ImportStateAccepted && current.Applied && !current.RouteCleanupPending {
		// The page accepted the import and the readback has held it since. The
		// receipt describes a settled import, not one still waiting on disk.
		receipt.State = kimi.ImportStateApplied
		if settledImportReason(receipt.Reason) {
			receipt.Reason = ""
		}
	}
	if receipt.RouteCleanupPending {
		receipt.State = kimi.ImportStateAccepted
		receipt.Reason = "route_cleanup_pending"
	}
	return receipt
}

// nativeImportReceipt is the last import answer, kept next to the operation that
// produced it. Native.operation only holds the newest operation of any kind, so
// a compatibility check or an open-work click would otherwise drop a restart or
// a route cleanup the import still needs.
type nativeImportReceipt struct {
	action  string
	mode    string
	account string
	result  kimi.ImportResult
}

// nativeImportAction reports whether action runs a model import. Only those
// operations produce a receipt.
func nativeImportAction(action string) bool {
	return action == "connect-kimi" || action == "prepare-native" || action == recoverIntegrationAction || action == "auto-sync"
}

func importResultValue(value any) (kimi.ImportResult, bool) {
	switch typed := value.(type) {
	case kimi.ImportResult:
		return typed, true
	case *kimi.ImportResult:
		if typed != nil {
			return *typed, true
		}
	case nativeRecoveryResult:
		if typed.ImportResult != nil {
			return *typed.ImportResult, true
		}
	}
	return kimi.ImportResult{}, false
}

func importReceiptPresent(receipt kimi.ImportResult) bool {
	return receipt.OK || receipt.State != "" || receipt.Reason != ""
}

func receiptIntegrationMode(current *kimi.IntegrationResult) string {
	if current != nil && current.Mode == kimi.IntegrationModeDirect {
		return kimi.IntegrationModeDirect
	}
	return kimi.IntegrationModeGateway
}

// rememberImportReceipt keeps the answer to the import that just finished. It
// takes Native.mu itself; finishOperation uses the locked variant so the receipt
// is recorded together with the operation that produced it.
func (n *Native) rememberImportReceipt(action string, result any) {
	n.mu.Lock()
	n.rememberImportReceiptLocked(action, result)
	n.invalidateState("operation", "integration")
	if strings.HasPrefix(action, "account-") {
		n.invalidateState("accounts")
	}
	n.mu.Unlock()
}

func (n *Native) rememberImportReceiptLocked(action string, result any) {
	if !nativeImportAction(action) {
		return
	}
	receipt, ok := importResultValue(result)
	if !ok || !importReceiptPresent(receipt) {
		return
	}
	record := &nativeImportReceipt{action: action, mode: kimi.IntegrationModeGateway, result: receipt}
	if n.isDirectMode() {
		record.mode = kimi.IntegrationModeDirect
	}
	if receipt.Readback != nil {
		record.account = receipt.Readback.AccountDigest
	}
	n.receipt = record
}

// publishedNativeImport is the receipt State publishes. It is settled against
// the current readback every time it is read, so a deferred restart turns into
// `applied` once adoption is observed, and so does an accepted import whose
// files are now read back. A receipt recorded for another account, or for the
// other integration mode, never describes the current profile; a route the mode
// switch left to clean up is the one piece of that receipt that still applies.
//
// It reads Native.operation and Native.receipt, so callers hold Native.mu.
func (n *Native) publishedNativeImport(current *kimi.IntegrationResult) (kimi.ImportResult, bool) {
	record := n.receipt
	if record == nil {
		// No import ran yet: publish the current operation's own answer if it is
		// one, which is everything an earlier build published.
		if n.operation == nil || !nativeImportAction(core.String(n.operation["action"])) {
			return kimi.ImportResult{}, false
		}
		receipt, ok := importResultValue(n.operation["result"])
		if !ok || !importReceiptPresent(receipt) {
			return kimi.ImportResult{}, false
		}
		return settledNativeImportReceipt(current, receipt), true
	}
	if current == nil {
		// Nothing is known about the profile yet, so there is nothing to settle
		// the receipt against.
		return settledNativeImportReceipt(nil, record.result), true
	}
	if record.account != "" && !sameIntegrationAccount(record.account, current) {
		// Another account is signed in: the old profile's import is not evidence
		// about this one, including unfinished cleanup.
		return kimi.ImportResult{}, false
	}
	if record.mode != receiptIntegrationMode(current) {
		if record.result.OK && (record.result.RouteCleanupPending || record.result.Reason == "route_cleanup_pending") {
			// Switching modes leaves the previous source to disconnect, and the
			// selected mode's readback cannot settle that. The restart request
			// does not carry over.
			return kimi.ImportResult{OK: record.result.OK, State: kimi.ImportStateAccepted,
				Reason: "route_cleanup_pending", RouteCleanupPending: true}, true
		}
		return kimi.ImportResult{}, false
	}
	return settledNativeImportReceipt(current, record.result), true
}

func sameIntegrationAccount(receiptAccount string, current *kimi.IntegrationResult) bool {
	if current == nil || receiptAccount == "" {
		return true
	}
	if current.Readback != nil && current.Readback.AccountDigest != "" {
		return receiptAccount == current.Readback.AccountDigest
	}
	if current.AccountDigest == "" {
		return true
	}
	if receiptAccount == current.AccountDigest {
		return true
	}
	sum := sha256.Sum256([]byte(receiptAccount))
	return hex.EncodeToString(sum[:]) == current.AccountDigest
}

func (n *Native) integrationForState(current *kimi.IntegrationResult) *kimi.IntegrationResult {
	if current == nil || current.Mode != kimi.IntegrationModeDirect || !current.Applied {
		return current
	}
	home, err := n.controller.WorkHome()
	if err != nil {
		return current
	}
	updated := *current
	account, gateway := kimi.AccountScope(home), n.controller.Settings().GatewayURL
	updated.RouteCleanupPending = n.routeCache.get(filepath.Join(home, kimi.NativeWorkStore), account+"\x00"+gateway, 0, func() bool {
		return kimi.DirectGatewayRemains(home, account, gateway)
	})
	return &updated
}

func (n *Native) State() core.Document {
	var d core.Document
	var rev string
	if n.service.Store != nil {
		d, rev, _ = n.service.Store.Read()
	}
	return n.StateWithDoc(d, rev)
}

func (n *Native) StateWithDoc(d core.Document, _ string) core.Document {
	// The log summary may read history from disk on first use; it must happen
	// before Native.mu is held.
	operationLog := n.diagnostics.summary()
	status := n.controller.Status(context.Background())
	currentIntegration := n.integrationForState(status.Integration)
	profile := n.controller.ProfileStatus()
	n.mu.Lock()
	process := core.Document{}
	for k, v := range n.process {
		process[k] = v
	}
	desktop := nativeDesktopState(status)
	integration := core.Document{"state": "unchecked", "imported": false, "desktop": desktop, "reason": "native_import_not_verified"}
	if currentIntegration != nil {
		integration = integrationDocument(*currentIntegration)
		integration["desktop"] = desktop
	}
	var operation core.Document
	if n.operation != nil {
		operation = core.Document{}
		for k, v := range n.operation {
			operation[k] = v
		}
	}
	integration["autoSync"] = n.autoSync.status()
	if receipt, ok := n.publishedNativeImport(currentIntegration); ok {
		integration["nativeImport"] = receipt
	}
	out := core.Document{"kimiProcess": process, "integration": integration, "profile": profile, "nativeTransport": kimi.ManagedTransportInfo(), "operation": operation, "compatibility": n.compatibilitySnapshot(), "diagnostics": core.Document{"contract": n.contract, "nativeComponents": platform.Components(), "profileReason": n.profileReason, "operationLog": operationLog}}
	out["workCapabilities"] = n.workCapabilities
	available := n.predictionAvailable && !n.controller.PredictionClaimed()
	predReason := ""
	if !available {
		predReason = n.controller.PredictionUnavailableReason()
		if predReason == "" {
			predReason = "当前环境暂不可用，稍后将重新检查"
		}
	}
	out["promptPrediction"] = core.Document{"enabled": core.PromptPrediction(d), "available": available, "reason": predReason, "diagnostics": n.controller.PredictionDiagnostics()}
	if n.swarm.State == "" {
		out["swarm"] = kimi.SwarmSnapshot{State: kimi.SwarmStateUnknown, Reason: "work_swarm_not_checked"}
	} else {
		out["swarm"] = n.swarm
	}
	n.mu.Unlock()
	if n.quota != nil {
		for key, value := range n.quota.State() {
			out[key] = value
		}
	}
	out["accounts"] = n.accountsState()
	out["setup"] = n.byokState()
	if d != nil && n.policies != nil {
		policies := n.policies.State(d)
		for k, v := range policies {
			out[k] = v
		}
		out["directMode"] = n.directModeState(d, integration, core.Object(policies["search"]))
		out["kimiK3State"] = kimiK3State(d, currentIntegration, process["running"] == true)
		integration["autoTakeover"] = n.autoTakeover.status(core.AutoTakeover(d))
	} else {
		integration["autoTakeover"] = n.autoTakeover.status(false)
	}
	out["tools"] = n.toolsState(context.Background())
	out["webTools"] = n.web.State(core.Object(out["search"]))
	if status.Translation != nil && d != nil {
		if c, err := savedTranslationSettings(d); err == nil {
			out["translation"] = n.service.translationState(d, c, status.Translation)
		}
	}
	if d != nil {
		sb := core.ReadSidebarMenuSettings(d)
		var sbRuntime any = core.Document{"state": "disabled", "reason": "sidebar_menu_disabled"}
		if status.SidebarMenu != nil {
			sbRuntime = status.SidebarMenu
		} else if sb.Enabled {
			sbRuntime = core.Document{"state": "inactive", "reason": "no_managed_child"}
		}
		out["sidebarMenu"] = core.Document{"enabled": sb.Enabled, "runtime": sbRuntime}
	}
	return out
}
func integrationDocument(value kimi.IntegrationResult) core.Document {
	d := core.Document{"state": value.State, "imported": value.Imported, "changed": value.Changed,
		"applied": value.Applied, "adopted": value.Adopted}
	for field, text := range map[string]string{"reason": value.Reason, "accountDigest": value.AccountDigest,
		"profileKeyDigest": value.ProfileKeyDigest, "credentialRef": value.CredentialRef, "mode": value.Mode,
		"directSourceId": value.DirectSourceID} {
		if text != "" {
			d[field] = text
		}
	}
	if len(value.Aliases) > 0 {
		d["aliases"] = value.Aliases
	}
	if len(value.MissingModels) > 0 {
		d["missingModels"] = value.MissingModels
	}
	if len(value.MissingProviders) > 0 {
		d["missingProviders"] = value.MissingProviders
	}
	if value.Readback != nil {
		d["readback"] = value.Readback
	}
	if value.RouteCleanupPending {
		d["routeCleanupPending"] = true
	}
	return d
}

func (n *Native) Action(ctx context.Context, in core.Document) (any, error) {
	action := core.String(in["action"])
	profileMode := ""
	if value, present := in["profileMode"]; present {
		mode, valid := value.(string)
		if !valid || action != "launch-kimi" || (mode != kimi.ProfileModeOfficial && mode != kimi.ProfileModeExistingAuthorized) {
			n.logOperationRejected(action, "invalid_profile_mode")
			return nil, errors.New("invalid_profile_mode")
		}
		profileMode = mode
	}
	var swarmKey string
	var swarmEnabled bool
	if action == "set-swarm" {
		var ok bool
		if swarmEnabled, ok = in["enabled"].(bool); !ok {
			n.logOperationRejected(action, "invalid_swarm_mode")
			return nil, errors.New("invalid_swarm_mode")
		}
		swarmKey, _ = in["conversationKey"].(string)
		if !kimi.ValidSwarmConversationKey(swarmKey) {
			n.logOperationRejected(action, "invalid_swarm_conversation")
			return nil, errors.New("invalid_swarm_conversation")
		}
	}
	if action == "check-upstream" {
		parent, done := n.beginBackground()
		if done == nil || ctx.Err() != nil {
			if done != nil {
				done()
			}
			return nil, context.Canceled
		}
		defer done()
		probeCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(parent, cancel)
		defer stop()
		started := time.Now()
		connectionID := core.String(in["connectionId"])
		if connectionID == "" {
			n.logOperationRejected(action, "connection_unavailable")
			return nil, errors.New("connection_unavailable")
		}
		n.logOperationStarted("", action)
		checked, err := n.service.discover(probeCtx, core.Document{"connectionId": connectionID})
		if err != nil {
			n.logOperationFinished("", action, "", "failed", core.ErrorCode(err), time.Since(started).Milliseconds(), nil)
			return nil, err
		}
		result := checked.(core.Document)
		operation := core.Document{"id": core.String(in["id"]), "action": action, "connectionId": connectionID, "state": result["state"]}
		for _, key := range []string{"reason", "httpStatus", "modelCount"} {
			if value, ok := result[key]; ok {
				operation[key] = value
			}
		}
		n.logOperationFinished("", action, "", core.String(operation["state"]), core.String(operation["reason"]), time.Since(started).Milliseconds(), nil)
		return core.Document{"operation": operation}, nil
	}
	switch action {
	case "launch-kimi", "open-work", "restart-kimi", "connect-kimi", recoverIntegrationAction, "disconnect-models", "prepare-native", "remove-dns", "check-translation", "check-compatibility", "apply-connections", "account-capture", "account-begin-add", "account-complete-add", "account-cancel-add", "account-switch", "account-remove", "set-swarm":
	default:
		n.logOperationRejected(action, "native_preview_unavailable")
		return nil, errors.New("native_preview_unavailable")
	}
	if ctx.Err() != nil {
		return nil, errors.New("operation_wait_cancelled")
	}
	parent, done := n.beginBackground()
	if done == nil {
		return nil, context.Canceled
	}
	operationCtx, cancelOperation := context.WithCancel(parent)
	stopCancellation := context.AfterFunc(ctx, cancelOperation)
	id, err := n.beginOperation(operationCtx, action)
	if err != nil {
		stopCancellation()
		cancelOperation()
		done()
		n.logOperationRejected(action, core.ErrorCode(err))
		return nil, err
	}
	initial := core.Document{"id": id, "action": action, "state": "running"}
	n.logOperationStarted(id, action)
	offline := false
	if n.accounts != nil && n.controller != nil && (action == "account-switch" || action == "account-capture") {
		offline = n.controller.AccountOffline(operationCtx)
	}
	waitForResult := offline || action == "open-work"
	if !waitForResult {
		stopCancellation()
		cancelOperation()
		operationCtx = parent
	}
	run := func() error {
		defer done()
		defer stopCancellation()
		defer cancelOperation()
		timeout := 45 * time.Second
		if action == "prepare-native" || action == "remove-dns" || action == "connect-kimi" || action == "disconnect-models" || action == recoverIntegrationAction {
			// Both import routes settle the BYOK gate first, and that can need one
			// administrator prompt. The launch, the bridge budget (and one OpenWork
			// retry if Kimi was hidden in the tray) all share this deadline.
			timeout = 180 * time.Second
		} else if strings.HasPrefix(action, "account-") {
			timeout = 90 * time.Second
		}
		deadline, cancel := context.WithTimeout(operationCtx, timeout)
		defer cancel()
		var err error
		var result any
		state := "done"
		switch action {
		case "check-compatibility":
			report := n.runCompatibilityCheck(deadline, nil, true)
			result = core.Document{"compatibility": report}
		case recoverIntegrationAction:
			result, state, err = n.recoverIntegration(deadline, id)
		case "set-swarm":
			result, err = n.setSwarm(deadline, swarmKey, swarmEnabled)
		case "account-capture", "account-begin-add", "account-complete-add", "account-cancel-add", "account-switch", "account-remove":
			if !offline && action != "account-remove" && n.accountSwitchWriteBlocked() {
				err = errors.New(kimi.CompatErrAccountSwitchBlocked)
				break
			}
			if n.accounts == nil {
				err = errors.New("account_switch_unavailable")
				break
			}
			result, err = n.accounts.action(deadline, in, offline)
			if err == nil {
				if action == "account-remove" || action == "account-capture" || action == "account-complete-add" {
					// A removal or a fresh capture resolves whatever the previous
					// activation reported. Keeping it would leave the overview page
					// showing a failure or a rollback that no longer describes anything.
					n.clearStaleAccountActivation()
				}
				if action == "account-switch" {
					if offline {
						n.mu.Lock()
						n.resetPendingAccountRetryLocked()
						if state, ok := result.(core.Document); ok {
							if activation, ok := state["activation"].(kimi.AccountActivation); ok {
								n.accountActivation = core.Document{"state": activation.State, "accountId": activation.AccountID, "verified": activation.Verified}
							}
						}
						n.mu.Unlock()
					}
					_ = n.reconfigurePoliciesFromStore()
				}
				n.mu.Lock()
				cache := n.accountQuotas
				n.mu.Unlock()
				if cache != nil {
					cache.invalidate("")
				}
				if offline {
					// Offline switch already persisted the next-launch account cleanly; refresh
					// quota in background so POST /api/actions returns immediately instead of
					// stalling the account switcher on network round-trips.
					go func() {
						bgCtx, bgCancel := context.WithTimeout(n.backgroundContext(context.Background()), 15*time.Second)
						defer bgCancel()
						n.refreshAccountQuota(bgCtx)
					}()
				} else {
					n.refreshAccountQuota(deadline)
				}
			}
		case "launch-kimi":
			if profileMode == kimi.ProfileModeExistingAuthorized {
				if err = n.refreshControllerInstallationForce(); err == nil {
					err = n.controller.StartWithExistingLogin(deadline)
				}
				if err == nil {
					err = n.syncWorkHome()
				}
			} else {
				err = n.startManagedOfficial(deadline)
			}
		case "open-work":
			err = n.openWork(deadline)
		case "restart-kimi":
			if err = n.refreshControllerInstallationForce(); err == nil {
				err = n.controller.RestartOfficial(deadline)
			}
			if err == nil {
				err = n.syncWorkHome()
			}
		case "disconnect-models":
			n.setOperationStage(id, diagnosticStageDisconnectModels)
			var removed kimi.DisconnectResult
			removed, err = n.disconnectModelsWithAutoStart(deadline)
			removed, err = n.recoverDisconnectFeatureDisabled(deadline, id, removed, err)
			if err == nil && !removed.OK {
				reason := removed.Reason
				if reason == "" {
					reason = "model_disconnect_failed"
				}
				// Even when official Kimi defers applying a disconnect until restart,
				// mark autoSync as disconnected so restarting Kimi does not immediately
				// re-import the models the user just asked to remove.
				if removed.State == kimi.ImportStateRequiresRestart && removed.Reason == "model_disconnect_deferred" {
					n.autoSync.reset()
				}
				err = errors.New(reason)
			}
			if err == nil {
				state = "removed"
				_ = n.reconfigurePoliciesFromStore()
			}
			if removed.OK || removed.State != "" || removed.Reason != "" {
				result = removed
				if err == nil && in["removeDns"] == true {
					dnsErr := n.removeBYOK(deadline)
					result = struct {
						kimi.DisconnectResult
						DNSRemoved bool   `json:"dnsRemoved"`
						DNSWarning string `json:"dnsWarning,omitempty"`
					}{removed, dnsErr == nil, core.ErrorCode(dnsErr)}
				}
			}
		case "connect-kimi", "prepare-native":
			result, state, err = n.runPrepareImport(deadline, id)
		case "remove-dns":
			err = n.removeBYOK(deadline)
			state = "removed"
		case "apply-connections":
			n.service.mutation.Lock()
			d, _, e := n.service.Store.Read()
			err = e
			if err == nil {
				err = n.service.authorizeConnectionCredentials(d)
			}
			if err == nil {
				err = n.service.OnConfig(d)
			}
			n.service.mutation.Unlock()
		case "check-translation":
			d, _, e := n.service.Store.Read()
			err = e
			if e == nil {
				_, err = n.service.translationAction(deadline, "/api/translation/preview", core.Document{"settings": d["translation"]})
			}
		}
		if waitForResult && err == nil {
			initial["state"] = state
			if result != nil {
				initial["result"] = result
			}
		}
		n.finishOperation(id, state, result, err)
		return err
	}
	if waitForResult {
		if err := run(); err != nil {
			return nil, err
		}
	} else {
		go run()
	}
	return core.Document{"operation": initial}, nil
}

func (n *Native) reconfigurePoliciesFromStore() error {
	if n.policies == nil || n.service == nil || n.service.Store == nil {
		return nil
	}
	d, _, err := n.service.Store.Read()
	if err != nil {
		return err
	}
	return n.policies.Configure(d)
}

func (n *Native) runPrepareImport(ctx context.Context, id string) (any, string, error) {
	if n.modelSyncWriteBlocked() {
		return nil, "", errors.New(kimi.CompatErrModelSyncBlocked)
	}
	n.cleanupOrphanedLegacy()
	n.setOperationStage(id, diagnosticStagePrepare)
	if err := n.prepareBYOK(ctx); err != nil {
		return nil, "", err
	}
	imported, err := n.importConfiguredModels(ctx, id, diagnosticStageImportDirect)
	if err == nil {
		err = importResultError(imported)
	}
	if err == nil {
		_ = n.reconfigurePoliciesFromStore()
	}
	state := imported.State
	if state == "" || state == kimi.ImportStateAccepted || state == kimi.ImportStateApplied {
		state = "prepared"
	}
	if !importReceiptPresent(imported) {
		return nil, state, err
	}
	return imported, state, err
}

type nativeRecoveryResult struct {
	*kimi.ImportResult
	Compatibility kimi.CompatibilityReport `json:"compatibility"`
}

func (n *Native) recoverIntegration(ctx context.Context, id string) (nativeRecoveryResult, string, error) {
	n.setOperationStage(id, diagnosticStageRedetect)
	if err := n.refreshControllerInstallationForce(); err != nil {
		return nativeRecoveryResult{}, "", err
	}
	n.setOperationStage(id, diagnosticStageCompatibility)
	n.tryRecoveryRules(ctx)
	result := nativeRecoveryResult{Compatibility: n.runCompatibilityCheck(ctx, nil, true)}
	if n.modelSyncWriteBlocked() {
		if n.service.Updates != nil {
			n.startBackground(n.checkRecoveryAppUpdate)
		}
		return result, "", errors.New(kimi.CompatErrModelSyncBlocked)
	}
	if err := ctx.Err(); err != nil {
		return result, "", err
	}

	n.setOperationStage(id, diagnosticStagePrepare)
	n.cleanupOrphanedLegacy()
	if err := n.prepareBYOK(ctx); err != nil {
		return result, "", err
	}
	n.setOperationStage(id, diagnosticStageTakeover)
	if !n.managedKimiRunning() {
		running, err := n.recoveryOfficialRunning()
		if err != nil {
			return result, "", err
		}
		if running {
			err = n.restartManagedOfficial(ctx)
		} else {
			err = n.ensureManagedKimi(ctx)
		}
		if err != nil {
			return result, "", err
		}
	}
	if err := n.syncWorkHome(); err != nil {
		return result, "", err
	}

	d, _, err := n.service.Store.Read()
	if err != nil {
		return result, "", err
	}
	if n.autoTakeover != nil {
		n.autoTakeover.recoverySucceeded(core.AutoTakeover(d))
	}
	state := "prepared"
	if len(core.Rows(d["models"])) > 0 {
		imported, err := n.importConfiguredModels(ctx, id, diagnosticStageImportModels)
		if importReceiptPresent(imported) {
			result.ImportResult = &imported
		}
		if err == nil {
			err = importResultError(imported)
		}
		if err != nil {
			return result, state, err
		}
		if imported.State != "" && imported.State != kimi.ImportStateApplied &&
			(imported.State != kimi.ImportStateAccepted || !imported.Applied) {
			state = imported.State
		}
		_ = n.reconfigurePoliciesFromStore()
	}
	return result, state, nil
}

func (n *Native) recoveryOfficialRunning() (bool, error) {
	if n.runningProbe != nil {
		return n.runningProbe(), nil
	}
	application := n.controller.Settings().Installation.Application
	if application == "" {
		return false, errors.New("kimi_application_missing")
	}
	pids, known, reason := kimi.WithIdentityTimeout(application)
	if !known {
		return false, errors.New(reason)
	}
	return len(pids) > 0, nil
}

func (n *Native) importConfiguredModels(ctx context.Context, id, directStage string) (kimi.ImportResult, error) {
	run, stage := n.importModelsWithAutoStart, diagnosticStageImportModels
	if n.isDirectMode() {
		run, stage = n.importDirect, directStage
	}
	n.setOperationStage(id, stage)
	imported, err := run(ctx)
	return retryAfterStaleFeatureDisabled(n, ctx, firstCode(imported.Reason, core.ErrorCode(err)), imported, err, run)
}

func (n *Native) openWork(ctx context.Context) error {
	open := n.autoOpenWork
	if open == nil {
		open = n.controller.OpenWork
	}
	err := open(ctx)
	if core.ErrorCode(err) != "native_bridge_waiting_work" || n.autoLaunch == nil {
		return err
	}
	if err := n.ensureManagedKimi(ctx); err != nil {
		return err
	}
	return open(ctx)
}

func (n *Native) startManagedOfficial(ctx context.Context) error {
	if err := n.refreshControllerInstallationForce(); err != nil {
		return err
	}
	if err := n.controller.StartOfficial(ctx); err != nil {
		return err
	}
	return n.syncWorkHome()
}

// managedKimiRunning reports whether the managed application this build
// launched is still up. managedProbe places the answer without starting one.
func (n *Native) managedKimiRunning() bool {
	if n.managedProbe != nil {
		return n.managedProbe()
	}
	return n.controller != nil && n.controller.HasManagedBridge()
}

func (n *Native) ensureManagedKimi(ctx context.Context) error {
	if n.controller == nil || n.controller.HasManagedBridge() || n.autoLaunch == nil {
		return nil
	}
	return n.autoLaunch(ctx)
}

func runWithManagedKimi[T any](
	ctx context.Context,
	ensure func(context.Context) error,
	openWork func(context.Context) error,
	run func(context.Context) (T, error),
	waitingWork func(T) bool,
) (T, error) {
	var zero T
	if err := ensure(ctx); err != nil {
		return zero, err
	}
	result, err := run(ctx)
	if err == nil && waitingWork(result) && openWork != nil {
		if openErr := openWork(ctx); openErr == nil {
			result, err = run(ctx)
		}
	}
	return result, err
}

func importWaitingWork(result kimi.ImportResult) bool {
	return !result.OK && result.State == kimi.ImportStateWaitingWork
}

func disconnectWaitingWork(result kimi.DisconnectResult) bool {
	return !result.OK && result.State == kimi.ImportStateWaitingWork
}

func (n *Native) importModelsWithAutoStart(ctx context.Context) (kimi.ImportResult, error) {
	run := n.importModels
	if run == nil {
		run = n.controller.ImportModelsAuthorized
	}
	return runWithManagedKimi(ctx, n.ensureManagedKimi, n.autoOpenWork, run, importWaitingWork)
}

func (n *Native) disconnectModelsWithAutoStart(ctx context.Context) (kimi.DisconnectResult, error) {
	return n.disconnectModelsWithEnsure(ctx, n.ensureManagedKimi)
}

func (n *Native) disconnectModelsWithEnsure(ctx context.Context, ensure func(context.Context) error) (kimi.DisconnectResult, error) {
	run := n.disconnectModels
	if run == nil {
		run = n.controller.DisconnectModelsAuthorized
	}
	return runWithManagedKimi(ctx, ensure, n.autoOpenWork, run, disconnectWaitingWork)
}

// importDirect runs one Direct Mode import. The request holds the provider keys,
// so it stays local to this call: it is never stored on the operation, in a
// state file or in the settings.
func (n *Native) importDirect(ctx context.Context) (kimi.ImportResult, error) {
	return n.importDirectWithEnsure(ctx, n.ensureManagedKimi)
}

// importDirectWithEnsure is importDirect with the launch step left to the
// caller. A background write passes a no-op: it must never start Kimi.
func (n *Native) importDirectWithEnsure(ctx context.Context, ensure func(context.Context) error) (kimi.ImportResult, error) {
	request, err := n.directImportFor()
	if err != nil {
		return kimi.ImportResult{State: kimi.ImportStateFailed, Reason: core.ErrorCode(err)}, err
	}
	defer func() {
		request = kimi.DirectImportRequest{}
	}()
	run := n.importDirectModels
	if run == nil {
		run = n.controller.ImportDirectAuthorized
	}
	return runWithManagedKimi(ctx, ensure, n.autoOpenWork,
		func(ctx context.Context) (kimi.ImportResult, error) {
			return run(ctx, request)
		}, importWaitingWork)
}

// beginOperation reserves the next slot for an explicit action when a
// background write is in progress. A manual prepare snapshots the catalog
// after taking the slot so its completion can settle that save generation.
func (n *Native) beginOperation(ctx context.Context, action string) (string, error) {
	n.mu.Lock()
	if n.opWaiter || (n.operation["state"] == "running" && n.operation["action"] != "auto-sync") {
		n.mu.Unlock()
		return "", errors.New("operation_busy")
	}
	if ctx.Err() != nil {
		n.mu.Unlock()
		return "", errors.New("operation_wait_cancelled")
	}
	n.autoSync.suspend()
	if n.operation["state"] == "running" {
		n.opWaiter = true
		n.opIdle = make(chan struct{})
		idle := n.opIdle
		n.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
		}
		n.mu.Lock()
		n.opWaiter = false
		if ctx.Err() != nil {
			n.autoSync.resume()
			n.mu.Unlock()
			return "", errors.New("operation_wait_cancelled")
		}
	}
	id := RandomKey()[:16]
	n.operation = core.Document{"id": id, "action": action, "state": "running", "startedAt": time.Now().UnixMilli()}
	n.opSuspended = true
	n.invalidateState("operation")
	n.mu.Unlock()
	if action == "connect-kimi" || action == "prepare-native" || action == recoverIntegrationAction {
		digest := n.currentSurfaceDigest()
		n.mu.Lock()
		n.recordOperationStartLocked(id, digest)
		n.mu.Unlock()
	}
	return id, nil
}

func (n *Native) invalidateState(topics ...string) {
	if n != nil && n.service != nil {
		n.service.InvalidateState(topics...)
	}
}

func (n *Native) isOperationRunning() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.operation["state"] == "running"
}

func (n *Native) tryBeginBackgroundOperation(action string) (string, bool) {
	if !n.mu.TryLock() {
		return "", false
	}
	defer n.mu.Unlock()
	if n.opWaiter || n.operation["state"] == "running" {
		return "", false
	}
	if action == autoTakeoverAction && (n.compatibility.Guards.ModelSyncWriteBlocked || n.autoSync.isDisconnected()) {
		return "", false
	}
	n.autoSync.suspend()
	id := RandomKey()[:16]
	n.operation = core.Document{"id": id, "action": action, "state": "running", "startedAt": time.Now().UnixMilli()}
	n.opSuspended = true
	n.invalidateState("operation")
	return id, true
}

func (n *Native) notifyOperationIdleLocked() {
	if n.opIdle != nil {
		close(n.opIdle)
		n.opIdle = nil
	}
}

func (n *Native) recordOperationStartLocked(id, digest string) {
	if digest == "" || n.operation["id"] != id {
		return
	}
	if n.operationStart == nil {
		n.operationStart = map[string]string{}
	}
	n.operationStart[id] = digest
}

// releaseOperation frees a claimed operation slot without publishing an outcome.
// It is the shutdown path: nothing ran, so nothing is recorded.
func (n *Native) releaseOperation(id string) {
	n.mu.Lock()
	if n.operation["id"] == id && n.operation["state"] == "running" {
		if n.opSuspended {
			n.opSuspended = false
			n.autoSync.resume()
		}
		n.operation = nil
		n.notifyOperationIdleLocked()
		n.invalidateState("operation")
	}
	delete(n.operationStart, id)
	n.mu.Unlock()
}

func (n *Native) finishOperation(id, state string, result any, err error) {
	finishedAt := time.Now()
	n.mu.Lock()
	if n.operation["id"] != id || n.operation["state"] != "running" {
		n.mu.Unlock()
		return
	}
	n.operation["finishedAt"] = finishedAt.UnixMilli()
	if errors.Is(err, kimi.ErrUnmanagedKimiRunning) {
		state = "waiting-kimi-exit"
	} else if err != nil {
		state = "failed"
	}
	n.operation["state"] = state
	if result != nil {
		n.operation["result"] = result
	}
	reason := ""
	if err != nil {
		reason = core.ErrorCode(err)
		n.operation["reason"] = reason
	}
	action := core.String(n.operation["action"])
	// The surface this manual prepare started from travels with the completion;
	// the entry is consumed here so a later operation cannot inherit it.
	startedDigest := n.operationStart[id]
	delete(n.operationStart, id)
	finishedDisconnect := action == "disconnect-models" && err == nil
	autoRemoved, _ := result.(kimi.DisconnectResult)
	recovery, finishedRecovery := result.(nativeRecoveryResult)
	if finishedDisconnect || action == "auto-sync" && err == nil && autoRemoved.OK ||
		finishedRecovery && err == nil && recovery.ImportResult == nil {
		n.receipt = nil
	}
	if finishedDisconnect {
		n.autoSync.reset()
	}
	stage := core.String(n.operation["stage"])
	duration := finishedAt.UnixMilli() - documentInt64(n.operation["startedAt"])
	if duration < 0 {
		duration = 0
	}
	// The receipt outlives the operation: a later open-work or compatibility check
	// replaces Native.operation but must not take a pending restart with it. It is
	// recorded under the same lock that published this operation, so a newer
	// operation cannot interleave with it.
	n.rememberImportReceiptLocked(action, result)
	n.invalidateState("operation", "integration")
	if strings.HasPrefix(action, "account-") {
		n.invalidateState("accounts")
	}
	suspended := n.opSuspended
	n.opSuspended = false
	n.notifyOperationIdleLocked()
	n.mu.Unlock()
	// The diagnostic write happens with Native.mu released: a stalled disk must
	// not block readers of the operation state, and a failed write is ignored.
	logResult := result
	if finishedRecovery {
		logResult = recovery.ImportResult
	}
	if reason == "" {
		if imported := diagnosticImportOf(logResult); imported != nil {
			reason = imported.Reason
		}
	}
	n.logOperationFinished(id, action, stage, state, reason, duration, logResult)
	if !finishedDisconnect {
		syncAction := action
		if action == recoverIntegrationAction {
			syncAction = "connect-kimi"
		}
		n.autoSync.operationFinished(syncAction, startedDigest, result, err)
		if finishedRecovery && err == nil {
			n.autoSync.settleRecovery(startedDigest, recovery.ImportResult)
		}
	}
	if suspended {
		n.autoSync.resume()
	}
}
func (n *Native) translate(ctx context.Context, reply kimi.TranslationReply) (any, error) {
	fail := func(code string) (any, error) { return core.Document{"error": code}, nil }
	input := core.Object(reply.Value)
	text, ok := input["text"].(string)
	if !ok || text == "" || len(text) > 524288 {
		return fail("translation_input_invalid")
	}
	protected, ok := input["protectedTexts"].([]any)
	if !ok || len(protected) > 1024 {
		return fail("translation_input_invalid")
	}
	pieces := []string{}
	total := 0
	for _, v := range protected {
		s, ok := v.(string)
		if !ok || len(s) > 524288 {
			return fail("translation_input_invalid")
		}
		total += len(s)
		if total > 1048576 {
			return fail("translation_input_invalid")
		}
		pieces = append(pieces, s)
	}
	select {
	case n.jobs <- struct{}{}:
		defer func() { <-n.jobs }()
	default:
		return fail("translation_busy")
	}
	d, _, e := n.service.Store.Read()
	if e != nil {
		return fail("translation_invalid_config")
	}
	c, e := savedTranslationSettings(d)
	if e != nil {
		return fail("translation_invalid_config")
	}
	if !c.Enabled {
		return fail("translation_disabled")
	}
	translated, e := core.NewTranslator().Translate(ctx, text, c, n.service.translationKey(d, c), pieces)
	if e != nil {
		return fail(core.ErrorCode(e))
	}
	return core.Document{"text": translated}, nil
}
