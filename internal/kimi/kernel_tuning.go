package kimi

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Official Kimi 3.2.33 kernel defaults and validated ranges for managed tuning knobs.
const (
	OfficialCompactionRatio     = 0.85
	OfficialReservedContext     = 50000
	OfficialImageMaxEdgePx      = 2000
	OfficialImageReadByteBudget = 262144
	OfficialSubagentTimeoutMs   = 7200000

	ImageMaxEdgePxMin    = 256
	ImageMaxEdgePxMax    = 8192
	SubagentTimeoutMsMin = 60000
	SubagentTimeoutMsMax = 14400000

	KernelTuningModeInherit = "inherit"
	KernelTuningModeCustom  = "custom"

	kernelTuningBlockBegin = "# BEGIN KIMI WORK GATEWAY KERNEL TUNING"
	kernelTuningBlockEnd   = "# END KIMI WORK GATEWAY KERNEL TUNING"
	kernelTuningMarkerWord = "KIMI WORK GATEWAY KERNEL TUNING"
	kernelTuningReceipt    = "native-kernel-tuning-receipt.json"

	kernelTuningImageTable     = "image"
	kernelTuningImageKey       = "max_edge_px"
	kernelTuningSubagentTable  = "subagent"
	kernelTuningSubagentKey    = "timeout_ms"
	kernelTuningFieldImage     = "imageMaxEdgePx"
	kernelTuningFieldSubagent  = "subagentTimeoutMs"
	kernelTuningOriginalAbsent = "\x00absent"
)

var (
	kernelTuningMarkers    = blockMarkers{begin: kernelTuningBlockBegin, end: kernelTuningBlockEnd}
	kernelTuningFieldOrder = []string{kernelTuningFieldImage, kernelTuningFieldSubagent}
	kernelTuningTableOf    = map[string]string{
		kernelTuningFieldImage:    kernelTuningImageTable,
		kernelTuningFieldSubagent: kernelTuningSubagentTable,
	}
	kernelTuningKeyOf = map[string]string{
		kernelTuningFieldImage:    kernelTuningImageKey,
		kernelTuningFieldSubagent: kernelTuningSubagentKey,
	}
)

// KernelTuningPolicy configures optional [image] and [subagent] kernel parameters.
// Both sub-modes default to "inherit" when omitted, and never write config.toml
// unless explicitly set to "custom".
type KernelTuningPolicy struct {
	ImageMode         string `json:"imageMode,omitempty"`
	ImageMaxEdgePx    *int   `json:"imageMaxEdgePx,omitempty"`
	SubagentMode      string `json:"subagentMode,omitempty"`
	SubagentTimeoutMs *int64 `json:"subagentTimeoutMs,omitempty"`
}

// KernelTuningStatus reports the disk state or the outcome of an update.
type KernelTuningStatus struct {
	State    string              `json:"state"`
	Mode     string              `json:"mode,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Policy   *KernelTuningPolicy `json:"policy,omitempty"`
	Layout   string              `json:"layout,omitempty"`
	Observed map[string]any      `json:"observed,omitempty"`
}

// KernelTuningConfig safely manages the official [image] and [subagent] sections
// inside one explicit Kimi home's config.toml using an independent receipt and
// SHA-256 managed block / table ownership verification.
type KernelTuningConfig struct {
	stateDir string
	paths    configPaths
	receipt  string
	ownerID  string
}

// NewKernelTuningConfig prepares a writer for one explicit Kimi home.
func NewKernelTuningConfig(stateDir, kimiHome string) (*KernelTuningConfig, error) {
	if stateDir == "" || !isAbsPath(stateDir) {
		return nil, errors.New("state_dir_required")
	}
	paths, err := newConfigPaths(kimiHome)
	if err != nil {
		return nil, err
	}
	owner, err := randomUUID()
	if err != nil {
		return nil, err
	}
	return &KernelTuningConfig{
		stateDir: stateDir,
		paths:    paths,
		receipt:  filepath.Join(stateDir, kernelTuningReceipt),
		ownerID:  owner,
	}, nil
}

// HomeDir is the Kimi home this writer targets.
func (c *KernelTuningConfig) HomeDir() string { return c.paths.homeDir }

func validImageMaxEdgePx(v int) bool {
	return v >= ImageMaxEdgePxMin && v <= ImageMaxEdgePxMax
}

func validSubagentTimeoutMs(v int64) bool {
	return v >= SubagentTimeoutMsMin && v <= SubagentTimeoutMsMax
}

func normalizeKernelTuningPolicy(policy KernelTuningPolicy) (*KernelTuningPolicy, bool) {
	imageMode := policy.ImageMode
	if imageMode == "" {
		imageMode = KernelTuningModeInherit
	}
	subagentMode := policy.SubagentMode
	if subagentMode == "" {
		subagentMode = KernelTuningModeInherit
	}
	out := &KernelTuningPolicy{
		ImageMode:    imageMode,
		SubagentMode: subagentMode,
	}
	switch imageMode {
	case KernelTuningModeInherit:
		if policy.ImageMaxEdgePx != nil {
			return nil, false
		}
	case KernelTuningModeCustom:
		if policy.ImageMaxEdgePx == nil || !validImageMaxEdgePx(*policy.ImageMaxEdgePx) {
			return nil, false
		}
		v := *policy.ImageMaxEdgePx
		out.ImageMaxEdgePx = &v
	default:
		return nil, false
	}
	switch subagentMode {
	case KernelTuningModeInherit:
		if policy.SubagentTimeoutMs != nil {
			return nil, false
		}
	case KernelTuningModeCustom:
		if policy.SubagentTimeoutMs == nil || !validSubagentTimeoutMs(*policy.SubagentTimeoutMs) {
			return nil, false
		}
		v := *policy.SubagentTimeoutMs
		out.SubagentTimeoutMs = &v
	default:
		return nil, false
	}
	return out, true
}

func (p *KernelTuningPolicy) isAllInherit() bool {
	return p == nil || (p.ImageMode == KernelTuningModeInherit && p.SubagentMode == KernelTuningModeInherit)
}

func (p *KernelTuningPolicy) overallMode() string {
	if p.isAllInherit() {
		return KernelTuningModeInherit
	}
	return KernelTuningModeCustom
}

func renderKernelTuningField(policy *KernelTuningPolicy, field string) (string, bool) {
	switch field {
	case kernelTuningFieldImage:
		if policy.ImageMode != KernelTuningModeCustom || policy.ImageMaxEdgePx == nil {
			return "", false
		}
		return strconv.Itoa(*policy.ImageMaxEdgePx), true
	case kernelTuningFieldSubagent:
		if policy.SubagentMode != KernelTuningModeCustom || policy.SubagentTimeoutMs == nil {
			return "", false
		}
		return strconv.FormatInt(*policy.SubagentTimeoutMs, 10), true
	default:
		return "", false
	}
}

// ---------------------------------------------------------------------------
// receipt

type kernelTuningBlockRef struct {
	OwnerID  string `json:"ownerID"`
	BodyHash string `json:"bodyHash"`
}

type kernelTuningReceiptFile struct {
	SchemaVersion    int                   `json:"schemaVersion"`
	OwnerID          string                `json:"ownerID"`
	KimiDir          string                `json:"kimiDir"`
	ConfigPath       string                `json:"configPath"`
	Layout           string                `json:"layout"`
	Block            *kernelTuningBlockRef `json:"block,omitempty"`
	Values           map[string]string     `json:"values,omitempty"`
	Written          map[string]string     `json:"written,omitempty"`
	Original         map[string]string     `json:"original,omitempty"`
	AddedTables      map[string]bool       `json:"addedTables,omitempty"`
	HeaderEOLPatched bool                  `json:"headerEolPatched,omitempty"`
}

type kernelTuningReceiptState struct {
	kind  string
	raw   []byte
	value *kernelTuningReceiptFile
}

func (c *KernelTuningConfig) readReceipt() kernelTuningReceiptState {
	value, file := readTOMLReceipt(c.receipt, func(value kernelTuningReceiptFile) bool {
		return value.SchemaVersion == 1 && uuidPattern.MatchString(value.OwnerID) &&
			value.KimiDir == c.paths.homeDir && value.ConfigPath == c.paths.configPath
	})
	return kernelTuningReceiptState{kind: file.kind, raw: file.raw, value: value}
}

func (c *KernelTuningConfig) writeReceipt(value *kernelTuningReceiptFile) string {
	return writeTOMLReceipt(c.stateDir, c.receipt, value, "receipt_unavailable")
}

func (c *KernelTuningConfig) removeReceipt() { removeFile(c.receipt) }

// ---------------------------------------------------------------------------
// scan

type kernelTuningEntry struct {
	line  int
	value string
}

type kernelTuningScan struct {
	raw      string
	lines    []tomlLine
	block    *subagentBlock
	entries  map[string]kernelTuningEntry
	headerAt map[string]int
	issue    string
}

func isKernelTuningTable(name string) bool {
	return name == kernelTuningImageTable || name == kernelTuningSubagentTable
}

func scanKernelTuning(raw string) kernelTuningScan {
	lines := splitTOML(raw)
	scan := kernelTuningScan{
		raw:      raw,
		lines:    lines,
		entries:  map[string]kernelTuningEntry{},
		headerAt: map[string]int{},
	}
	var begins, ends []int
	for i, line := range lines {
		switch strings.TrimSpace(line.text) {
		case kernelTuningBlockBegin:
			begins = append(begins, i)
		case kernelTuningBlockEnd:
			ends = append(ends, i)
		}
	}
	if len(begins) > 1 || len(ends) > 1 {
		scan.issue = "duplicate_block"
		return scan
	}
	if len(begins) != len(ends) || (len(begins) == 1 && ends[0] < begins[0]) {
		scan.issue = "unterminated_block"
		return scan
	}
	start, stop := -1, -1
	if len(begins) == 1 {
		start, stop = begins[0], ends[0]
	}
	for i, line := range lines {
		if start >= 0 && i >= start && i <= stop {
			continue
		}
		if strings.Contains(line.text, kernelTuningMarkerWord) {
			scan.issue = "suspicious_marker"
			return scan
		}
	}
	if start >= 0 {
		if start+1 >= len(lines) {
			scan.issue = "block_modified"
			return scan
		}
		owner := subagentOwnerLine.FindStringSubmatch(lines[start+1].text)
		if owner == nil {
			scan.issue = "block_modified"
			return scan
		}
		body := make([]string, 0, stop-start)
		for _, line := range lines[start+2 : stop] {
			body = append(body, line.text)
		}
		if tomlDigest(body) != owner[2] {
			scan.issue = "block_modified"
			return scan
		}
		scan.block = &subagentBlock{
			begin:    start,
			end:      stop,
			ownerID:  owner[1],
			digest:   owner[2],
			addedEOL: owner[3] == "1",
		}
	}

	table := ""
	seenHeaders := map[string]int{}
	for i, line := range lines {
		if scan.block != nil && i >= scan.block.begin && i <= scan.block.end {
			continue
		}
		trimmed := strings.TrimSpace(line.text)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		code, issue := tomlCode(line.text)
		if issue != "" {
			scan.issue = issue
			return scan
		}
		lead := strings.IndexFunc(line.text, func(r rune) bool { return r != ' ' && r != '\t' })
		if lead < 0 {
			continue
		}
		if line.text[lead] == '[' {
			array := strings.HasPrefix(line.text[lead:], "[[")
			closeIdx := strings.LastIndexByte(code, ']')
			if closeIdx < 0 {
				table = ""
				continue
			}
			inner := lead + 1
			if array {
				inner++
				closeIdx--
			}
			segments := tomlKeySegments(line.text, inner, closeIdx)
			if len(segments) > 0 && isKernelTuningTable(segments[0]) {
				if array || len(segments) > 1 {
					scan.issue = "unsupported_layout"
					return scan
				}
				seenHeaders[segments[0]]++
				if seenHeaders[segments[0]] > 1 {
					scan.issue = "duplicate_table"
					return scan
				}
				table = segments[0]
				scan.headerAt[table] = i
				continue
			}
			table = ""
			continue
		}
		eq := strings.IndexByte(code, '=')
		if eq < 0 {
			continue
		}
		key := tomlKeySegments(line.text, lead, eq)
		if table == "" && len(key) > 0 && isKernelTuningTable(key[0]) {
			scan.issue = "unsupported_layout"
			return scan
		}
		if !isKernelTuningTable(table) || len(key) != 1 {
			continue
		}
		rawValue := strings.TrimSpace(code[eq+1:])
		for _, field := range kernelTuningFieldOrder {
			if kernelTuningTableOf[field] != table || kernelTuningKeyOf[field] != key[0] {
				continue
			}
			if _, err := strconv.ParseInt(rawValue, 10, 64); err != nil {
				scan.issue = "unreadable_value"
				return scan
			}
			if _, duplicate := scan.entries[field]; duplicate {
				scan.issue = "duplicate_key"
				return scan
			}
			scan.entries[field] = kernelTuningEntry{line: i, value: rawValue}
		}
	}
	return scan
}

func (c *KernelTuningConfig) savedPolicy(receipt kernelTuningReceiptState) *KernelTuningPolicy {
	if receipt.kind != "valid" {
		return nil
	}
	policy := &KernelTuningPolicy{
		ImageMode:    KernelTuningModeInherit,
		SubagentMode: KernelTuningModeInherit,
	}
	chosen := 0
	if raw, ok := receipt.value.Values[kernelTuningFieldImage]; ok {
		if v, err := strconv.Atoi(raw); err == nil && validImageMaxEdgePx(v) {
			policy.ImageMode = KernelTuningModeCustom
			policy.ImageMaxEdgePx = &v
			chosen++
		}
	}
	if raw, ok := receipt.value.Values[kernelTuningFieldSubagent]; ok {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && validSubagentTimeoutMs(v) {
			policy.SubagentMode = KernelTuningModeCustom
			policy.SubagentTimeoutMs = &v
			chosen++
		}
	}
	if chosen == 0 {
		return nil
	}
	return policy
}

func (c *KernelTuningConfig) ownsValue(receipt kernelTuningReceiptState, snapshot kernelTuningScan, field string) bool {
	if receipt.kind != "valid" {
		return false
	}
	entry, ok := snapshot.entries[field]
	if !ok {
		return false
	}
	written := receipt.value.Written[field]
	return written == entry.value || receipt.value.Values[field] == entry.value
}

// State reports what is currently on disk without writing anything.
func (c *KernelTuningConfig) State() KernelTuningStatus {
	snapshot, issue := c.snapshot()
	receipt := c.readReceipt()
	if issue != "" {
		if issue == "config_missing" {
			return KernelTuningStatus{State: NativeStateWaiting, Mode: KernelTuningModeInherit, Reason: issue}
		}
		return KernelTuningStatus{State: NativeStateConflict, Reason: issue}
	}
	if receipt.kind == "corrupt" || receipt.kind == "unsafe" {
		return KernelTuningStatus{State: NativeStateConflict, Reason: "receipt_unverified"}
	}
	observed := map[string]any{}
	for field, entry := range snapshot.entries {
		observed[field] = entry.value
	}
	if snapshot.block != nil {
		policy := c.savedPolicy(receipt)
		if policy == nil || receipt.value.Block == nil {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "receipt_unverified", Observed: observed}
		}
		if receipt.value.Block.BodyHash != snapshot.block.digest {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "owner_conflict", Observed: observed}
		}
		for field := range snapshot.entries {
			if !c.ownsValue(receipt, snapshot, field) {
				return KernelTuningStatus{State: NativeStateConflict, Reason: "foreign_value", Observed: observed}
			}
		}
		return KernelTuningStatus{
			State:    NativeStateFileApplied,
			Mode:     KernelTuningModeCustom,
			Policy:   policy,
			Layout:   "block",
			Observed: observed,
		}
	}
	for field := range snapshot.entries {
		if !c.ownsValue(receipt, snapshot, field) {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "foreign_value", Observed: observed}
		}
	}
	if policy := c.savedPolicy(receipt); policy != nil && receipt.value.Layout == "table" {
		return KernelTuningStatus{
			State:    NativeStateFileApplied,
			Mode:     KernelTuningModeCustom,
			Policy:   policy,
			Layout:   "table",
			Observed: observed,
		}
	}
	return KernelTuningStatus{
		State:  NativeStateInherit,
		Mode:   KernelTuningModeInherit,
		Policy: &KernelTuningPolicy{ImageMode: KernelTuningModeInherit, SubagentMode: KernelTuningModeInherit},
	}
}

// Update validates and applies a kernel tuning policy. Setting both sections to
// "inherit" removes managed blocks/entries and restores original bytes without
// touching unrelated sections such as [loop_control] or [secondary_model].
func (c *KernelTuningConfig) Update(policy KernelTuningPolicy) KernelTuningStatus {
	normalized, ok := normalizeKernelTuningPolicy(policy)
	if !ok {
		return KernelTuningStatus{State: NativeStateConflict, Reason: "invalid_policy"}
	}
	snapshot, issue := c.snapshot()
	if issue != "" {
		if issue == "config_missing" && normalized.isAllInherit() {
			c.releaseOwnedReceipt()
			return KernelTuningStatus{
				State:  NativeStateInherit,
				Mode:   KernelTuningModeInherit,
				Policy: normalized,
			}
		}
		if issue == "config_missing" {
			return KernelTuningStatus{State: NativeStateWaiting, Mode: normalized.overallMode(), Reason: issue}
		}
		return KernelTuningStatus{State: NativeStateConflict, Reason: issue}
	}
	if normalized.isAllInherit() {
		return c.release(snapshot, normalized)
	}
	receipt := c.readReceipt()
	if receipt.kind == "corrupt" || receipt.kind == "unsafe" {
		return KernelTuningStatus{State: NativeStateConflict, Reason: "receipt_unverified"}
	}
	if snapshot.block != nil {
		if receipt.kind != "valid" || receipt.value.Block == nil {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "receipt_unverified"}
		}
		if receipt.value.Block.BodyHash != snapshot.block.digest {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "owner_conflict"}
		}
	}
	for field := range snapshot.entries {
		if !c.ownsValue(receipt, snapshot, field) {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "foreign_value"}
		}
	}

	// Prefer the SHA-256 managed block unless the file already defines one of the
	// target sections outside the block (TOML forbids duplicate [table] headers)
	// or we are already maintaining a table-layout receipt.
	useTable := false
	if snapshot.block == nil && receipt.kind == "valid" && receipt.value.Layout == "table" {
		useTable = true
	}
	for _, field := range kernelTuningFieldOrder {
		if _, chosen := renderKernelTuningField(normalized, field); chosen {
			if _, exists := snapshot.headerAt[kernelTuningTableOf[field]]; exists {
				useTable = true
				break
			}
		}
	}
	if useTable {
		return c.applyTable(snapshot, normalized, receipt)
	}
	return c.applyBlock(snapshot, normalized, receipt)
}

func (c *KernelTuningConfig) applyBlock(snapshot kernelTuningScan, policy *KernelTuningPolicy, receipt kernelTuningReceiptState) KernelTuningStatus {
	body := renderKernelTuningBlock(policy)
	rendered, _ := withManagedBlock(kernelTuningAsSubagentScan(snapshot), body, kernelTuningMarkers, c.ownerID, tomlEOL(snapshot.raw))
	values := map[string]string{}
	for _, field := range kernelTuningFieldOrder {
		if raw, chosen := renderKernelTuningField(policy, field); chosen {
			values[field] = raw
		}
	}
	next := &kernelTuningReceiptFile{
		SchemaVersion: 1,
		OwnerID:       c.ownerID,
		KimiDir:       c.paths.homeDir,
		ConfigPath:    c.paths.configPath,
		Layout:        "block",
		Block:         &kernelTuningBlockRef{OwnerID: c.ownerID, BodyHash: tomlDigest(body)},
		Values:        values,
	}
	previous := c.readReceipt()
	if failure := c.writeReceipt(next); failure != "" {
		return KernelTuningStatus{State: NativeStateConflict, Reason: failure}
	}
	if rendered != snapshot.raw {
		if failure := c.commit(snapshot, rendered); failure != "" {
			c.restoreReceipt(previous)
			return KernelTuningStatus{State: NativeStateConflict, Reason: failure}
		}
	}
	return KernelTuningStatus{
		State:  NativeStateFileApplied,
		Mode:   KernelTuningModeCustom,
		Policy: policy,
		Layout: "block",
	}
}

func (c *KernelTuningConfig) applyTable(snapshot kernelTuningScan, policy *KernelTuningPolicy, receipt kernelTuningReceiptState) KernelTuningStatus {
	workingRaw := snapshot.raw
	workingScan := snapshot
	if snapshot.block != nil {
		// Transition cleanly from block to table in a single atomic commit.
		workingRaw = withoutSubagentBlock(kernelTuningAsSubagentScan(snapshot))
		workingScan = scanKernelTuning(workingRaw)
		if workingScan.issue != "" {
			return KernelTuningStatus{State: NativeStateConflict, Reason: workingScan.issue}
		}
	}

	lines := append([]tomlLine(nil), workingScan.lines...)
	eol := tomlEOL(workingRaw)
	original := map[string]string{}
	addedTables := map[string]bool{}
	written := map[string]string{}
	values := map[string]string{}
	if receipt.kind == "valid" {
		for k, v := range receipt.value.Original {
			original[k] = v
		}
		for k, v := range receipt.value.AddedTables {
			if v {
				addedTables[k] = true
			}
		}
	}

	covered := map[string]bool{}
	replace := map[int]tomlLine{}
	remove := map[int]bool{}
	insertsByTable := map[string][]string{}
	for _, field := range kernelTuningFieldOrder {
		raw, chosen := renderKernelTuningField(policy, field)
		if !chosen {
			continue
		}
		covered[field] = true
		table := kernelTuningTableOf[field]
		tomlKey := kernelTuningKeyOf[field]
		values[field] = raw
		written[field] = raw
		if entry, present := workingScan.entries[field]; present {
			if _, kept := original[field]; !kept {
				original[field] = workingScan.lines[entry.line].text
			}
			replace[entry.line] = tomlLine{text: tomlKey + " = " + raw, eol: workingScan.lines[entry.line].eol}
			continue
		}
		if _, kept := original[field]; !kept {
			original[field] = kernelTuningOriginalAbsent
		}
		insertsByTable[table] = append(insertsByTable[table], tomlKey+" = "+raw)
	}

	for _, field := range kernelTuningFieldOrder {
		if covered[field] || receipt.kind != "valid" {
			continue
		}
		entry, present := workingScan.entries[field]
		if !present || !c.ownsValue(receipt, workingScan, field) {
			continue
		}
		if orig, kept := receipt.value.Original[field]; kept && orig != kernelTuningOriginalAbsent {
			replace[entry.line] = tomlLine{text: orig, eol: workingScan.lines[entry.line].eol}
		} else {
			remove[entry.line] = true
		}
	}

	headerEOLPatched := receipt.kind == "valid" && receipt.value.HeaderEOLPatched
	insertedTables := map[string]bool{}
	out := make([]tomlLine, 0, len(lines)+4)
	for i, line := range lines {
		if remove[i] {
			continue
		}
		if next, ok := replace[i]; ok {
			out = append(out, next)
		} else {
			out = append(out, line)
		}
		for _, table := range []string{kernelTuningImageTable, kernelTuningSubagentTable} {
			if headerIdx, exists := workingScan.headerAt[table]; exists && i == headerIdx &&
				!insertedTables[table] && len(insertsByTable[table]) > 0 {
				if out[len(out)-1].eol == "" {
					out[len(out)-1].eol = eol
					headerEOLPatched = true
				}
				for _, text := range insertsByTable[table] {
					out = append(out, tomlLine{text: text, eol: eol})
				}
				insertedTables[table] = true
			}
		}
	}

	for _, table := range []string{kernelTuningImageTable, kernelTuningSubagentTable} {
		if insertedTables[table] || len(insertsByTable[table]) == 0 {
			continue
		}
		if len(out) > 0 && out[len(out)-1].eol == "" {
			out[len(out)-1].eol = eol
			headerEOLPatched = true
		}
		out = append(out, tomlLine{text: "[" + table + "]", eol: eol})
		for _, text := range insertsByTable[table] {
			out = append(out, tomlLine{text: text, eol: eol})
		}
		addedTables[table] = true
	}

	out, headerEOLPatched = pruneAddedEmptyTables(out, addedTables, headerEOLPatched)

	next := &kernelTuningReceiptFile{
		SchemaVersion:    1,
		OwnerID:          c.ownerID,
		KimiDir:          c.paths.homeDir,
		ConfigPath:       c.paths.configPath,
		Layout:           "table",
		Values:           values,
		Written:          written,
		Original:         original,
		AddedTables:      addedTables,
		HeaderEOLPatched: headerEOLPatched,
	}
	previous := c.readReceipt()
	if failure := c.writeReceipt(next); failure != "" {
		return KernelTuningStatus{State: NativeStateConflict, Reason: failure}
	}
	rendered := joinTOML(out)
	if rendered != snapshot.raw {
		if failure := c.commit(snapshot, rendered); failure != "" {
			c.restoreReceipt(previous)
			return KernelTuningStatus{State: NativeStateConflict, Reason: failure}
		}
	}
	return KernelTuningStatus{
		State:  NativeStateFileApplied,
		Mode:   KernelTuningModeCustom,
		Policy: policy,
		Layout: "table",
	}
}

func (c *KernelTuningConfig) release(snapshot kernelTuningScan, policy *KernelTuningPolicy) KernelTuningStatus {
	receipt := c.readReceipt()
	if receipt.kind == "corrupt" || receipt.kind == "unsafe" {
		return KernelTuningStatus{State: NativeStateConflict, Reason: "receipt_unverified"}
	}
	if receipt.kind != "valid" {
		if snapshot.block != nil {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "receipt_unverified"}
		}
		if len(snapshot.entries) > 0 {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "foreign_value"}
		}
		return KernelTuningStatus{State: NativeStateInherit, Mode: KernelTuningModeInherit, Policy: policy}
	}
	if snapshot.block != nil {
		if receipt.value.Block == nil {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "receipt_unverified"}
		}
		if receipt.value.Block.BodyHash != snapshot.block.digest {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "owner_conflict"}
		}
		if failure := c.commit(snapshot, withoutSubagentBlock(kernelTuningAsSubagentScan(snapshot))); failure != "" {
			return KernelTuningStatus{State: NativeStateConflict, Reason: failure}
		}
		c.removeReceipt()
		return KernelTuningStatus{State: NativeStateRestored, Mode: KernelTuningModeInherit, Policy: policy}
	}

	lines := append([]tomlLine(nil), snapshot.lines...)
	removeSet := map[int]bool{}
	for _, field := range kernelTuningFieldOrder {
		entry, present := snapshot.entries[field]
		if !present {
			continue
		}
		if !c.ownsValue(receipt, snapshot, field) {
			return KernelTuningStatus{State: NativeStateConflict, Reason: "foreign_value"}
		}
		if orig, kept := receipt.value.Original[field]; kept && orig != kernelTuningOriginalAbsent {
			lines[entry.line] = tomlLine{text: orig, eol: snapshot.lines[entry.line].eol}
		} else {
			removeSet[entry.line] = true
		}
	}
	kept := make([]tomlLine, 0, len(lines))
	for i, line := range lines {
		if !removeSet[i] {
			kept = append(kept, line)
		}
	}
	addedTables := map[string]bool{}
	for k, v := range receipt.value.AddedTables {
		if v {
			addedTables[k] = true
		}
	}
	kept, _ = pruneAddedEmptyTables(kept, addedTables, receipt.value.HeaderEOLPatched)
	rendered := joinTOML(kept)
	if rendered != snapshot.raw {
		if failure := c.commit(snapshot, rendered); failure != "" {
			return KernelTuningStatus{State: NativeStateConflict, Reason: failure}
		}
	}
	c.removeReceipt()
	return KernelTuningStatus{State: NativeStateRestored, Mode: KernelTuningModeInherit, Policy: policy}
}

func pruneAddedEmptyTables(lines []tomlLine, addedTables map[string]bool, headerEOLPatched bool) ([]tomlLine, bool) {
	for i := 0; i < len(lines); i++ {
		trimmedHeader := strings.TrimSpace(lines[i].text)
		table := ""
		switch trimmedHeader {
		case "[" + kernelTuningImageTable + "]":
			table = kernelTuningImageTable
		case "[" + kernelTuningSubagentTable + "]":
			table = kernelTuningSubagentTable
		default:
			continue
		}
		if !addedTables[table] {
			continue
		}
		empty := true
		for j := i + 1; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j].text)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.HasPrefix(trimmed, "[") {
				break
			}
			empty = false
			break
		}
		if !empty {
			continue
		}
		removedLast := i == len(lines)-1
		lines = append(lines[:i], lines[i+1:]...)
		delete(addedTables, table)
		if removedLast && len(lines) > 0 && headerEOLPatched {
			lines[len(lines)-1].eol = ""
			headerEOLPatched = false
		}
		i--
	}
	if headerEOLPatched && len(lines) > 0 {
		last := &lines[len(lines)-1]
		if code, issue := tomlCode(last.text); issue == "" && isKernelTuningTable(strings.Trim(strings.TrimSpace(code), "[]")) {
			last.eol = ""
			headerEOLPatched = false
		}
	}
	return lines, headerEOLPatched
}

func (c *KernelTuningConfig) restoreReceipt(previous kernelTuningReceiptState) {
	if previous.kind == "valid" {
		_ = c.writeReceipt(previous.value)
	} else {
		c.removeReceipt()
	}
}

func (c *KernelTuningConfig) releaseOwnedReceipt() {
	if receipt := c.readReceipt(); receipt.kind == "valid" && receipt.value.OwnerID == c.ownerID {
		c.removeReceipt()
	}
}

func (c *KernelTuningConfig) snapshot() (kernelTuningScan, string) {
	if issue := c.paths.guardConfig(); issue != "" {
		return kernelTuningScan{}, issue
	}
	raw, err := os.ReadFile(c.paths.configPath)
	if err != nil {
		if isNotExist(err) {
			return kernelTuningScan{}, "config_missing"
		}
		return kernelTuningScan{}, "config_unavailable"
	}
	scan := scanKernelTuning(string(raw))
	if scan.issue != "" {
		return scan, scan.issue
	}
	return scan, ""
}

func (c *KernelTuningConfig) commit(snapshot kernelTuningScan, next string) string {
	return commitTOML(c.paths.configPath, snapshot.raw, next, false)
}

func renderKernelTuningBlock(policy *KernelTuningPolicy) []string {
	var body []string
	if policy.ImageMode == KernelTuningModeCustom && policy.ImageMaxEdgePx != nil {
		body = append(body, "["+kernelTuningImageTable+"]",
			kernelTuningImageKey+" = "+strconv.Itoa(*policy.ImageMaxEdgePx))
	}
	if policy.SubagentMode == KernelTuningModeCustom && policy.SubagentTimeoutMs != nil {
		body = append(body, "["+kernelTuningSubagentTable+"]",
			kernelTuningSubagentKey+" = "+strconv.FormatInt(*policy.SubagentTimeoutMs, 10))
	}
	return body
}

func kernelTuningAsSubagentScan(scan kernelTuningScan) subagentScan {
	return subagentScan{raw: scan.raw, lines: scan.lines, block: scan.block}
}

func (p KernelTuningPolicy) Valid() bool { _, ok := normalizeKernelTuningPolicy(p); return ok }
