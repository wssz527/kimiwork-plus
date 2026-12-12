package bridge

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/ledger"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

const (
	workUsageSource       = "kimi_work_session"
	workUsageCursorSchema = 1
	workUsageCursorFile   = "work-wire-cursor.json"
	workUsageMaxLineBytes = 16 * 1024
	workUsageMaxFiles     = 2000
	workUsageMaxDepth     = 5
	workUsageDedupWindow  = int64(15000)
	workUsageRetentionMS  = int64(90) * 86400 * 1000
)

var (
	wireUUIDAliasPattern  = regexp.MustCompile(`^byok-[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}/(.+)$`)
	wireIdentifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+-]{0,127}$`)
)

type workWireCursorState struct {
	SchemaVersion   int                         `json:"schemaVersion"`
	ClearedBeforeMS int64                       `json:"clearedBeforeMs,omitempty"`
	Files           map[string]workWireFileMark `json:"files"`
}

type workWireFileMark struct {
	Size      int64 `json:"size"`
	ModTimeNS int64 `json:"modTimeNs"`
	Offset    int64 `json:"offset"`
}

type wireUsageEvent struct {
	Type       string `json:"type"`
	AgentID    string `json:"agentId"`
	Model      string `json:"model"`
	UsageScope string `json:"usageScope"`
	Time       int64  `json:"time"`
	Usage      *struct {
		InputOther         *int64 `json:"inputOther"`
		Output             *int64 `json:"output"`
		InputCacheRead     *int64 `json:"inputCacheRead"`
		InputCacheCreation *int64 `json:"inputCacheCreation"`
	} `json:"usage"`
}

type workUsageCollector struct {
	mu              sync.Mutex
	stateDir        string
	kimiHome        string
	cursorPath      string
	ledger          *ledger.Ledger
	store           *core.Store
	budget          *budgetGate
	now             func() int64
	maxFiles        int
	snapshotGateway func(*ledger.Ledger) []gatewayDedupRecord
	cursor          workWireCursorState
	loaded          bool
	dirCache        map[string]wireDirectory
	active          map[string]struct{}
	rootInfo        os.FileInfo
	lastCold        int64
	pendingFlush    bool
	lastFlush       int64
	dedup           *gatewayDedupIndex
	dedupStamp      ledgerVersion
	dedupCount      int
	dedupFile       os.FileInfo
}

func newWorkUsageCollector(stateDir, kimiHome string, usage *ledger.Ledger, store *core.Store, budget *budgetGate) *workUsageCollector {
	return &workUsageCollector{
		stateDir:   stateDir,
		kimiHome:   kimiHome,
		cursorPath: filepath.Join(stateDir, "usage", workUsageCursorFile),
		ledger:     usage,
		store:      store,
		budget:     budget,
		now:        func() int64 { return time.Now().UnixMilli() },
		cursor:     workWireCursorState{SchemaVersion: workUsageCursorSchema, Files: map[string]workWireFileMark{}},
	}
}

func (c *workUsageCollector) SetHome(kimiHome string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.kimiHome != kimiHome {
		c.kimiHome = kimiHome
		c.dirCache, c.active, c.rootInfo = nil, nil, nil
		c.lastCold = 0
	}
	c.mu.Unlock()
}

func (c *workUsageCollector) Clear(before any, timeZone string) ledger.ClearResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	cutoff := c.now()
	result := c.ledger.Clear(before, timeZone)
	if !result.OK {
		return result
	}
	if before != nil {
		zone, _ := ledger.ResolveTimeZone(timeZone)
		cutoff, _ = ledger.BoundaryMillis(before, zone, "start")
	}
	c.loadCursorLocked()
	if cutoff > c.cursor.ClearedBeforeMS {
		c.cursor.ClearedBeforeMS = cutoff
		c.pendingFlush = true
	}
	if c.pendingFlush {
		c.saveCursorLocked()
		if c.pendingFlush {
			result.OK, result.Reason = false, "usage_cursor_write_failed"
		}
	}
	return result
}

func (c *workUsageCollector) loadCursorLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	if c.cursor.Files == nil {
		c.cursor.Files = map[string]workWireFileMark{}
	}
	raw, err := core.ReadPrivateFile(c.cursorPath, 2<<20)
	if err != nil {
		return
	}
	var parsed workWireCursorState
	if json.Unmarshal(raw, &parsed) != nil || parsed.SchemaVersion != workUsageCursorSchema {
		return
	}
	if parsed.Files == nil {
		parsed.Files = map[string]workWireFileMark{}
	}
	c.cursor = parsed
}

func (c *workUsageCollector) saveCursorLocked() {
	if c.cursorPath == "" {
		return
	}
	c.cursor.SchemaVersion = workUsageCursorSchema
	if c.cursor.Files == nil {
		c.cursor.Files = map[string]workWireFileMark{}
	}
	c.lastFlush = c.now()
	if core.PrivateDirectory(filepath.Dir(c.cursorPath)) == nil && core.AtomicJSON(c.cursorPath, c.cursor) == nil {
		c.pendingFlush = false
	}
}

func (c *workUsageCollector) Flush() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pendingFlush {
		c.saveCursorLocked()
	}
}

type workModelMeta struct {
	ModelID          string
	UpstreamModelID  string
	ConnectionID     string
	ProviderID       string
	Protocol         string
	UpstreamProtocol string
}

type workModelResolver struct {
	byAlias    map[string]workModelMeta
	byID       map[string]workModelMeta
	byUpstream map[string]workModelMeta
	ambiguous  map[string]bool
}

func buildWorkModelResolver(stateDir, kimiHome string, d core.Document) workModelResolver {
	res := workModelResolver{
		byAlias:    map[string]workModelMeta{},
		byID:       map[string]workModelMeta{},
		byUpstream: map[string]workModelMeta{},
		ambiguous:  map[string]bool{},
	}
	conns := map[string]map[string]any{}
	for _, row := range core.Rows(d["connections"]) {
		conn := core.Object(row)
		if id := core.String(conn["id"]); id != "" {
			conns[id] = conn
		}
	}
	for _, row := range core.Rows(d["models"]) {
		m := core.Object(row)
		id := core.String(m["id"])
		if id == "" {
			continue
		}
		connID := core.String(m["connectionId"])
		providerID := ""
		if conn := conns[connID]; conn != nil {
			providerID = core.String(conn["providerPresetId"])
		}
		upstream := core.String(m["upstreamModelId"])
		if upstream == "" {
			upstream = core.String(m["upstreamModel"])
		}
		meta := workModelMeta{
			ModelID:          id,
			UpstreamModelID:  upstream,
			ConnectionID:     connID,
			ProviderID:       providerID,
			Protocol:         core.String(m["protocol"]),
			UpstreamProtocol: core.String(m["upstreamProtocol"]),
		}
		res.byID[id] = meta
		res.byAlias["byok-kth-kimi/"+id] = meta
		res.byAlias["byok-kth-resp/"+id] = meta
		// Every model is offered under its generated id once the compatible
		// catalog is on, whatever wire it uses upstream, so the wire log can name
		// either spelling and still be priced as the saved model.
		compatibleID := protocol.KimiCompatibleModelID(id)
		if _, exists := res.byID[compatibleID]; !exists {
			res.byID[compatibleID] = meta
		}
		res.byAlias["byok-kth-kimi/"+compatibleID] = meta
		res.byAlias["byok-kth-resp/"+compatibleID] = meta
		if upstream != "" {
			if existing, exists := res.byUpstream[upstream]; exists && existing.ModelID != id {
				res.ambiguous[upstream] = true
			} else {
				res.byUpstream[upstream] = meta
			}
		}
	}
	// Active intent aliases map logical model IDs to their live Kimi runtime aliases.
	for _, mode := range []string{core.IntegrationMode(d), ""} {
		aliases := kimi.ReadIntentAliases(stateDir, kimiHome, mode, "")
		for modelID, alias := range aliases {
			if meta, ok := res.byID[modelID]; ok && alias != "" {
				res.byAlias[alias] = meta
			}
		}
		if len(aliases) > 0 {
			break
		}
	}
	return res
}

func (r workModelResolver) resolve(raw string) (workModelMeta, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return workModelMeta{}, ""
	}
	if meta, ok := r.byAlias[trimmed]; ok {
		return meta, trimmed
	}
	for _, prefix := range []string{"byok-kth-kimi/", "byok-kth-resp/"} {
		if strings.HasPrefix(trimmed, prefix) {
			suffix := strings.TrimPrefix(trimmed, prefix)
			if meta, ok := r.byID[suffix]; ok {
				return meta, trimmed
			}
			return workModelMeta{ModelID: suffix}, trimmed
		}
	}
	if match := wireUUIDAliasPattern.FindStringSubmatch(trimmed); len(match) == 2 {
		suffix := match[1]
		if meta, ok := r.byID[suffix]; ok {
			return meta, trimmed
		}
		if meta, ok := r.byAlias["byok-kth-kimi/"+suffix]; ok {
			return meta, trimmed
		}
		if !r.ambiguous[suffix] {
			if meta, ok := r.byUpstream[suffix]; ok {
				return meta, trimmed
			}
		}
		return workModelMeta{ModelID: suffix}, trimmed
	}
	if meta, ok := r.byID[trimmed]; ok {
		return meta, trimmed
	}
	if meta, ok := r.byAlias["byok-kth-kimi/"+trimmed]; ok {
		return meta, trimmed
	}
	if !strings.HasPrefix(trimmed, "byok-") {
		return workModelMeta{ModelID: trimmed, ProviderID: "kimi-official"}, trimmed
	}
	return workModelMeta{ModelID: trimmed}, trimmed
}

type gatewayDedupRecord struct {
	atMS       int64
	latencyMS  int64
	inFlight   bool
	modelID    string
	modelAlias string
	input      *int64
	output     *int64
	total      *int64
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	copyVal := *v
	return &copyVal
}

func snapshotGatewayRecords(l *ledger.Ledger) []gatewayDedupRecord {
	if l == nil {
		return nil
	}
	var out []gatewayDedupRecord
	visitLedgerSince(l, 0, func(rec *ledger.Record) bool {
		if rec == nil || rec.Source == workUsageSource {
			return true
		}
		at := rec.AtMillis()
		if at == 0 && rec.At != "" {
			parsed, ok := parseRFC3339MillisFast(rec.At)
			if !ok {
				return true
			}
			at = parsed
		}
		var modelID, modelAlias string
		if rec.ModelID != nil {
			modelID = *rec.ModelID
		}
		if rec.ModelAlias != nil {
			modelAlias = *rec.ModelAlias
		}
		var latencyMS int64
		if rec.LatencyMS != nil && *rec.LatencyMS > 0 {
			latencyMS = *rec.LatencyMS
		}
		out = append(out, gatewayDedupRecord{
			atMS:       at,
			latencyMS:  latencyMS,
			inFlight:   rec.Status == "started",
			modelID:    modelID,
			modelAlias: modelAlias,
			input:      cloneInt64Ptr(rec.InputTokens),
			output:     cloneInt64Ptr(rec.OutputTokens),
			total:      cloneInt64Ptr(rec.TotalTokens),
		})
		return true
	})
	return out
}

func stripWireAliasPrefix(raw string) string {
	for _, prefix := range []string{"byok-kth-kimi/", "byok-kth-resp/"} {
		if strings.HasPrefix(raw, prefix) {
			return strings.TrimPrefix(raw, prefix)
		}
	}
	if match := wireUUIDAliasPattern.FindStringSubmatch(raw); len(match) == 2 {
		return match[1]
	}
	return raw
}

func wireCandidateIDs(meta workModelMeta, rawModel string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 4)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	add(meta.ModelID)
	add(meta.UpstreamModelID)
	add(rawModel)
	add(stripWireAliasPrefix(rawModel))
	return out
}

func gatewayMatchesModel(rec gatewayDedupRecord, candidates []string) bool {
	for _, cand := range candidates {
		if (rec.modelID != "" && rec.modelID == cand) || (rec.modelAlias != "" && rec.modelAlias == cand) {
			return true
		}
	}
	return false
}

type gatewayDedupIndex struct {
	outputs  map[int64]gatewayDedupBucket
	inflight []gatewayDedupRecord
}

type gatewayDedupBucket struct {
	records    []gatewayDedupRecord
	maxLatency int64
}

type gatewayDedupLookup struct {
	index *gatewayDedupIndex
	used  map[*gatewayDedupRecord]struct{}
}

func indexGatewayRecords(records []gatewayDedupRecord) *gatewayDedupIndex {
	index := &gatewayDedupIndex{outputs: make(map[int64]gatewayDedupBucket)}
	for _, record := range records {
		if record.inFlight {
			index.inflight = append(index.inflight, record)
		} else if record.output != nil {
			bucket := index.outputs[*record.output]
			bucket.records = append(bucket.records, record)
			bucket.maxLatency = max(bucket.maxLatency, record.latencyMS)
			index.outputs[*record.output] = bucket
		}
	}
	return index
}

func (c *workUsageCollector) gatewayIndex() *gatewayDedupIndex {
	if c.snapshotGateway != nil {
		return indexGatewayRecords(c.snapshotGateway(c.ledger))
	}
	stamp, info := ledgerStamp(c.ledger)
	if c.dedup == nil || !equalLedgerStamps(c.dedupStamp, stamp, c.dedupFile, info) {
		c.dedup = indexGatewayRecords(snapshotGatewayRecords(c.ledger))
		c.dedupStamp, c.dedupFile = stamp, info
		if info == nil {
			c.dedupCount = c.ledger.Status().Records
		}
	}
	return c.dedup
}

// Retain the gateway-only index when the append can be attributed entirely to
// this scan. A concurrent gateway write, retention cut or compaction forces a
// fresh index the next time a wire event needs deduplication.
func (c *workUsageCollector) advanceGatewayIndex(scan *workUsageSyncContext) {
	stamp, info := ledgerStamp(c.ledger)
	prior := c.dedupStamp
	if info == nil || c.dedupFile == nil {
		if source, ok := any(c.ledger).(interface{ Generation() uint64 }); ok && source.Generation() == prior.generation+scan.ledgerChanges {
			// With the generation-only API there is no count to prove that the
			// append retained every gateway receipt at the retention boundary.
			status := c.ledger.Status()
			if c.dedupCount+scan.ledgerAdded == status.Records && stamp.generation == prior.generation+scan.ledgerChanges {
				c.dedupStamp, c.dedupCount = stamp, status.Records
			}
		}
		return
	}
	if stamp.count == prior.count+scan.ledgerAdded && stamp.state == "ok" && os.SameFile(c.dedupFile, info) &&
		info.Size() == c.dedupFile.Size()+scan.ledgerBytes {
		c.dedupStamp, c.dedupFile = stamp, info
	}
}

func (g *gatewayDedupIndex) shouldDefer(nowMS, atMS int64, candidates []string) bool {
	if g == nil || nowMS-atMS >= 5000 || nowMS-atMS < -5000 {
		return false
	}
	for _, rec := range g.inflight {
		if nowMS-rec.atMS > 10*60*1000 || atMS < rec.atMS-5000 {
			continue
		}
		if gatewayMatchesModel(rec, candidates) {
			return true
		}
	}
	return false
}

func (g *gatewayDedupLookup) match(atMS int64, candidates []string, input, output, total *int64) bool {
	if output == nil || g == nil || g.index == nil {
		return false
	}
	bucket := g.index.outputs[*output]
	oldest := atMS - workUsageDedupWindow
	if oldest <= bucket.maxLatency {
		oldest = 0
	} else {
		oldest -= bucket.maxLatency
	}
	start := sort.Search(len(bucket.records), func(i int) bool { return bucket.records[i].atMS >= oldest })
	for i := start; i < len(bucket.records); i++ {
		rec := &bucket.records[i]
		if atMS < rec.atMS-5000 {
			break
		}
		if _, used := g.used[rec]; used {
			continue
		}
		if atMS-rec.atMS-workUsageDedupWindow > rec.latencyMS {
			continue
		}
		if !gatewayMatchesModel(*rec, candidates) {
			continue
		}
		tokenMatch := (input != nil && rec.input != nil && *input == *rec.input) ||
			(total != nil && rec.total != nil && *total == *rec.total)
		if !tokenMatch {
			continue
		}
		g.used[rec] = struct{}{}
		return true
	}
	return false
}

func shortHomeTag(kimiHome string) string {
	return shortHomeTagForOS(runtime.GOOS, kimiHome)
}

func shortHomeTagForOS(goos, kimiHome string) string {
	cleaned := filepath.Clean(kimiHome)
	if goos == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	digest := sha256.Sum256([]byte(cleaned))
	return hex.EncodeToString(digest[:6])
}

type workUsageSyncContext struct {
	c             *workUsageCollector
	loaded        bool
	resolver      workModelResolver
	prices        *protocol.PriceTable
	existingGW    *gatewayDedupLookup
	ledgerBytes   int64
	ledgerAdded   int
	ledgerChanges uint64
}

func (s *workUsageSyncContext) ensure() (workModelResolver, *protocol.PriceTable, *gatewayDedupLookup) {
	if !s.loaded {
		s.loaded = true
		var doc core.Document
		if s.c.store != nil {
			if d, _, readErr := s.c.store.Read(); readErr == nil {
				doc = d
			}
		}
		s.resolver = buildWorkModelResolver(s.c.stateDir, s.c.kimiHome, doc)
		if s.c.budget != nil {
			s.prices = s.c.budget.Prices()
		}
		s.existingGW = &gatewayDedupLookup{index: s.c.gatewayIndex(), used: make(map[*gatewayDedupRecord]struct{})}
	}
	return s.resolver, s.prices, s.existingGW
}

func (c *workUsageCollector) Sync() int { return c.sync(false) }

func (c *workUsageCollector) SyncBackground() int { return c.sync(true) }

func (c *workUsageCollector) sync(background bool) int {
	if c == nil || c.ledger == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kimiHome == "" {
		return 0
	}
	root := filepath.Join(c.kimiHome, "runtime", "kimi-code", "home", "sessions")
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		c.rootInfo = nil
		return 0
	}
	c.loadCursorLocked()
	nowMS := c.now()
	cold := !background || !sameFileVersion(c.rootInfo, info) || nowMS-c.lastCold >= 30_000
	homeTag := shortHomeTag(c.kimiHome)
	prefix := homeTag + ":"
	var files []wireFileEntry
	deleted := false
	if cold {
		c.rootInfo, c.lastCold = info, nowMS
		var complete bool
		files, complete = c.discoverWireFiles(root, info)
		c.active = make(map[string]struct{})
		present := make(map[string]bool, len(files))
		for _, f := range files {
			present[prefix+f.rel] = true
			if f.modTimeNS/1e6 >= nowMS-15*60_000 {
				c.active[f.rel] = struct{}{}
			}
		}
		if complete {
			for key := range c.cursor.Files {
				if strings.HasPrefix(key, prefix) && !present[key] {
					delete(c.cursor.Files, key)
					deleted = true
				}
			}
		}
	} else {
		for rel := range c.active {
			path := filepath.Join(root, filepath.FromSlash(rel))
			if !wireParentsAreDirectories(root, filepath.Dir(path)) {
				continue
			}
			f, ok := inspectWireFile(path, rel)
			if ok {
				files = append(files, f)
			}
			if !ok || f.modTimeNS/1e6 < nowMS-15*60_000 {
				delete(c.active, rel)
			}
		}
		slices.SortFunc(files, func(a, b wireFileEntry) int { return strings.Compare(a.rel, b.rel) })
	}
	minAtMS := max(nowMS-workUsageRetentionMS, c.cursor.ClearedBeforeMS)
	syncCtx := &workUsageSyncContext{c: c}
	imported := 0
	for _, f := range files {
		key := prefix + f.rel
		mark, exists := c.cursor.Files[key]
		if exists && mark.Size == f.size && mark.ModTimeNS == f.modTimeNS && mark.Offset == f.size {
			continue
		}
		startOffset := mark.Offset
		if startOffset > f.size || startOffset < 0 {
			startOffset = 0
		}
		newOffset, count := c.scanWireFile(homeTag, f, startOffset, nowMS, minAtMS, syncCtx)
		imported += count
		next := workWireFileMark{Size: f.size, ModTimeNS: f.modTimeNS, Offset: newOffset}
		if !exists || next != mark {
			c.cursor.Files[key] = next
			c.pendingFlush = true
		}
	}
	c.pendingFlush = c.pendingFlush || deleted
	if c.pendingFlush && (deleted || imported > 0 || !background || nowMS-c.lastFlush >= 15_000) {
		c.saveCursorLocked()
	}
	if syncCtx.ledgerChanges > 0 && c.dedup != nil {
		c.advanceGatewayIndex(syncCtx)
	}
	if imported > 0 && c.budget != nil {
		c.budget.invalidateSpendCache()
	}
	return imported
}

type wireFileEntry struct {
	rel       string
	fullPath  string
	size      int64
	modTimeNS int64
}

type wireDirectory struct {
	info    os.FileInfo
	entries []wireDirectoryEntry
}

type wireDirectoryEntry struct {
	name string
	dir  bool
}

func inspectWireFile(path, rel string) (wireFileEntry, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return wireFileEntry{}, false
	}
	return wireFileEntry{rel: rel, fullPath: path, size: info.Size(), modTimeNS: info.ModTime().UnixNano()}, true
}

func wireParentsAreDirectories(root, dir string) bool {
	for dir != root {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	return true
}

func (c *workUsageCollector) discoverWireFiles(root string, info os.FileInfo) ([]wireFileEntry, bool) {
	limit := c.maxFiles
	if limit <= 0 {
		limit = workUsageMaxFiles
	}
	var files []wireFileEntry
	complete := true
	nextCache := make(map[string]wireDirectory, len(c.dirCache))
	var walk func(string, string, os.FileInfo, int)
	walk = func(dir, rel string, info os.FileInfo, depth int) {
		if len(files) >= limit {
			complete = false
			return
		}
		cached := c.dirCache[dir]
		if !sameFileVersion(info, cached.info) {
			entries, err := os.ReadDir(dir)
			if err != nil {
				complete = false
				return
			}
			cached = wireDirectory{info: info}
			for _, entry := range entries {
				name := entry.Name()
				if strings.HasPrefix(name, ".") {
					continue
				}
				if entry.IsDir() || name == "wire.jsonl" && entry.Type().IsRegular() {
					cached.entries = append(cached.entries, wireDirectoryEntry{name: name, dir: entry.IsDir()})
				}
			}
		}
		nextCache[dir] = cached
		for _, entry := range cached.entries {
			if len(files) >= limit {
				complete = false
				return
			}
			path := filepath.Join(dir, entry.name)
			if !entry.dir {
				if f, ok := inspectWireFile(path, rel+entry.name); ok {
					files = append(files, f)
				}
				continue
			}
			if depth < workUsageMaxDepth {
				if child, err := os.Lstat(path); err == nil && child.IsDir() {
					walk(path, rel+entry.name+"/", child, depth+1)
				} else if err != nil && !errors.Is(err, os.ErrNotExist) {
					complete = false
				}
			}
		}
	}
	walk(root, "", info, 0)
	slices.SortFunc(files, func(a, b wireFileEntry) int { return strings.Compare(a.rel, b.rel) })
	c.dirCache = nextCache
	return files, complete
}

func (c *workUsageCollector) scanWireFile(
	homeTag string,
	f wireFileEntry,
	startOffset int64,
	nowMS int64,
	minAtMS int64,
	syncCtx *workUsageSyncContext,
) (int64, int) {
	file, err := os.Open(f.fullPath)
	if err != nil {
		return startOffset, 0
	}
	defer file.Close()

	if startOffset > 0 {
		if _, err := file.Seek(startOffset, io.SeekStart); err != nil {
			return startOffset, 0
		}
	}

	reader := bufio.NewReaderSize(file, 32*1024)
	offset := startOffset
	imported := 0
	convID := conversationIDFromWireRel(f.rel)

	for {
		lineStart := offset
		line, lineLen, complete, oversized, readErr := readBoundedLine(reader, workUsageMaxLineBytes)
		if !complete {
			break
		}
		if !oversized && bytes.Contains(line, []byte(`"usage.record"`)) {
			resolver, prices, existingGW := syncCtx.ensure()
			entry, ok, deferLine := buildWireLedgerEntry(homeTag, f.rel, lineStart, convID, line, nowMS, minAtMS, resolver, prices, existingGW)
			if deferLine {
				break
			}
			if ok {
				res := c.ledger.Record(entry)
				if res.OK && res.Changed && syncCtx.existingGW != nil && c.snapshotGateway == nil {
					syncCtx.ledgerChanges++
					if !res.Duplicate {
						syncCtx.ledgerAdded++
					}
					if c.dedupFile != nil {
						if raw, err := json.Marshal(res.Record); err == nil {
							syncCtx.ledgerBytes += int64(len(raw) + 1)
						}
					}
				}
				if res.OK && !res.Duplicate {
					imported++
				}
			}
		}
		offset += int64(lineLen)
		if readErr != nil {
			break
		}
	}
	return offset, imported
}

// readBoundedLine reads one newline-terminated line. If a line exceeds maxBytes,
// it drains bytes until '\n' without retaining the payload in memory, returning
// oversized=true and the exact byte count consumed so offsets stay accurate.
func readBoundedLine(r *bufio.Reader, maxBytes int) (line []byte, totalLen int, complete bool, oversized bool, err error) {
	for {
		chunk, sliceErr := r.ReadSlice('\n')
		totalLen += len(chunk)
		if !oversized {
			if len(line)+len(chunk) > maxBytes {
				oversized = true
				line = nil
			} else {
				line = append(line, chunk...)
			}
		}
		if sliceErr == nil {
			return line, totalLen, true, oversized, nil
		}
		if errors.Is(sliceErr, bufio.ErrBufferFull) {
			continue
		}
		// EOF before newline: incomplete trailing write, leave offset untouched.
		return nil, 0, false, false, sliceErr
	}
}

func conversationIDFromWireRel(rel string) *string {
	parts := strings.Split(rel, "/")
	if len(parts) < 4 {
		return nil
	}
	// Expected shape: <workspace>/<conversation>/agents/<agentId>/wire.jsonl
	conv := strings.TrimSpace(parts[1])
	if conv == "" || !wireIdentifierPattern.MatchString(conv) {
		return nil
	}
	return &conv
}

func nonNegativePtr(v *int64) *int64 {
	if v == nil || *v < 0 {
		return nil
	}
	cp := *v
	return &cp
}

func buildWireLedgerEntry(
	homeTag string,
	rel string,
	lineOffset int64,
	convID *string,
	line []byte,
	nowMS int64,
	minAtMS int64,
	resolver workModelResolver,
	prices *protocol.PriceTable,
	existingGW *gatewayDedupLookup,
) (ledger.Entry, bool, bool) {
	var ev wireUsageEvent
	if json.Unmarshal(line, &ev) != nil {
		return ledger.Entry{}, false, false
	}
	if ev.Type != "usage.record" || ev.Usage == nil || ev.Time <= 0 {
		return ledger.Entry{}, false, false
	}
	if ev.Time < minAtMS {
		return ledger.Entry{}, false, false
	}
	scope := strings.ToLower(strings.TrimSpace(ev.UsageScope))
	if scope != "" && scope != "turn" && scope != "step" {
		return ledger.Entry{}, false, false
	}

	inputOther := nonNegativePtr(ev.Usage.InputOther)
	cacheRead := nonNegativePtr(ev.Usage.InputCacheRead)
	cacheWrite := nonNegativePtr(ev.Usage.InputCacheCreation)
	outputTokens := nonNegativePtr(ev.Usage.Output)

	var inputTokens *int64
	if inputOther != nil || cacheRead != nil || cacheWrite != nil {
		var sum int64
		for _, value := range []*int64{inputOther, cacheRead, cacheWrite} {
			if value != nil {
				if *value > math.MaxInt64-sum {
					return ledger.Entry{}, false, false
				}
				sum += *value
			}
		}
		inputTokens = &sum
	}
	var totalTokens *int64
	if inputTokens != nil && outputTokens != nil {
		if *outputTokens > math.MaxInt64-*inputTokens {
			return ledger.Entry{}, false, false
		}
		sum := *inputTokens + *outputTokens
		totalTokens = &sum
	}
	if inputTokens == nil && outputTokens == nil && cacheRead == nil && cacheWrite == nil {
		return ledger.Entry{}, false, false
	}

	meta, rawAlias := resolver.resolve(ev.Model)
	candidates := wireCandidateIDs(meta, rawAlias)
	if existingGW.match(ev.Time, candidates, inputTokens, outputTokens, totalTokens) {
		return ledger.Entry{}, false, false
	}
	if existingGW != nil && existingGW.index.shouldDefer(nowMS, ev.Time, candidates) {
		return ledger.Entry{}, false, true
	}

	digest := sha256.Sum256([]byte(homeTag + ":" + rel + ":" + strconv.FormatInt(lineOffset, 10)))
	opID := "wire_" + hex.EncodeToString(digest[:12])

	entry := ledger.Entry{
		OperationID:      opID,
		Source:           workUsageSource,
		At:               ev.Time,
		Status:           "completed",
		ModelID:          optional(meta.ModelID),
		ModelAlias:       optional(rawAlias),
		ConnectionID:     optional(meta.ConnectionID),
		ProviderID:       optional(meta.ProviderID),
		Account:          optional(meta.ConnectionID),
		ConversationID:   convID,
		Protocol:         optional(meta.Protocol),
		UpstreamProtocol: optional(meta.UpstreamProtocol),
		InputTokens:      inputTokens,
		OutputTokens:     outputTokens,
		TotalTokens:      totalTokens,
		CacheReadTokens:  cacheRead,
		CacheWriteTokens: cacheWrite,
	}
	if prices != nil && meta.ModelID != "" {
		cost := prices.Cost(meta.ModelID, &protocol.Usage{
			InputTokens:       inputTokens,
			OutputTokens:      outputTokens,
			TotalTokens:       totalTokens,
			CachedInputTokens: cacheRead,
			CacheWriteTokens:  cacheWrite,
		})
		if cost != nil {
			entry.EstimatedCost = cost
			src := prices.Source()
			entry.PriceSource = &src
		}
	}
	return entry, true, false
}
