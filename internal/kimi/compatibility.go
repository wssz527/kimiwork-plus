package kimi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	CompatStatusVerified       = "verified"
	CompatStatusNewVersionPass = "new_version_ok"
	CompatStatusDegraded       = "degraded"
	CompatStatusUnavailable    = "unavailable"
	CompatStatusChecking       = "checking"

	CheckStatusPass        = "pass"
	CheckStatusFail        = "fail"
	CheckStatusUnavailable = "unavailable"
	CheckStatusAbsent      = "absent"

	StoreFormatProfiles = "profiles"
	StoreFormatAccounts = "accounts"
	StoreFormatAbsent   = "absent"
	StoreFormatUnknown  = "unknown"
	StoreFormatInvalid  = "invalid"

	FeatureModelSync     = "model_sync"
	FeatureAccountSwitch = "account_switch"

	CompatErrModelSyncBlocked     = "compat_model_sync_blocked"
	CompatErrAccountSwitchBlocked = "compat_account_switch_blocked"

	maxPreloadInspectBytes = 2 << 20
)

// Deprecated: compatibility is determined by the probes in CheckCompatibility.
var VerifiedOfficialVersions = []string{}

type CompatRulesOverride struct {
	ExtraAgentAPISymbols []string          `json:"extraAgentApiSymbols,omitempty"`
	ExtraClawAPISymbols  []string          `json:"extraClawApiSymbols,omitempty"`
	KnownIssues          map[string]string `json:"knownIssues,omitempty"`
	RulesVersion         string            `json:"rulesVersion,omitempty"`
}

type compatRulesState struct {
	rules  *CompatRulesOverride
	epoch  uint64
	digest string
}

var compatRulesOverride atomic.Pointer[compatRulesState]
var defaultCompatRules = compatRulesState{digest: sha256Hex("null")}

func currentCompatRules() *compatRulesState {
	if rules := compatRulesOverride.Load(); rules != nil {
		return rules
	}
	return &defaultCompatRules
}

func SetCompatRulesOverride(rules *CompatRulesOverride) {
	var copied *CompatRulesOverride
	if rules != nil {
		copied = &CompatRulesOverride{
			ExtraAgentAPISymbols: slices.Clone(rules.ExtraAgentAPISymbols),
			ExtraClawAPISymbols:  slices.Clone(rules.ExtraClawAPISymbols),
			KnownIssues:          maps.Clone(rules.KnownIssues), RulesVersion: rules.RulesVersion,
		}
	}
	encoded, _ := json.Marshal(copied)
	digest := sha256Hex(string(encoded))
	for {
		prior := compatRulesOverride.Load()
		epoch := uint64(1)
		if prior != nil {
			epoch = prior.epoch + 1
		}
		if compatRulesOverride.CompareAndSwap(prior, &compatRulesState{rules: copied, epoch: epoch, digest: digest}) {
			return
		}
	}
}

type CompatibilityReport struct {
	Status                string              `json:"status"`
	Summary               string              `json:"summary"`
	OfficialVersion       string              `json:"officialVersion,omitempty"`
	VerifiedVersion       bool                `json:"verifiedVersion"`
	VerifiedVersions      []string            `json:"verifiedVersions,omitempty"`
	DiagnosticFingerprint string              `json:"diagnosticFingerprint,omitempty"`
	KernelVersion         string              `json:"kernelVersion,omitempty"`
	KernelCommit          string              `json:"kernelCommit,omitempty"`
	ArchiveSHA256         string              `json:"archiveSha256,omitempty"`
	VersionChanged        bool                `json:"versionChanged,omitempty"`
	PreviousVersion       string              `json:"previousVersion,omitempty"`
	PreviousKernelCommit  string              `json:"previousKernelCommit,omitempty"`
	CheckedAt             int64               `json:"checkedAt"`
	Checks                CompatibilityChecks `json:"checks"`
	AffectedFeatures      []AffectedFeature   `json:"affectedFeatures"`
	Guards                CompatibilityGuards `json:"guards"`
}

type CompatibilityChecks struct {
	Catalog     CatalogCompatCheck     `json:"catalog"`
	AccountAPI  AccountAPICompatCheck  `json:"accountApi"`
	StoreFormat StoreFormatCompatCheck `json:"storeFormat"`
}

type CatalogCompatCheck struct {
	Status        string `json:"status"`
	ContractState string `json:"contractState,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Parser        string `json:"parser,omitempty"`
	ModelCount    int    `json:"modelCount,omitempty"`
	AcceptedCount int    `json:"acceptedCount,omitempty"`
}

type AccountAPICompatCheck struct {
	Status          string `json:"status"`
	Source          string `json:"source,omitempty"`
	GetUserProfile  bool   `json:"getUserProfile"`
	GetByokProfile  bool   `json:"getByokProfile"`
	ByokSourcesList bool   `json:"byokSourcesList"`
	ModelImportAPI  bool   `json:"modelImportApi"`
	Reason          string `json:"reason,omitempty"`
}

type StoreFormatCompatCheck struct {
	Status string `json:"status"`
	Format string `json:"format"`
	Reason string `json:"reason,omitempty"`
}

type AffectedFeature struct {
	Feature      string `json:"feature"`
	Label        string `json:"label"`
	Reason       string `json:"reason"`
	WriteBlocked bool   `json:"writeBlocked"`
}

type CompatibilityGuards struct {
	ModelSyncWriteBlocked     bool `json:"modelSyncWriteBlocked"`
	AccountSwitchWriteBlocked bool `json:"accountSwitchWriteBlocked"`
}

// CompatibilityOptions configures one read-only compatibility self-check.
type CompatibilityOptions struct {
	StateDir     string
	Installation Installation
	WorkHome     string
	Models       []Model
	Contract     *ContractResult
	Capabilities *WorkCapabilities
	LiveAPIs     *AccountAPICompatCheck
	Previous     *OfficialObservation
	Platform     string
	Env          map[string]string
	Executor     ExecutorConfig
	SkipProcess  bool
}

// OfficialObservation records the last observed official Kimi fingerprint on
// disk so restarts and background updates detect version or kernel shifts.
type OfficialObservation struct {
	stateDir        string
	OfficialVersion string `json:"officialVersion,omitempty"`
	KernelVersion   string `json:"kernelVersion,omitempty"`
	KernelCommit    string `json:"kernelCommit,omitempty"`
	ArchiveSHA256   string `json:"archiveSha256,omitempty"`
	StoreFormat     string `json:"storeFormat,omitempty"`
	Status          string `json:"status,omitempty"`
	CheckedAt       int64  `json:"checkedAt,omitempty"`
}

// OfficialFingerprint captures cheap stat/metadata fields so a periodic watcher
// can tell when the official Kimi install, kernel bundle or BYOK store changed
// without hashing the 200MB archive on every tick.
type OfficialFingerprint struct {
	ArchivePath     string
	ArchiveModTime  int64
	ArchiveSize     int64
	OfficialVersion string
	KernelVersion   string
	KernelCommit    string
	StoreExists     bool
	StoreModTime    int64
	StoreSize       int64
}

func ReadOfficialFingerprint(installation Installation, workHome string) OfficialFingerprint {
	fp := OfficialFingerprint{
		ArchivePath:     installation.Archive,
		OfficialVersion: installation.Version,
	}
	if installation.Archive != "" {
		info, err := os.Stat(installation.Archive)
		if err == nil {
			fp.ArchiveModTime = info.ModTime().UnixNano()
			fp.ArchiveSize = info.Size()
		}
		if version := installedVersionWithInfo(installation.Archive, info, err); version != "" {
			fp.OfficialVersion = version
		}
		fp.KernelVersion, fp.KernelCommit = readKernelMetadata(installation.Archive)
	}
	if workHome != "" {
		if info, err := os.Stat(filepath.Join(workHome, NativeWorkStore)); err == nil {
			fp.StoreExists = true
			fp.StoreModTime = info.ModTime().UnixNano()
			fp.StoreSize = info.Size()
		}
	}
	return fp
}

func readKernelMetadata(archive string) (version, commit string) {
	if archive == "" {
		return "", ""
	}
	return cachedKernelMetadata(filepath.Join(filepath.Dir(archive), "resources", "daimon-bundle", "bundle.json"))
}

func loadKernelMetadata(bundleManifest string) (version, commit string) {
	data, err := readCapabilityFile(bundleManifest, 64<<10)
	if err != nil {
		return "", ""
	}
	var metadata struct {
		Version      string `json:"version"`
		KernelCommit string `json:"kernelCommit"`
	}
	if json.Unmarshal(data, &metadata) != nil {
		return "", ""
	}
	if len(metadata.Version) <= 128 {
		version = metadata.Version
	}
	if len(metadata.KernelCommit) <= 128 {
		commit = metadata.KernelCommit
	}
	return version, commit
}

// CheckCompatibility runs the full read-only self-check suite:
//  1. Model catalog parser probe (Inspect)
//  2. Account & model bridge API presence (getUserProfile, getByokProfile / byokSources.list)
//  3. BYOK store format (profiles vs accounts)
//
// Nothing here starts, stops or writes to the official application.
func CheckCompatibility(ctx context.Context, opts CompatibilityOptions) (CompatibilityReport, ContractResult) {
	archive := opts.Installation.Archive
	var contract ContractResult
	var apiCheck AccountAPICompatCheck
	if opts.Contract != nil {
		contract = *opts.Contract
		apiCheck = InspectPreloadAPIs(firstNonEmpty(archive, contract.Archive))
	} else {
		stateDir := opts.StateDir
		if stateDir == "" && opts.Previous != nil {
			stateDir = opts.Previous.stateDir
		}
		probe := inspectStatic(ctx, ProbeOptions{Archive: archive, StateDir: stateDir, Models: opts.Models,
			Platform: opts.Platform, Env: opts.Env, Executor: opts.Executor, SkipProcess: opts.SkipProcess}, true, true)
		contract, apiCheck = probe.Contract, probe.Preload
	}
	if archive == "" {
		archive = contract.Archive
	}

	version := firstNonEmpty(contract.Version, opts.Installation.Version)
	if version == "" && archive != "" {
		version = InstalledVersion(archive)
	}

	var kernelVersion, kernelCommit string
	if opts.Capabilities != nil {
		kernelVersion = opts.Capabilities.KernelVersion
		kernelCommit = opts.Capabilities.KernelCommit
	}
	if kernelVersion == "" && kernelCommit == "" && archive != "" {
		kernelVersion, kernelCommit = readKernelMetadata(archive)
	}

	catalogCheck := buildCatalogCheck(contract)
	if opts.LiveAPIs != nil && opts.LiveAPIs.Source == "live" {
		apiCheck = mergeLiveAPICheck(apiCheck, *opts.LiveAPIs)
	}
	storeCheck := InspectStoreFormat(opts.WorkHome)

	archiveHash := contract.SHA256
	if archiveHash == "" && archive != "" && catalogCheck.Status != CheckStatusUnavailable {
		archiveHash, _ = HashFile(archive)
	}
	report := CompatibilityReport{
		OfficialVersion:  version,
		VerifiedVersions: slices.Clone(VerifiedOfficialVersions),
		KernelVersion:    kernelVersion,
		KernelCommit:     kernelCommit,
		ArchiveSHA256:    archiveHash,
		CheckedAt:        time.Now().UnixMilli(),
		Checks: CompatibilityChecks{
			Catalog:     catalogCheck,
			AccountAPI:  apiCheck,
			StoreFormat: storeCheck,
		},
		AffectedFeatures: []AffectedFeature{},
	}

	if opts.Previous != nil {
		prevVer := strings.TrimSpace(opts.Previous.OfficialVersion)
		prevCommit := strings.TrimSpace(opts.Previous.KernelCommit)
		if metadataChanged(prevVer, version) || metadataChanged(opts.Previous.KernelVersion, kernelVersion) ||
			metadataChanged(prevCommit, kernelCommit) || metadataChanged(opts.Previous.ArchiveSHA256, archiveHash) {
			report.VersionChanged = true
			report.PreviousVersion = prevVer
			report.PreviousKernelCommit = prevCommit
		}
	}

	if catalogCheck.Status == CheckStatusUnavailable {
		report.Status = CompatStatusUnavailable
		report.Summary = "未检测到官方 Kimi"
		report.Guards = CompatibilityGuards{
			ModelSyncWriteBlocked:     true,
			AccountSwitchWriteBlocked: true,
		}
		report.DiagnosticFingerprint = CompatibilityFingerprintSummary(report)
		return report, contract
	}

	modelSyncReasons := []string{}
	if catalogCheck.Status != CheckStatusPass {
		modelSyncReasons = append(modelSyncReasons, firstNonEmpty(catalogCheck.Reason, "catalog_probe_failed"))
	}
	if !apiCheck.GetByokProfile && !apiCheck.ByokSourcesList {
		modelSyncReasons = append(modelSyncReasons, "model_readback_api_missing")
	}
	if !apiCheck.ModelImportAPI {
		modelSyncReasons = append(modelSyncReasons, "model_import_api_missing")
	}
	if storeCheck.Status == CheckStatusFail {
		modelSyncReasons = append(modelSyncReasons, firstNonEmpty(storeCheck.Reason, "store_format_unsupported"))
	}

	accountSwitchReasons := []string{}
	if !apiCheck.GetUserProfile {
		accountSwitchReasons = append(accountSwitchReasons, "account_profile_api_missing")
	}

	if len(modelSyncReasons) > 0 {
		report.Guards.ModelSyncWriteBlocked = true
		report.AffectedFeatures = append(report.AffectedFeatures, AffectedFeature{
			Feature:      FeatureModelSync,
			Label:        "模型同步不可用",
			Reason:       strings.Join(modelSyncReasons, ","),
			WriteBlocked: true,
		})
	}
	if len(accountSwitchReasons) > 0 {
		report.Guards.AccountSwitchWriteBlocked = true
		report.AffectedFeatures = append(report.AffectedFeatures, AffectedFeature{
			Feature:      FeatureAccountSwitch,
			Label:        "账号切换不可用",
			Reason:       strings.Join(accountSwitchReasons, ","),
			WriteBlocked: true,
		})
	}

	if len(report.AffectedFeatures) > 0 {
		report.Status = CompatStatusDegraded
		labels := make([]string, 0, len(report.AffectedFeatures))
		for _, item := range report.AffectedFeatures {
			labels = append(labels, item.Label)
		}
		report.Summary = strings.Join(labels, "、")
	} else {
		report.Status = CompatStatusVerified
		report.Summary = "兼容"
		report.VerifiedVersion = true
	}
	report.DiagnosticFingerprint = CompatibilityFingerprintSummary(report)
	return report, contract
}

func metadataChanged(previous, current string) bool {
	previous, current = strings.TrimSpace(previous), strings.TrimSpace(current)
	return previous != "" && current != "" && previous != current
}

var (
	compatVersionPattern = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6}){1,3}(-(alpha|beta|rc|preview|dev)([.-]?[0-9]{1,6})?)?$`)
	compatCommitPattern  = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	compatSHA256Pattern  = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

func CompatibilityFingerprintSummary(report CompatibilityReport) string {
	version := func(value string) string {
		if compatVersionPattern.MatchString(value) {
			return value
		}
		return ""
	}
	commit, archive := "", ""
	if compatCommitPattern.MatchString(report.KernelCommit) {
		commit = report.KernelCommit
	}
	if compatSHA256Pattern.MatchString(report.ArchiveSHA256) {
		archive = report.ArchiveSHA256[:16]
	}
	status := ""
	switch report.Status {
	case CompatStatusVerified, CompatStatusNewVersionPass, CompatStatusDegraded, CompatStatusUnavailable, CompatStatusChecking:
		status = report.Status
	}
	var out strings.Builder
	fmt.Fprintf(&out, "officialVersion=%s\nkernelVersion=%s\nkernelCommit=%s\narchiveSha256=%s\nstatus=%s\n",
		version(report.OfficialVersion), version(report.KernelVersion), commit, archive, status)
	catalog, api, store := report.Checks.Catalog, report.Checks.AccountAPI, report.Checks.StoreFormat
	fmt.Fprintf(&out, "checks.catalog=%s\nchecks.accountApi=%s\nchecks.storeFormat=%s\n",
		compatFingerprintCheck(catalog.Status, catalog.Reason), compatFingerprintCheck(api.Status, api.Reason), compatFingerprintCheck(store.Status, store.Reason))
	var features []string
	for _, feature := range report.AffectedFeatures {
		if feature.Feature == FeatureModelSync || feature.Feature == FeatureAccountSwitch {
			features = append(features, feature.Feature)
		}
	}
	fmt.Fprintf(&out, "affectedFeatures=%s", strings.Join(features, ","))
	return out.String()
}

func compatFingerprintCheck(status, reason string) string {
	switch status {
	case CheckStatusPass, CheckStatusFail, CheckStatusUnavailable, CheckStatusAbsent:
	default:
		status = ""
	}
	if reason == "" {
		return status
	}
	code, details, _ := strings.Cut(reason, ":")
	switch code {
	case "missing":
		var missing []string
		for _, symbol := range strings.Split(details, ",") {
			switch symbol {
			case "getUserProfile", "getByokProfile_or_byokSources.list", "modelImportAPI":
				missing = append(missing, symbol)
			}
		}
		if len(missing) > 0 {
			code += ":" + strings.Join(missing, ",")
		}
	case "models_accepted", "models_invalid", "models_empty", "models_skipped", "model_list_mismatch",
		"unsupported_platform", "archive_missing", "archive_unreadable", "catalog_probe_failed",
		"parser_result_unrecognized", "parser_marker_missing", "parser_not_found", "table_not_found",
		"decoder_not_found", "decoder_not_callable", "bootstrap_unreadable", "bootstrap_not_found", "bootstrap_failed",
		"closure_failed", "closure_unstable", "contract_probe_timeout", "contract_probe_resource_exceeded",
		"contract_probe_cancelled", "contract_probe_failed", "contract_worker_output_invalid", "contract_budget_exceeded",
		"contract_job_unreadable", "contract_job_invalid", "contract_kind_unknown", "contract_source_empty",
		"contract_sandbox_failed", "contract_catalog_invalid", "preload_entries_missing", "preload_scripts_not_found",
		"claw_page_not_open", "work_home_unresolved", "store_not_created", "store_unsafe", "store_corrupt", "store_format_unknown":
	default:
		code = "unknown"
	}
	return status + " (" + code + ")"
}

func buildCatalogCheck(contract ContractResult) CatalogCompatCheck {
	check := CatalogCompatCheck{
		ContractState: contract.State,
		Reason:        contract.Reason,
		Parser:        contract.Parser,
		ModelCount:    contract.ModelCount,
		AcceptedCount: len(contract.Accepted),
	}
	switch contract.State {
	case StateVerified:
		check.Status = CheckStatusPass
	case StateUnavailable:
		check.Status = CheckStatusUnavailable
		if contract.Reason == "archive_unreadable" {
			check.Status = CheckStatusFail
		}
	default:
		check.Status = CheckStatusFail
	}
	return check
}

// InspectPreloadAPIs performs a strictly read-only check of the preload scripts
// packaged inside app.asar to verify that account and model bridge APIs exist.
func InspectPreloadAPIs(archive string) AccountAPICompatCheck {
	return cachedPreloadAPIs(archive)
}

// preloadModuleRecord holds one module's decoded text and decoded token stream.
type preloadModuleRecord struct {
	path   string
	text   string
	tokens []jsLexeme
}

func buildPreloadRecords(archive *asarArchive, entryPrefix string) map[string]*preloadModuleRecord {
	entries, err := archive.ListEntries("out/preload")
	if err != nil || len(entries) == 0 {
		return nil
	}
	var roots []string
	for _, entry := range entries {
		base := strings.ToLower(filepath.Base(entry))
		if strings.HasPrefix(base, entryPrefix) && isScriptEntry(base) {
			roots = append(roots, entry)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	slices.Sort(roots)
	cache := map[string]*preloadModuleRecord{}
	load := func(p string) (*preloadModuleRecord, bool) {
		if rec, ok := cache[p]; ok {
			return rec, rec != nil
		}
		raw, err := archive.readEntryLimit(p, 4<<20)
		if err != nil {
			cache[p] = nil
			return nil, false
		}
		dec, _ := moduleStringDecoder(raw)
		text := dec(raw)
		rec := &preloadModuleRecord{path: p, text: text, tokens: scanJSLexemes(text)}
		cache[p] = rec
		return rec, true
	}
	type bfsItem struct {
		mod string
		rec *preloadModuleRecord
	}
	queue := []string{}
	for _, r := range roots {
		if rec, ok := load(r); ok {
			queue = append(queue, r)
			_ = rec
		}
	}
	seen := map[string]bool{}
	for _, r := range queue {
		seen[r] = true
	}
	out := map[string]*preloadModuleRecord{}
	for len(queue) > 0 && len(out) < 64 {
		cur := queue[0]
		queue = queue[1:]
		rec, ok := load(cur)
		if !ok {
			continue
		}
		out[cur] = rec
		info := scanModuleDecls(rec.text)
		for _, spec := range info.importSpecs {
			next, ok := resolveModulePath(cur, spec, func(p string) (string, bool) {
				_, ok := load(p)
				return "", ok
			})
			if ok && !seen[next] && strings.HasPrefix(next, "out/preload/") {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return out
}

func joinPreloadRecordTexts(modules map[string]*preloadModuleRecord) string {
	keys := make([]string, 0, len(modules))
	for k := range modules {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(modules[k].text)
		b.WriteByte('\n')
	}
	return b.String()
}

func isScriptEntry(base string) bool {
	return strings.HasSuffix(base, ".mjs") || strings.HasSuffix(base, ".js") || strings.HasSuffix(base, ".cjs")
}

func inspectPreloadArchive(archive *asarArchive, rules *CompatRulesOverride) AccountAPICompatCheck {
	if archive == nil {
		return AccountAPICompatCheck{Status: CheckStatusFail, Source: "preload", Reason: "preload_entries_missing"}
	}
	entries, err := archive.ListEntries("out/preload")
	if err != nil || len(entries) == 0 {
		return AccountAPICompatCheck{Status: CheckStatusFail, Source: "preload", Reason: "preload_entries_missing"}
	}

	agentRecords := buildPreloadRecords(archive, "preload-kimi-agent.")
	clawRecords := buildPreloadRecords(archive, "preload-claw.")
	sharedRecords := map[string]*preloadModuleRecord{}
	for _, entry := range entries {
		base := strings.ToLower(filepath.Base(entry))
		if strings.HasPrefix(base, "ipc-subscribe") && isScriptEntry(base) {
			for _, rec := range clawRecords {
				if rec.path == entry {
					sharedRecords[entry] = rec
				}
			}
		}
	}
	// Also collect ipc-subscribe shared modules imported by claw (buildPreloadRecords already traverses them).

	if len(agentRecords) == 0 && len(clawRecords) == 0 {
		return AccountAPICompatCheck{Status: CheckStatusFail, Source: "preload", Reason: "preload_scripts_not_found"}
	}

	// Resolve exact objects passed to contextBridge.exposeInMainWorld("kimiAgentAPI" | "clawBridgeAPI", obj).
	agentBridgeObjs := exposedBridgeObjects(agentRecords, "preload-kimi-agent.", "kimiAgentAPI")
	clawBridgeObjs := exposedBridgeObjects(clawRecords, "preload-claw.", "clawBridgeAPI")

	hasAgentAPI := len(agentBridgeObjs) > 0
	hasClawAPI := len(clawBridgeObjs) > 0
	if !hasAgentAPI || !hasClawAPI {
		// Allow ExtraAgentAPISymbols / ExtraClawAPISymbols configured via signed compat override.
		if rules != nil {
			if !hasAgentAPI {
				for _, sym := range rules.ExtraAgentAPISymbols {
					objs := exposedBridgeObjects(agentRecords, "preload-kimi-agent.", sym)
					if len(objs) > 0 {
						agentBridgeObjs = append(agentBridgeObjs, objs...)
						hasAgentAPI = true
						break
					}
				}
			}
			if !hasClawAPI {
				for _, sym := range rules.ExtraClawAPISymbols {
					objs := exposedBridgeObjects(clawRecords, "preload-claw.", sym)
					if len(objs) > 0 {
						clawBridgeObjs = append(clawBridgeObjs, objs...)
						hasClawAPI = true
						break
					}
				}
			}
		}
	}

	// Top-level own keys of bridge objects (following top-level `...ident` object
	// spreads in assignment order, ignoring nested objects and method bodies).
	agentSummary := summarizeObjectsWithByok(agentRecords, agentBridgeObjs)
	clawSummary := summarizeObjectsWithByok(clawRecords, clawBridgeObjs)

	if len(agentBridgeObjs) == 0 {
		hasAgentAPI = false
	}

	getUserProfile := hasAgentAPI && agentSummary.keys["getUserProfile"]
	getByokProfile := hasAgentAPI && agentSummary.keys["getByokProfile"]

	agentByokSources := hasAgentAPI && agentSummary.keys["byokSources"] &&
		objectListsHaveKey(agentRecords, resolveObjectLists(agentSummary.byokLists), "list")

	clawByokSources := hasClawAPI && clawSummary.keys["byokSources"] &&
		objectListsHaveKey(clawRecords, resolveObjectLists(clawSummary.byokLists), "list")

	v3Import := false
	legacyImport := hasClawAPI && clawSummary.keys["importByokModels"]
	for _, sub := range resolveObjectLists(clawSummary.byokLists) {
		subKeys := topLevelBridgeKeys(clawRecords, sub, 0)
		if subKeys["preview"] && subKeys["save"] {
			v3Import = true
		}
	}
	byokSourcesList := agentByokSources || clawByokSources
	modelImportAPI := legacyImport || v3Import

	out := AccountAPICompatCheck{
		Status:          CheckStatusPass,
		Source:          "preload",
		GetUserProfile:  getUserProfile,
		GetByokProfile:  getByokProfile,
		ByokSourcesList: byokSourcesList,
		ModelImportAPI:  modelImportAPI,
	}
	var missing []string
	if !getUserProfile {
		missing = append(missing, "getUserProfile")
	}
	if !getByokProfile && !byokSourcesList {
		missing = append(missing, "getByokProfile_or_byokSources.list")
	}
	if !modelImportAPI {
		missing = append(missing, "modelImportAPI")
	}
	if len(missing) > 0 {
		out.Status = CheckStatusFail
		out.Reason = "missing:" + strings.Join(missing, ",")
	}
	return out
}

// tokenObjRef references a specific object literal inside a specific module's tokens.
type tokenObjRef struct {
	mod    string
	tokens []jsLexeme
	open   int // index of `{` token
	close  int // index of matching `}` token
}

func matchingDelim(tokens []jsLexeme, openIdx int) int {
	if openIdx < 0 || openIdx >= len(tokens) {
		return -1
	}
	open := tokens[openIdx].text
	close := ""
	switch open {
	case "{":
		close = "}"
	case "(":
		close = ")"
	case "[":
		close = "]"
	default:
		return -1
	}
	depth := 0
	for i := openIdx; i < len(tokens); i++ {
		if tokens[i].kind != jsTokPunct {
			continue
		}
		if tokens[i].text == open {
			depth++
		} else if tokens[i].text == close {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// exposedBridgeObjects finds `exposeInMainWorld("apiName", <value>)` calls in
// entry modules (decoded so string-table keys are visible) and resolves `<value>`
// through real ESM imports and const bindings to object literals.
func exposedBridgeObjects(modules map[string]*preloadModuleRecord, entryPrefix, apiName string) []tokenObjRef {
	if len(modules) == 0 {
		return nil
	}
	var roots []string
	for p := range modules {
		if strings.HasPrefix(strings.ToLower(path.Base(p)), entryPrefix) {
			roots = append(roots, p)
		}
	}
	slices.Sort(roots)

	var out []tokenObjRef
	seenOut := map[string]bool{}

	for _, root := range roots {
		rec := modules[root]
		tokens := rec.tokens
		for i := 0; i+2 < len(tokens); i++ {
			// Find the `(` token that opens the call argument list for exposeInMainWorld.
			if !jsTokenMatchesName(tokens[i], "exposeInMainWorld") {
				continue
			}
			var openParen int
			if i >= 1 && (tokens[i-1].text == "." || tokens[i-1].text == "?.") && tokens[i+1].text == "(" {
				openParen = i + 1
			} else if i >= 1 && tokens[i-1].text == "[" && tokens[i+1].text == "]" && i+2 < len(tokens) && tokens[i+2].text == "(" {
				openParen = i + 2
			} else if tokens[i+1].text == "(" {
				openParen = i + 1
			} else {
				continue
			}
			if openParen+2 >= len(tokens) {
				continue
			}
			if tokens[openParen+1].kind != jsTokString {
				continue
			}
			nameVal, ok := jsUnquoteToken(tokens[openParen+1].text)
			if !ok || nameVal != apiName {
				continue
			}
			commaIdx := openParen + 2
			if tokens[commaIdx].text != "," {
				continue
			}
			refs := resolveModuleExprTokens(modules, root, tokens, commaIdx+1, 0)
			for _, r := range refs {
				key := r.mod + ":" + strconv.Itoa(r.open) + ":" + strconv.Itoa(r.close)
				if !seenOut[key] {
					seenOut[key] = true
					out = append(out, r)
				}
			}
		}
	}
	return out
}

func skipExprToComma(tokens []jsLexeme, from, endLimit int) int {
	depth := 0
	for i := from; i < endLimit; i++ {
		t := tokens[i]
		if t.kind != jsTokPunct {
			continue
		}
		switch t.text {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			if depth == 0 {
				return i
			}
			depth--
		case ",":
			if depth == 0 {
				return i
			}
		}
	}
	return endLimit
}

// resolveObjectPropertyValues finds `name: <value>` at the top level of an object
// literal and resolves `<value>` to concrete object literal(s).
// resolveObjectPropertyValues finds `name: <value>` at the top level of an object
// literal (and shorthand `{ name }`) and resolves `<value>` through real ESM
// imports and local bindings to concrete object literals within `modules`.
func resolveModuleExprTokens(modules map[string]*preloadModuleRecord, modPath string, tokens []jsLexeme, idx, depth int) []tokenObjRef {
	if depth > 12 || idx < 0 || idx >= len(tokens) {
		return nil
	}
	t := tokens[idx]
	if t.text == "{" {
		closeIdx := matchingDelim(tokens, idx)
		if closeIdx > idx {
			return []tokenObjRef{{mod: modPath, tokens: tokens, open: idx, close: closeIdx}}
		}
	}
	if t.text == "(" {
		return resolveModuleExprTokens(modules, modPath, tokens, idx+1, depth+1)
	}
	if t.kind == jsTokIdent {
		return resolveModuleObjectBinding(modules, modPath, t.text, depth+1)
	}
	return nil
}

func resolveModuleObjectBinding(modules map[string]*preloadModuleRecord, modPath, local string, depth int) []tokenObjRef {
	if depth > 14 || !isJSIdentifier(local) {
		return nil
	}
	rec, ok := modules[modPath]
	if !ok {
		return nil
	}
	info := scanModuleDecls(rec.text)
	if imp, isImport := info.imports[local]; isImport {
		targetPath, ok := resolveModulePath(modPath, imp.specifier, func(p string) (string, bool) {
			_, ok := modules[p]
			return "", ok
		})
		if !ok {
			return nil
		}
		tRec, ok := modules[targetPath]
		if !ok {
			return nil
		}
		tInfo := scanModuleDecls(tRec.text)
		if exp, exists := tInfo.exports[imp.exported]; exists {
			if exp.specifier != "" {
				nextPath, ok := resolveModulePath(targetPath, exp.specifier, func(p string) (string, bool) {
					_, ok := modules[p]
					return "", ok
				})
				if ok {
					return resolveModuleObjectBinding(modules, nextPath, exp.local, depth+1)
				}
				return nil
			}
			return resolveModuleObjectBinding(modules, targetPath, exp.local, depth+1)
		}
		return resolveModuleObjectBinding(modules, targetPath, imp.exported, depth+1)
	}
	tokens := rec.tokens
	var out []tokenObjRef
	for i := 0; i+3 < len(tokens); i++ {
		if (tokens[i].text == "const" || tokens[i].text == "let" || tokens[i].text == "var") &&
			tokens[i+1].kind == jsTokIdent && tokens[i+1].text == local && tokens[i+2].text == "=" {
			out = append(out, resolveModuleExprTokens(modules, modPath, tokens, i+3, depth+1)...)
		}
	}
	// Also direct reassignment `local = {...}`
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].kind == jsTokIdent && tokens[i].text == local && tokens[i+1].text == "=" {
			out = append(out, resolveModuleExprTokens(modules, modPath, tokens, i+2, depth+1)...)
		}
	}
	return dedupObjRefs(out)
}

func dedupObjRefs(in []tokenObjRef) []tokenObjRef {
	seen := map[string]bool{}
	var out []tokenObjRef
	for _, r := range in {
		key := r.mod + ":" + strconv.Itoa(r.open) + ":" + strconv.Itoa(r.close)
		if !seen[key] {
			seen[key] = true
			out = append(out, r)
		}
	}
	return out
}

// containsPropertyName is retained for simple structural checks (prediction preload methods).
func containsPropertyName(text, name string) bool {
	tokens := scanJSLexemes(text)
	for i, tok := range tokens {
		if !jsTokenMatchesName(tok, name) {
			continue
		}
		next := ""
		if i+1 < len(tokens) {
			next = tokens[i+1].text
		}
		prev := ""
		if i > 0 {
			prev = tokens[i-1].text
		}
		if next == ":" && (prev == "{" || prev == ",") {
			return true
		}
		if next == "(" && (prev == "{" || prev == "," || prev == "async") {
			return true
		}
	}
	return false
}

type bridgeObjSummary struct {
	keys      map[string]bool
	byokLists []objectValueRef // last bound `byokSources` value(s) on this object
}

type objectValueRef struct {
	mod    string
	isObj  bool
	tokens []jsLexeme
	open   int
	close  int
	ident  string // unresolved identifier if not directly an object literal
}

func summarizeObjectsWithByok(modules map[string]*preloadModuleRecord, objs []tokenObjRef) bridgeObjSummary {
	out := bridgeObjSummary{keys: map[string]bool{}}
	for _, obj := range objs {
		ks, byok := mergeTopLevelBridgeObject(modules, obj, 0)
		for k := range ks {
			out.keys[k] = true
		}
		if byok != nil {
			out.byokLists = byok
		}
	}
	return out
}

func mergeTopLevelBridgeObject(modules map[string]*preloadModuleRecord, obj tokenObjRef, depth int) (map[string]bool, []objectValueRef) {
	keys := map[string]bool{}
	var byokVal []objectValueRef
	if depth > 8 || obj.open < 0 || obj.close <= obj.open || obj.close >= len(obj.tokens) {
		return keys, nil
	}
	tokens := obj.tokens
	i := obj.open + 1
	for i < obj.close {
		if tokens[i].text == "," || tokens[i].text == ";" {
			i++
			continue
		}
		if tokens[i].text == "..." {
			// Follow top-level `...<ident>` spread (pure identifier only; skip function calls/expressions).
			if i+1 < obj.close && tokens[i+1].kind == jsTokIdent {
				afterSpread := i + 2
				if afterSpread >= obj.close || tokens[afterSpread].text == "," {
					spreads := resolveObjectValueRefs(modules, obj.mod, tokens[i+1].text, depth+1)
					for _, sp := range spreads {
						if sp.isObj {
							subKeys, subByok := mergeTopLevelBridgeObject(modules, tokenObjRef{mod: sp.mod, tokens: sp.tokens, open: sp.open, close: sp.close}, depth+1)
							for k := range subKeys {
								keys[k] = true
							}
							if subByok != nil {
								byokVal = subByok
							}
						}
					}
					if len(spreads) == 0 {
						// Unknown spread binding: do not invent keys.
					}
				}
			}
			i = skipExprToComma(tokens, i+1, obj.close)
			continue
		}
		// Determine key name
		ktIdx := i
		for {
			txt := tokens[ktIdx].text
			if (txt == "async" || txt == "get" || txt == "set" || txt == "static" || txt == "*") && ktIdx+1 < obj.close {
				nt := tokens[ktIdx+1]
				if nt.text != "(" && nt.text != ":" && nt.text != "," {
					ktIdx++
					continue
				}
			}
			break
		}
		kt := tokens[ktIdx]
		name := ""
		if kt.kind == jsTokIdent || kt.kind == jsTokKeyword {
			name = kt.text
		} else if kt.kind == jsTokString {
			if v, ok := jsUnquoteToken(kt.text); ok {
				name = v
			}
		}
		if name != "" {
			keys[name] = true
			if name == "byokSources" {
				vals := []objectValueRef(nil)
				if ktIdx+1 < obj.close && tokens[ktIdx+1].text == ":" {
					vIdx := ktIdx + 2
					if vIdx < obj.close && tokens[vIdx].text == "{" {
						cIdx := matchingDelim(tokens, vIdx)
						if cIdx > vIdx {
							vals = append(vals, objectValueRef{mod: obj.mod, isObj: true, tokens: tokens, open: vIdx, close: cIdx})
						}
					} else if vIdx < obj.close && tokens[vIdx].kind == jsTokIdent {
						vals = resolveObjectValueRefs(modules, obj.mod, tokens[vIdx].text, depth+1)
					}
				} else if kt.kind == jsTokIdent {
					// Shorthand `{ byokSources }`
					vals = resolveObjectValueRefs(modules, obj.mod, name, depth+1)
				}
				// Only override byokVal when this property explicitly assigns byokSources (not spread).
				byokVal = vals
			}
		}
		i = skipExprToComma(tokens, ktIdx+1, obj.close)
	}
	return keys, byokVal
}

func resolveObjectValueRefs(modules map[string]*preloadModuleRecord, modPath, local string, depth int) []objectValueRef {
	if depth > 12 || !isJSIdentifier(local) {
		return nil
	}
	objs := resolveModuleObjectBinding(modules, modPath, local, depth+1)
	// Also distinguish non-object assignments so a later `getUserProfile: null` cannot be shadowed by an older object.
	var out []objectValueRef
	for _, o := range objs {
		out = append(out, objectValueRef{mod: o.mod, isObj: true, tokens: o.tokens, open: o.open, close: o.close})
	}
	return out
}

func resolveObjectLists(refs []objectValueRef) []tokenObjRef {
	var out []tokenObjRef
	for _, r := range refs {
		if r.isObj {
			out = append(out, tokenObjRef{mod: r.mod, tokens: r.tokens, open: r.open, close: r.close})
		}
	}
	return out
}

func objectListsHaveKey(modules map[string]*preloadModuleRecord, objs []tokenObjRef, key string) bool {
	for _, obj := range objs {
		if topLevelBridgeKeys(modules, obj, 0)[key] {
			return true
		}
	}
	return false
}

func topLevelBridgeKeys(modules map[string]*preloadModuleRecord, obj tokenObjRef, depth int) map[string]bool {
	keys, _ := mergeTopLevelBridgeObject(modules, obj, depth)
	return keys
}

func hasPreloadAPIAlias(source string, aliases []string) bool {
	identifier := func(r rune) bool {
		return r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
	}
	if len(aliases) == 0 {
		return false
	}
	for token := range strings.FieldsFuncSeq(source, func(r rune) bool { return !identifier(r) }) {
		if slices.Contains(aliases, token) {
			return true
		}
	}
	return false
}

func mergeLiveAPICheck(staticCheck, liveCheck AccountAPICompatCheck) AccountAPICompatCheck {
	// A live probe that could not reach a mounted page is not evidence of
	// anything. Keeping the static inspection instead of overwriting it with
	// zeros is what stops a slow start from blocking model sync.
	if liveCheck.Status == CheckStatusUnavailable {
		return staticCheck
	}
	out := staticCheck
	out.Source = "live"
	out.GetUserProfile = liveCheck.GetUserProfile
	out.GetByokProfile = liveCheck.GetByokProfile
	out.ByokSourcesList = liveCheck.ByokSourcesList
	if liveCheck.ModelImportAPI {
		out.ModelImportAPI = true
	} else if liveCheck.Reason != "claw_page_not_open" {
		out.ModelImportAPI = false
	}
	var missing []string
	if !out.GetUserProfile {
		missing = append(missing, "getUserProfile")
	}
	if !out.GetByokProfile && !out.ByokSourcesList {
		missing = append(missing, "getByokProfile_or_byokSources.list")
	}
	if !out.ModelImportAPI {
		missing = append(missing, "modelImportAPI")
	}
	if len(missing) > 0 {
		out.Status = CheckStatusFail
		out.Reason = "missing:" + strings.Join(missing, ",")
	} else {
		out.Status = CheckStatusPass
		out.Reason = ""
	}
	return out
}

// InspectStoreFormat inspects `<workHome>/byok-providers.json` in read-only mode
// to identify whether the official store uses `profiles` (3.2.27) or `accounts`
// (3.2.28+), or an unrecognised future layout.
func InspectStoreFormat(workHome string) StoreFormatCompatCheck {
	if workHome == "" {
		return StoreFormatCompatCheck{Status: CheckStatusAbsent, Format: StoreFormatAbsent, Reason: "work_home_unresolved"}
	}
	store, errCode := readJSONSnapshot(filepath.Join(workHome, NativeWorkStore), maxStoreBytes)
	if errCode == "absent" {
		return StoreFormatCompatCheck{Status: CheckStatusAbsent, Format: StoreFormatAbsent, Reason: "store_not_created"}
	}
	if errCode != "" {
		return StoreFormatCompatCheck{Status: CheckStatusFail, Format: StoreFormatInvalid, Reason: "store_" + errCode}
	}
	if _, ok := store["accounts"].(map[string]any); ok {
		return StoreFormatCompatCheck{Status: CheckStatusPass, Format: StoreFormatAccounts}
	}
	if _, ok := store["profiles"].(map[string]any); ok {
		return StoreFormatCompatCheck{Status: CheckStatusPass, Format: StoreFormatProfiles}
	}
	return StoreFormatCompatCheck{Status: CheckStatusFail, Format: StoreFormatUnknown, Reason: "store_format_unknown"}
}

// LoadOfficialObservation reads the persisted last-seen official Kimi
// fingerprint from stateDir. Missing or invalid files return nil without error.
func LoadOfficialObservation(stateDir string) *OfficialObservation {
	if stateDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "official-compat.json"))
	if err != nil || len(data) == 0 || len(data) > 64<<10 {
		return nil
	}
	var obs OfficialObservation
	if json.Unmarshal(data, &obs) != nil {
		return nil
	}
	obs.stateDir = stateDir
	return &obs
}

// SaveOfficialObservation atomically writes the latest official Kimi
// fingerprint to stateDir/official-compat.json (no credentials or secrets).
func SaveOfficialObservation(stateDir string, report CompatibilityReport) error {
	if stateDir == "" || report.Status == CompatStatusUnavailable || report.Status == CompatStatusChecking {
		return nil
	}
	obs := OfficialObservation{
		OfficialVersion: report.OfficialVersion,
		KernelVersion:   report.KernelVersion,
		KernelCommit:    report.KernelCommit,
		ArchiveSHA256:   report.ArchiveSHA256,
		StoreFormat:     report.Checks.StoreFormat.Format,
		Status:          report.Status,
		CheckedAt:       report.CheckedAt,
	}
	encoded, err := json.MarshalIndent(obs, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(stateDir, "official-compat.json")
	return writePrivateFile(target, append(encoded, '\n'), 0o600)
}

// ProbeAccountAPIsLive runs a strictly read-only check against the managed
// Work shell page (and claw page if open) to confirm the runtime page APIs.
//
// It answers ok=false when the probe could not see a mounted preload at all: a
// page that is still starting answers with no API objects, and that is a pending
// observation, not evidence that the build lacks them. Reporting it as evidence
// would block model sync for the lifetime of that process.
func (c *Controller) ProbeAccountAPIsLive(ctx context.Context) (*AccountAPICompatCheck, bool) {
	if !c.accountSessionMu.TryLock() {
		return nil, false
	}
	defer c.accountSessionMu.Unlock()
	surface, err := c.accountSurface()
	if err != nil {
		return nil, false
	}
	actions, ok := surface.(*cdpActions)
	if !ok {
		return nil, false
	}
	pages, err := actions.accountPages(ctx)
	if err != nil {
		return nil, false
	}
	var shell accountPage
	for _, page := range pages {
		if !page.credentials && page.sessionID != "" {
			shell = page
			break
		}
	}
	if shell.sessionID == "" {
		return nil, false
	}
	shellTarget := actionTarget{targetID: shell.targetID, sessionID: shell.sessionID}
	value, err := actions.evaluateTarget(ctx, &shellTarget, liveAccountAPIProbeExpression)
	if err != nil {
		return nil, false
	}
	raw, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	if raw["mounted"] != true {
		// The shell page exists but its preload has not mounted yet.
		return nil, false
	}
	check := &AccountAPICompatCheck{
		Status:          CheckStatusPass,
		Source:          "live",
		GetUserProfile:  raw["getUserProfile"] == true,
		GetByokProfile:  raw["getByokProfile"] == true,
		ByokSourcesList: raw["byokSourcesList"] == true,
		ModelImportAPI:  raw["modelImportApi"] == true,
		Reason:          "claw_page_not_open",
	}
	if targets, err := actions.targets(ctx); err == nil {
		if claw, found := findPath(targets, "/desktopclaw.html"); found && claw.sessionID != "" {
			if cv, err := actions.evaluateTarget(ctx, &claw, liveClawAPIProbeExpression); err == nil {
				if cm, isMap := cv.(map[string]any); isMap && cm["mounted"] == true {
					// Only a page whose preload answered may clear the marker: a
					// claw page that is still loading has no API yet, and that is
					// not the same fact as a build without one.
					check.Reason = ""
					if cm["byokSourcesList"] == true {
						check.ByokSourcesList = true
					}
					check.ModelImportAPI = cm["modelImportApi"] == true
				}
			}
		}
	}
	return check, true
}

const (
	liveAccountAPIProbeExpression = `(function(){
const api = globalThis.kimiAgentAPI;
const claw = globalThis.clawBridgeAPI;` + jsClawModelImportCheck + `
const sources = api?.byokSources ?? claw?.byokSources;
return {
  mounted: Boolean(api),
  getUserProfile: typeof api?.getUserProfile === "function",
  getByokProfile: typeof api?.getByokProfile === "function",
  byokSourcesList: typeof sources?.list === "function",
  modelImportApi: canImportModels(claw)
};
})()`

	liveClawAPIProbeExpression = `(function(){
const api = globalThis.clawBridgeAPI;` + jsClawModelImportCheck + `
const sources = api?.byokSources;
return {
  mounted: Boolean(api),
  byokSourcesList: typeof sources?.list === "function",
  modelImportApi: canImportModels(api)
};
})()`
)
