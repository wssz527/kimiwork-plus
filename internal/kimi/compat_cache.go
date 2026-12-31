package kimi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

const (
	compatCacheSchema = 1
	compatCacheLimit  = 256 << 10
	compatCacheName   = "compat-probe-cache.v1.json"
)

type compatProbeKey struct {
	Archive     string
	Revision    fileStamp
	RulesEpoch  uint64
	RulesDigest string
	Models      string
	Sample      bool
}

type staticCompatibility struct {
	Key      compatProbeKey
	SHA256   string
	Contract ContractResult
	Launch   LaunchResult
	Preload  AccountAPICompatCheck
}

type compatMemoryKey struct {
	probe    compatProbeKey
	stateDir string
}

var compatProbes struct {
	sync.RWMutex
	entries map[compatMemoryKey]staticCompatibility
}

func inspectStatic(ctx context.Context, options ProbeOptions, wantContract, wantLaunch bool) staticCompatibility {
	archive := options.Archive
	if archive == "" {
		archive = firstExisting(ArchiveCandidates(options.platform(), options.env()))
	}
	models := options.Models
	base := ContractResult{Archive: archive, Scope: "configured-models"}
	if models == nil {
		models = SampleModels()
		base.Scope = "sample-models"
	}
	validated, modelsErr := ValidateModels(models)
	base.ModelCount = len(validated)
	invalidModels := ""
	if modelsErr != nil {
		invalidModels = "models_invalid"
	} else if len(validated) == 0 {
		invalidModels = "models_empty"
	}
	if invalidModels != "" {
		base = withState(base, StateUnverified, invalidModels)
	}
	result := staticCompatibility{Contract: base, Launch: unavailableLaunch(), Preload: missingPreload()}
	if archive == "" {
		if invalidModels == "" {
			result.Contract = withState(base, StateUnavailable, "unsupported_platform")
		}
		return result
	}
	info, err := os.Stat(archive)
	if err != nil {
		if invalidModels == "" {
			result.Contract = withState(base, StateUnavailable, "archive_missing")
		}
		return result
	}
	rules := currentCompatRules()
	key := compatProbeKey{Archive: filepath.Clean(archive), Revision: stampOf(info), RulesEpoch: rules.epoch,
		RulesDigest: rules.digest, Sample: options.Models == nil}
	catalog, err := json.Marshal(Catalog(validated))
	if err != nil {
		return staticCompatibility{Contract: withState(base, StateUnverified, "models_invalid"),
			Launch: unavailableLaunch(), Preload: cachedPreloadAPIs(archive)}
	}
	key.Models = sha256Hex(string(catalog))
	stateDir := options.StateDir
	if !filepath.IsAbs(stateDir) {
		stateDir = ""
	}
	memoryKey := compatMemoryKey{probe: key, stateDir: stateDir}
	useCache := ctx.Err() == nil && options.Executor == (ExecutorConfig{}) && !options.SkipProcess && invalidModels == ""
	var cached staticCompatibility
	if useCache {
		compatProbes.RLock()
		cached = compatProbes.entries[memoryKey]
		compatProbes.RUnlock()
		if cached.Key != key && stateDir != "" {
			cached = readCompatCache(stateDir, key)
			if cached.Key == key {
				rememberCompatProbe(memoryKey, cached)
			}
		}
		if cached.Key == key && (!wantContract || cached.Contract.State != "") && (!wantLaunch || cached.Launch.State != "") {
			if currentCompatRules() == rules {
				return cloneCompatibility(cached, archive)
			}
			cached.Preload = cachedPreloadAPIs(archive)
			return cloneCompatibility(cached, archive)
		}
	}

	opened, err := openAsar(archive)
	if err != nil {
		if invalidModels == "" {
			result.Contract = withState(base, StateUnavailable, "archive_unreadable")
		}
		result.Preload = inspectPreloadArchive(nil, rules.rules)
		return result
	}
	defer opened.file.Close()
	if openedInfo, err := opened.file.Stat(); err != nil || !sameSnapshot(info, openedInfo) {
		result.Contract = withState(base, StateUnavailable, "archive_unreadable")
		return result
	}
	result.Key = key
	result.Preload = inspectPreloadArchive(opened, rules.rules)
	if cached.Key == key {
		result.SHA256, result.Contract, result.Launch = cached.SHA256, cached.Contract, cached.Launch
	}
	if result.SHA256 == "" && invalidModels == "" {
		result.SHA256, _ = hashReader(io.NewSectionReader(opened.file, 0, opened.size))
	}
	if wantContract && result.Contract.State == "" {
		base.Version = archiveVersion(archive, opened)
		base.SHA256 = result.SHA256
	}
	needContract := wantContract && result.Contract.State == "" && invalidModels == ""
	needLaunch := wantLaunch && (result.Launch.State == "" || result.Launch == unavailableLaunch())
	if needContract || needLaunch {
		entryPath := entryArchivePath(opened)
		text, err := opened.readEntryLimit(entryPath, maxWorkerInput)
		if err != nil {
			if needContract {
				result.Contract = withState(base, StateUnavailable, "archive_unreadable")
			}
		} else {
			if needContract {
				markers := RuntimeContracts(text)
				if entryPath != EntryPath && !markers["catalog_parser"] {
					if fallback, ferr := opened.readEntryLimit(EntryPath, maxWorkerInput); ferr == nil {
						fmarkers := RuntimeContracts(fallback)
						if fmarkers["catalog_parser"] || fmarkers["skippedModels"] {
							entryPath, text = EntryPath, fallback
						}
					}
				}
				base.Contracts = RuntimeContracts(text)
				result.run(ctx, options, entryPath, text, readReachableModules(opened, entryPath), catalog, base, validated, needContract, needLaunch)
			} else {
				result.run(ctx, options, entryPath, text, nil, catalog, base, validated, needContract, needLaunch)
			}
		}
	}
	after, err := os.Stat(archive)
	if err != nil || !sameSnapshot(info, after) {
		return staticCompatibility{Contract: withState(base, StateUnavailable, "archive_unreadable"),
			Launch: unavailableLaunch(), Preload: missingPreload()}
	}
	rememberPreload(key, info, result.Preload)
	if useCache && ctx.Err() == nil && currentCompatRules() == rules && result.SHA256 != "" {
		entry := result
		if !cacheableContract(entry.Contract) {
			entry.Contract = ContractResult{}
		}
		if entry.Launch == unavailableLaunch() || entry.Launch.Reason == "bundle_override_probe_failed" {
			entry.Launch = LaunchResult{}
		}
		if entry.Contract.State != "" || entry.Launch.State != "" {
			rememberCompatProbe(memoryKey, entry)
			if stateDir != "" && entry.Contract.State != "" && entry.Launch.State != "" {
				writeCompatCache(stateDir, entry)
			}
		}
		return cloneCompatibility(result, archive)
	}
	return result
}

func entryArchivePath(a *asarArchive) string {
	if data, err := a.readEntryLimit("package.json", 64<<10); err == nil {
		var pkg struct {
			Main string `json:"main"`
		}
		if json.Unmarshal([]byte(data), &pkg) == nil {
			mainPath := path.Clean(strings.TrimPrefix(strings.TrimSpace(pkg.Main), "./"))
			if mainPath != "." && mainPath != "" && !strings.HasPrefix(mainPath, "..") &&
				(strings.HasSuffix(mainPath, ".js") || strings.HasSuffix(mainPath, ".mjs") || strings.HasSuffix(mainPath, ".cjs")) {
				if a.find(mainPath) != nil {
					return mainPath
				}
			}
		}
	}
	return EntryPath
}

func readReachableModules(a *asarArchive, entryPath string) map[string]string {
	paths := reachableModulePaths(entryPath, func(p string) (string, bool) {
		text, err := a.readEntryLimit(p, maxSingleModuleBytes)
		return text, err == nil
	})
	if len(paths) == 0 {
		return nil
	}
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		if text, err := a.readEntryLimit(p, maxSingleModuleBytes); err == nil {
			out[p] = text
		}
	}
	return out
}

func (s *staticCompatibility) run(ctx context.Context, opts ProbeOptions, entryPath, source string, modules map[string]string, catalog json.RawMessage,
	base ContractResult, models []Model, contract, launch bool) {
	kind := "launch"
	if contract && launch {
		kind = "combined"
	} else if contract {
		kind = "contract"
	}
	out, err := executeJob(ctx, Job{Kind: kind, Source: source, Modules: modules, EntryPath: entryPath, Catalog: catalog}, opts)
	contractOutcome, launchOutcome := &out, &out
	if kind == "combined" {
		contractOutcome, launchOutcome = out.Contract, out.Launch
	}
	if contract {
		switch {
		case err != nil:
			s.Contract = withState(base, StateUnverified, reasonForExecution(err))
		case contractOutcome == nil:
			s.Contract = withState(base, StateUnverified, "contract_worker_output_invalid")
		case contractOutcome.Error != "":
			base.Parser = stringField(contractOutcome.Result, "parser")
			s.Contract = withState(base, StateUnverified, contractOutcome.Error)
		default:
			s.Contract = verdict(base, contractOutcome.Result, models)
		}
	}
	if launch {
		s.Launch = LaunchResult{State: StateUnverified, Reason: "bundle_override_probe_failed"}
		if err == nil && launchOutcome != nil && launchOutcome.Error == "" {
			s.Launch = LaunchResult{State: stringField(launchOutcome.Result, "state"), Reason: stringField(launchOutcome.Result, "reason")}
		}
	}
}

func cacheableContract(result ContractResult) bool {
	switch result.State {
	case StateVerified, StateIncompatible:
		return true
	}
	switch result.Reason {
	case "table_not_found", "decoder_not_found", "parser_not_found", "parser_marker_missing", "model_list_mismatch":
		return true
	}
	return false
}

func rememberCompatProbe(key compatMemoryKey, result staticCompatibility) {
	compatProbes.Lock()
	defer compatProbes.Unlock()
	if compatProbes.entries == nil {
		compatProbes.entries = make(map[compatMemoryKey]staticCompatibility)
	}
	if len(compatProbes.entries) >= 32 {
		for candidate := range compatProbes.entries {
			delete(compatProbes.entries, candidate)
			break
		}
	}
	if prior, ok := compatProbes.entries[key]; ok {
		if result.Contract.State == "" {
			result.Contract = prior.Contract
		}
		if result.Launch.State == "" {
			result.Launch = prior.Launch
		}
	}
	compatProbes.entries[key] = result
}

func cloneCompatibility(result staticCompatibility, archive string) staticCompatibility {
	c := &result.Contract
	if c.State != "" {
		c.Archive = archive
	}
	c.Contracts = maps.Clone(c.Contracts)
	c.Families = maps.Clone(c.Families)
	c.Accepted = slices.Clone(c.Accepted)
	c.Skipped = slices.Clone(c.Skipped)
	c.Pending = slices.Clone(c.Pending)
	return result
}

func unavailableLaunch() LaunchResult {
	return LaunchResult{State: StateUnavailable, Reason: "bundle_override_archive_unavailable"}
}

func missingPreload() AccountAPICompatCheck {
	return AccountAPICompatCheck{Status: CheckStatusUnavailable, Source: "none", Reason: "archive_missing"}
}

type diskCompatCache struct {
	Schema int
	Digest string
	Result json.RawMessage
}

func readCompatCache(dir string, key compatProbeKey) staticCompatibility {
	path := filepath.Join(dir, compatCacheName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > compatCacheLimit {
		return staticCompatibility{}
	}
	file, err := os.Open(path)
	if err != nil {
		return staticCompatibility{}
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !os.SameFile(info, current) {
		return staticCompatibility{}
	}
	data, err := io.ReadAll(io.LimitReader(file, compatCacheLimit+1))
	var disk diskCompatCache
	var result staticCompatibility
	if err != nil || len(data) > compatCacheLimit || json.Unmarshal(data, &disk) != nil || disk.Schema != compatCacheSchema ||
		sha256Hex(string(disk.Result)) != disk.Digest || json.Unmarshal(disk.Result, &result) != nil || result.Key != key ||
		result.Preload.Status == "" || result.Launch.State == "" || !cacheableContract(result.Contract) || result.Contract.SHA256 != result.SHA256 {
		return staticCompatibility{}
	}
	if digest, err := hex.DecodeString(result.SHA256); err != nil || len(digest) != sha256.Size {
		return staticCompatibility{}
	}
	return result
}

func writeCompatCache(dir string, result staticCompatibility) {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return
	}
	raw, err := json.Marshal(result)
	if err != nil || len(raw) > compatCacheLimit {
		return
	}
	data, err := json.Marshal(diskCompatCache{Schema: compatCacheSchema, Digest: sha256Hex(string(raw)), Result: raw})
	if err == nil && len(data) <= compatCacheLimit {
		_ = writePrivateFile(filepath.Join(dir, compatCacheName), data, 0o600)
	}
}

type cachedPreload struct {
	epoch  uint64
	result AccountAPICompatCheck
}

var preloadCache fileCache[cachedPreload]

func rememberPreload(key compatProbeKey, info os.FileInfo, result AccountAPICompatCheck) {
	preloadCache.put(key.Archive, info, cachedPreload{key.RulesEpoch, result})
}

func cachedPreloadAPIs(archive string) AccountAPICompatCheck {
	info, err := os.Stat(archive)
	if err != nil {
		return missingPreload()
	}
	rules := currentCompatRules()
	path := filepath.Clean(archive)
	if cached, ok := preloadCache.get(path, info); ok && cached.epoch == rules.epoch {
		return cached.result
	}
	opened, err := openAsar(archive)
	if err != nil {
		return inspectPreloadArchive(nil, rules.rules)
	}
	defer opened.file.Close()
	result := inspectPreloadArchive(opened, rules.rules)
	if after, err := os.Stat(archive); err == nil && sameSnapshot(info, after) {
		rememberPreload(compatProbeKey{Archive: path, RulesEpoch: rules.epoch}, info, result)
	}
	return result
}

var installedVersionCache fileCache[string]

func cachedInstalledVersion(archive string) string {
	info, err := os.Stat(archive)
	return installedVersionWithInfo(archive, info, err)
}

func installedVersionWithInfo(archive string, info os.FileInfo, err error) string {
	if err != nil {
		return archiveVersion(archive, nil)
	}
	if version, ok := installedVersionCache.get(archive, info); ok {
		return version
	}
	opened, err := openAsar(archive)
	if err != nil {
		return archiveVersion(archive, nil)
	}
	defer opened.file.Close()
	version := archivePackageVersion(opened)
	if version == "" {
		return archiveVersion(archive, nil)
	}
	if after, err := os.Stat(archive); err == nil && sameSnapshot(info, after) {
		installedVersionCache.put(archive, info, version)
	}
	return version
}

type kernelMetadata struct{ version, commit string }

var kernelMetadataCache fileCache[kernelMetadata]

func cachedKernelMetadata(path string) (string, string) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", ""
	}
	if cached, ok := kernelMetadataCache.get(path, info); ok {
		return cached.version, cached.commit
	}
	version, commit := loadKernelMetadata(path)
	if after, err := os.Lstat(path); err == nil && sameSnapshot(info, after) {
		kernelMetadataCache.put(path, info, kernelMetadata{version, commit})
	}
	return version, commit
}
