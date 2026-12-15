// Package ledger is a durable, redacted account of the token usage this process
// actually saw.
//
// Three rules shape it:
//
//   - Only evidence is stored. A count the upstream did not report is null in
//     the record and in the aggregate — never a zero, because a zero-token
//     request and a request whose usage was never reported are different facts
//     and the user acts differently on them. Every published field is always
//     present, so a consumer never has to tell a missing key from an unknown
//     value.
//   - Nothing from the conversation is stored. Records are built from a
//     whitelist of fields, so a prompt, a body or a key cannot ride along even
//     if a caller passes one. Account and key identifiers are reduced to a
//     digest before they are written.
//   - Writing must never cost a reply. Every filesystem call is contained; a
//     damaged file, an unwritable directory or a failed rename leaves the
//     in-memory history intact and reports a diagnosable state instead of
//     returning an error into the request path.
package ledger

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/platform"
)

// SchemaVersion is the on-disk and query envelope version.
const SchemaVersion = 1

// statuses is the closed vocabulary a record may carry.
var statuses = []string{"started", "completed", "incomplete", "failed", "cancelled"}

var statusSet = map[string]bool{"started": true, "completed": true, "incomplete": true,
	"failed": true, "cancelled": true}

// Published is the shape of one record, in the order the panel renders it.
var Published = []string{"providerId", "connectionId", "modelId", "modelAlias", "account", "apiKeyId",
	"conversationId", "protocol", "upstreamProtocol", "inputTokens", "outputTokens", "totalTokens",
	"cacheReadTokens", "cacheWriteTokens", "latencyMs", "firstByteMs", "outputTokensPerSecond", "httpStatus", "errorCode", "priceSource", "estimatedCost"}

const (
	maxBuckets    = 5000
	maxIdentifier = 128
	dayMillis     = 86400000
)

// Errors a caller can act on.
var (
	ErrInvalidLedgerFile    = errors.New("invalid_ledger_file")
	ErrInvalidLedgerOptions = errors.New("invalid_ledger_options")
	ErrInvalidEntry         = errors.New("invalid_entry")
	ErrInvalidOperationID   = errors.New("invalid_operation_id")
	ErrInvalidSource        = errors.New("invalid_source")
	ErrInvalidAt            = errors.New("invalid_at")
	ErrInvalidStatus        = errors.New("invalid_status")
	ErrInvalidTimeZone      = errors.New("invalid_time_zone")
	ErrInvalidRange         = errors.New("invalid_range")
	ErrInvalidRangePreset   = errors.New("invalid_range_preset")
	ErrInvalidFilter        = errors.New("invalid_filter")
	ErrInvalidLimit         = errors.New("invalid_limit")
	ErrInvalidNow           = errors.New("invalid_now")
	ErrRangeTooLarge        = errors.New("range_too_large")
)

// Options configures one ledger. Retention is bounded in both directions so a
// long-running gateway cannot grow the file without limit.
type Options struct {
	File         string
	MaxRecords   int
	MaxAgeDays   int
	CompactEvery int
	MaxFileBytes int64
	Now          func() int64
}

func defaultOptions(options Options) (Options, error) {
	if options.File == "" {
		return options, ErrInvalidLedgerFile
	}
	if options.MaxRecords == 0 {
		options.MaxRecords = 20000
	}
	if options.MaxAgeDays == 0 {
		options.MaxAgeDays = 90
	}
	if options.CompactEvery == 0 {
		options.CompactEvery = 128
	}
	if options.MaxFileBytes == 0 {
		options.MaxFileBytes = 16 * 1024 * 1024
	}
	if options.MaxRecords < 1 || options.MaxAgeDays < 1 || options.CompactEvery < 1 || options.MaxFileBytes < 1 {
		return options, ErrInvalidLedgerOptions
	}
	if options.Now == nil {
		options.Now = func() int64 { return time.Now().UnixMilli() }
	}
	absolute, err := filepath.Abs(options.File)
	if err != nil {
		return options, ErrInvalidLedgerFile
	}
	options.File = absolute
	return options, nil
}

// Record is one published request. Fields are pointers so "unknown" is a null
// and never a zero.
type Record struct {
	OperationID      string   `json:"operationId"`
	Source           string   `json:"source"`
	At               string   `json:"at"`
	Status           string   `json:"status"`
	DataSource       string   `json:"dataSource"`
	ProviderID       *string  `json:"providerId"`
	ConnectionID     *string  `json:"connectionId"`
	ModelID          *string  `json:"modelId"`
	ModelAlias       *string  `json:"modelAlias"`
	Account          *string  `json:"account"`
	APIKeyID         *string  `json:"apiKeyId"`
	ConversationID   *string  `json:"conversationId"`
	Protocol         *string  `json:"protocol"`
	UpstreamProtocol *string  `json:"upstreamProtocol"`
	InputTokens      *int64   `json:"inputTokens"`
	OutputTokens     *int64   `json:"outputTokens"`
	TotalTokens      *int64   `json:"totalTokens"`
	CacheReadTokens  *int64   `json:"cacheReadTokens"`
	CacheWriteTokens *int64   `json:"cacheWriteTokens"`
	LatencyMS        *int64   `json:"latencyMs"`
	FirstByteMS      *int64   `json:"firstByteMs"`
	HTTPStatus       *int64   `json:"httpStatus"`
	ErrorCode        *string  `json:"errorCode"`
	PriceSource      *string  `json:"priceSource"`
	EstimatedCost    *float64 `json:"estimatedCost"`
	atMS             int64
	atCached         bool
}

func (r *Record) clone() *Record {
	copied := *r
	copied.ProviderID = copyPointer(r.ProviderID)
	copied.ConnectionID = copyPointer(r.ConnectionID)
	copied.ModelID = copyPointer(r.ModelID)
	copied.ModelAlias = copyPointer(r.ModelAlias)
	copied.Account = copyPointer(r.Account)
	copied.APIKeyID = copyPointer(r.APIKeyID)
	copied.ConversationID = copyPointer(r.ConversationID)
	copied.Protocol = copyPointer(r.Protocol)
	copied.UpstreamProtocol = copyPointer(r.UpstreamProtocol)
	copied.InputTokens = copyPointer(r.InputTokens)
	copied.OutputTokens = copyPointer(r.OutputTokens)
	copied.TotalTokens = copyPointer(r.TotalTokens)
	copied.CacheReadTokens = copyPointer(r.CacheReadTokens)
	copied.CacheWriteTokens = copyPointer(r.CacheWriteTokens)
	copied.LatencyMS = copyPointer(r.LatencyMS)
	copied.FirstByteMS = copyPointer(r.FirstByteMS)
	copied.HTTPStatus = copyPointer(r.HTTPStatus)
	copied.ErrorCode = copyPointer(r.ErrorCode)
	copied.PriceSource = copyPointer(r.PriceSource)
	copied.EstimatedCost = copyPointer(r.EstimatedCost)
	return &copied
}

func copyPointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func publicValue[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

// Public renders all published fields and uses null for unknown values.
func (r *Record) Public() map[string]any {
	return map[string]any{
		"operationId": r.OperationID, "source": r.Source, "at": r.At,
		"status": r.Status, "dataSource": r.DataSource,
		"providerId":       publicValue(r.ProviderID),
		"connectionId":     publicValue(r.ConnectionID),
		"modelId":          publicValue(r.ModelID),
		"modelAlias":       publicValue(r.ModelAlias),
		"account":          publicValue(r.Account),
		"apiKeyId":         publicValue(r.APIKeyID),
		"conversationId":   publicValue(r.ConversationID),
		"protocol":         publicValue(r.Protocol),
		"upstreamProtocol": publicValue(r.UpstreamProtocol),
		"inputTokens":      publicValue(r.InputTokens),
		"outputTokens":     publicValue(r.OutputTokens),
		"totalTokens":      publicValue(r.TotalTokens),
		"cacheReadTokens":  publicValue(r.CacheReadTokens),
		"cacheWriteTokens":      publicValue(r.CacheWriteTokens),
		"latencyMs":             publicValue(r.LatencyMS),
		"firstByteMs":           publicValue(r.FirstByteMS),
		"outputTokensPerSecond": publicValue(RecordOutputSpeed(r)),
		"httpStatus":            publicValue(r.HTTPStatus),
		"errorCode":        publicValue(r.ErrorCode),
		"priceSource":      publicValue(r.PriceSource),
		"estimatedCost":    publicValue(r.EstimatedCost),
	}
}

// Entry is what a caller hands over. It is deliberately a separate type: a
// caller cannot smuggle an unpublished field into a record.
type Entry struct {
	OperationID      string   `json:"operationId"`
	Source           string   `json:"source"`
	At               any      `json:"at"`
	Status           string   `json:"status"`
	ProviderID       *string  `json:"providerId"`
	ConnectionID     *string  `json:"connectionId"`
	ModelID          *string  `json:"modelId"`
	ModelAlias       *string  `json:"modelAlias"`
	Account          *string  `json:"account"`
	APIKeyID         *string  `json:"apiKeyId"`
	ConversationID   *string  `json:"conversationId"`
	Protocol         *string  `json:"protocol"`
	UpstreamProtocol *string  `json:"upstreamProtocol"`
	InputTokens      *int64   `json:"inputTokens"`
	OutputTokens     *int64   `json:"outputTokens"`
	TotalTokens      *int64   `json:"totalTokens"`
	CacheReadTokens  *int64   `json:"cacheReadTokens"`
	CacheWriteTokens *int64   `json:"cacheWriteTokens"`
	LatencyMS        *int64   `json:"latencyMs"`
	FirstByteMS      *int64   `json:"firstByteMs"`
	HTTPStatus       *int64   `json:"httpStatus"`
	ErrorCode        *string  `json:"errorCode"`
	PriceSource      *string  `json:"priceSource"`
	EstimatedCost    *float64 `json:"estimatedCost"`
	// Usage is the upstream envelope, normalised only when the caller did not
	// hand over separated counts.
	Usage         map[string]any `json:"usage"`
	UsageProtocol string         `json:"usageProtocol"`
}

// Result reports what one write did.
type Result struct {
	OK        bool           `json:"ok"`
	Reason    string         `json:"reason,omitempty"`
	Key       string         `json:"key,omitempty"`
	Duplicate bool           `json:"duplicate"`
	Changed   bool           `json:"changed"`
	Record    map[string]any `json:"record,omitempty"`
}

// Status is the diagnostic view of the ledger file.
type Status struct {
	SchemaVersion int            `json:"schemaVersion"`
	State         string         `json:"state"`
	File          string         `json:"file"`
	Records       int            `json:"records"`
	LastWriteAt   *string        `json:"lastWriteAt"`
	SkippedLines  int            `json:"skippedLines"`
	Retention     map[string]int `json:"retention"`
}

// Ledger is one durable history.
type Ledger struct {
	mu                sync.RWMutex
	generation        uint64
	sourceCounts      map[string]int
	priceSourceCounts map[string]int
	file              string
	maxRecords        int
	maxAgeDays        int
	compactEvery      int
	maxFileBytes      int64
	now               func() int64
	records           []*Record
	index             map[string]*Record
	appended          int
	bytes             int64
	lines             int
	skippedLines      int
	readFailed        bool
	writeIssue        string
	lastWriteAt       *string
	speedMu            sync.Mutex
	speedGen           uint64
	speedCacheValid    bool
	speedCache         map[string]ModelSpeed
	convTotalMu        sync.Mutex
	convTotalGen       uint64
	convTotalValid     bool
	convTotalCache     map[string]ConversationTotal
}

// New loads the history from disk. A missing file is the normal first run, not
// a failure.
func New(options Options) (*Ledger, error) {
	resolved, err := defaultOptions(options)
	if err != nil {
		return nil, err
	}
	ledger := &Ledger{file: resolved.File, maxRecords: resolved.MaxRecords, maxAgeDays: resolved.MaxAgeDays,
		compactEvery: resolved.CompactEvery, maxFileBytes: resolved.MaxFileBytes, now: resolved.Now,
		index: map[string]*Record{}, sourceCounts: make(map[string]int), priceSourceCounts: make(map[string]int)}
	ledger.load()
	return ledger, nil
}

// State reports the health of the file in one word.
func (l *Ledger) State() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stateLocked()
}

func (l *Ledger) stateLocked() string {
	switch {
	case l.writeIssue == "unsafe_file":
		return "unsafe_file"
	case l.writeIssue != "":
		return "write_failed"
	case l.readFailed:
		return "unavailable"
	case l.skippedLines > 0:
		return "corrupt"
	case len(l.records) > 0:
		return "ok"
	default:
		return "empty"
	}
}

// Status is the diagnostic view.
func (l *Ledger) Status() Status {
	l.mu.RLock()
	defer l.mu.RUnlock()
	var last *string
	if l.lastWriteAt != nil {
		copied := *l.lastWriteAt
		last = &copied
	}
	return Status{SchemaVersion: SchemaVersion, State: l.stateLocked(), File: l.file,
		Records: len(l.records), LastWriteAt: last, SkippedLines: l.skippedLines,
		Retention: map[string]int{"maxRecords": l.maxRecords, "maxAgeDays": l.maxAgeDays}}
}

// Records returns a copy of the history, oldest first.
func (l *Ledger) Records() []*Record {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]*Record, len(l.records))
	for i, record := range l.records {
		out[i] = record.clone()
	}
	return out
}

// Generation advances when records or their published fields change.
func (l *Ledger) Generation() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.generation
}

func (l *Ledger) sinceIndex(sinceMS int64) int {
	return sort.Search(len(l.records), func(i int) bool { return l.records[i].AtMillis() >= sinceMS })
}

// ForEachSince visits records at or after sinceMS, oldest first, without
// cloning. Callers must treat each record as read-only and must not call back
// into the ledger while the callback runs.
func (l *Ledger) ForEachSince(sinceMS int64, fn func(*Record) bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, record := range l.records[l.sinceIndex(sinceMS):] {
		if !fn(record) {
			return
		}
	}
}

// VisitSince delivers detached records at or after sinceMS, oldest first.
// The callback runs with the history read-locked and must not call the ledger.
func (l *Ledger) VisitSince(sinceMS int64, fn func(*Record)) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, record := range l.records[l.sinceIndex(sinceMS):] {
		fn(record.clone())
	}
}

// --- persistence -----------------------------------------------------------

func (l *Ledger) load() {
	stat, err := os.Lstat(l.file)
	if err != nil {
		if !os.IsNotExist(err) {
			l.readFailed = true
		}
		return
	}
	if stat.Mode()&os.ModeSymlink != 0 || !stat.Mode().IsRegular() {
		l.readFailed = true
		return
	}
	// A file far larger than this ledger ever writes is not this ledger's
	// document. Reading it to find that out would be the damage.
	limit := int64(math.MaxInt64 - 1)
	if l.maxFileBytes <= limit/4 {
		limit = l.maxFileBytes * 4
	}
	if stat.Size() > limit {
		l.readFailed = true
		return
	}
	file, err := os.Open(l.file)
	if err != nil {
		l.readFailed = true
		return
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(stat, opened) || opened.Size() > limit {
		l.readFailed = true
		return
	}
	var data bytes.Buffer
	data.Grow(int(min(opened.Size(), 32<<20)) + bytes.MinRead)
	_, err = data.ReadFrom(io.LimitReader(file, limit+1))
	raw := data.Bytes()
	if err != nil || int64(len(raw)) > limit {
		l.readFailed = true
		return
	}
	// Close the input before a possible atomic compaction on Windows.
	if file.Close() != nil {
		l.readFailed = true
		return
	}
	l.bytes = int64(len(raw))
	missingNewline := len(raw) > 0 && raw[len(raw)-1] != '\n'
	skipped := 0
	for len(raw) > 0 {
		var line []byte
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 {
			line = raw[:idx]
			raw = raw[idx+1:]
		} else {
			line = raw
			raw = nil
		}
		l.lines++
		if int64(len(line)) > l.maxFileBytes {
			skipped++
			continue
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		// Loaded lines go through the same whitelist as live ones: a
		// hand-edited or injected line cannot introduce a field this ledger
		// does not keep.
		record, err := l.normalizeJSON(line)
		if err != nil {
			skipped++
			continue
		}
		l.insert(record)
	}
	l.skippedLines = skipped
	// A damaged line is dropped from the file as soon as it is recognised, so a
	// later append cannot glue a fresh record onto a truncated tail.
	if l.prune() > 0 || skipped > 0 || missingNewline || l.bytes >= l.maxFileBytes {
		l.compact(0)
	}
}

func (l *Ledger) normalizeJSON(raw []byte) (*Record, error) {
	var entry Entry
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &entry) != nil {
		return nil, ErrInvalidEntry
	}
	return l.normalizeEntry(entry, true)
}

// Normalize turns one entry into a record, applying the whitelist and the
// redaction. It never returns a partially-filled record.
func (l *Ledger) Normalize(entry Entry) (map[string]any, error) {
	record, err := l.normalize(entry)
	if err != nil {
		return nil, err
	}
	return record.Public(), nil
}

func (l *Ledger) normalize(entry Entry) (*Record, error) { return l.normalizeEntry(entry, false) }

func (l *Ledger) normalizeEntry(entry Entry, owned bool) (*Record, error) {
	operationID := identifier(entry.OperationID)
	if operationID == "" {
		return nil, ErrInvalidOperationID
	}
	source := entry.Source
	if source == "" {
		source = "gateway"
	}
	if !sourcePattern.MatchString(source) {
		return nil, ErrInvalidSource
	}
	at := entry.At
	if at == nil {
		at = l.now()
	}
	atMS, ok := parseInstant(at)
	if !ok || atMS < 0 || atMS > 253402300799999 {
		return nil, ErrInvalidAt
	}
	status := entry.Status
	if status == "" {
		status = "completed"
	}
	if !statusSet[status] {
		return nil, ErrInvalidStatus
	}
	const format = "2006-01-02T15:04:05.000Z"
	stamp, isString := at.(string)
	if !isString || len(stamp) != len(format) || stamp[19] != '.' || stamp[23] != 'Z' {
		stamp = time.UnixMilli(atMS).UTC().Format(format)
	}
	record := &Record{OperationID: operationID, Source: source, At: stamp, Status: status, atMS: atMS, atCached: true}
	assign := func(target **string, raw *string, redact bool) {
		if raw == nil {
			return
		}
		var value string
		if redact {
			value = *raw
			if !digestPattern.MatchString(value) {
				value = RedactIdentifier(value)
			}
		} else {
			value = identifier(*raw)
		}
		if value == "" {
			return
		}
		if owned && value == *raw {
			*target = raw
			return
		}
		*target = &value
	}
	assign(&record.ProviderID, entry.ProviderID, false)
	assign(&record.ConnectionID, entry.ConnectionID, false)
	assign(&record.ModelID, entry.ModelID, false)
	assign(&record.ModelAlias, entry.ModelAlias, false)
	assign(&record.Account, entry.Account, true)
	assign(&record.APIKeyID, entry.APIKeyID, true)
	assign(&record.ConversationID, entry.ConversationID, false)
	if entry.Protocol != nil && (*entry.Protocol == "chat" || *entry.Protocol == "responses") {
		value := *entry.Protocol
		record.Protocol = &value
	}
	if entry.UpstreamProtocol != nil && (*entry.UpstreamProtocol == "anthropic" || *entry.UpstreamProtocol == "openai") {
		value := *entry.UpstreamProtocol
		record.UpstreamProtocol = &value
	}

	derived := normalizeUsage(entry.Usage, entry.UsageProtocol)
	// An explicit count wins over a derived one.
	pick := func(explicit *int64, derived *int64) *int64 {
		if explicit != nil {
			value := *explicit
			if value < 0 {
				return nil
			}
			if owned {
				return explicit
			}
			return &value
		}
		if derived != nil {
			value := *derived
			return &value
		}
		return nil
	}
	record.InputTokens = pick(entry.InputTokens, derived.input)
	record.OutputTokens = pick(entry.OutputTokens, derived.output)
	record.TotalTokens = pick(entry.TotalTokens, derived.total)
	record.CacheReadTokens = pick(entry.CacheReadTokens, derived.cacheRead)
	record.CacheWriteTokens = pick(entry.CacheWriteTokens, derived.cacheWrite)
	if entry.LatencyMS != nil && *entry.LatencyMS >= 0 {
		value := *entry.LatencyMS
		record.LatencyMS = &value
	}
	if entry.FirstByteMS != nil && *entry.FirstByteMS >= 0 {
		value := *entry.FirstByteMS
		record.FirstByteMS = &value
	}
	if entry.HTTPStatus != nil && *entry.HTTPStatus >= 100 && *entry.HTTPStatus <= 599 {
		value := *entry.HTTPStatus
		record.HTTPStatus = &value
	}
	if entry.ErrorCode != nil && errorCodePattern.MatchString(*entry.ErrorCode) {
		value := *entry.ErrorCode
		record.ErrorCode = &value
	}
	if entry.PriceSource != nil {
		if value := identifier(*entry.PriceSource); value != "" {
			record.PriceSource = &value
		}
	}
	if entry.EstimatedCost != nil && *entry.EstimatedCost >= 0 && !math.IsInf(*entry.EstimatedCost, 0) {
		value := *entry.EstimatedCost
		record.EstimatedCost = &value
	}
	// Where the numbers came from is derived from the numbers themselves: a
	// record with no token count is a counted request, not a zero-token one.
	record.DataSource = "request_only"
	if record.InputTokens != nil || record.OutputTokens != nil || record.TotalTokens != nil || record.CacheReadTokens != nil || record.CacheWriteTokens != nil {
		record.DataSource = "upstream_usage"
	}
	return record, nil
}

func parseInstant(value any) (int64, bool) {
	switch item := value.(type) {
	case int64:
		return item, true
	case int:
		return int64(item), true
	case float64:
		if !safeFloatMillis(item) {
			return 0, false
		}
		return int64(item), true
	case json.Number:
		parsed, err := item.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, item)
		return parsed.UnixMilli(), err == nil
	}
	return 0, false
}

func keyOf(record *Record) string { return record.Source + ":" + record.OperationID }

func (l *Ledger) insert(record *Record) *Record {
	key := keyOf(record)
	if existing := l.index[key]; existing != nil {
		l.merge(existing, record)
		return existing
	}
	at, size := record.AtMillis(), len(l.records)
	if size == 0 || at >= l.records[size-1].AtMillis() {
		l.records = append(l.records, record)
	} else {
		position := sort.Search(size, func(i int) bool { return l.records[i].AtMillis() > at })
		l.records = append(l.records, nil)
		copy(l.records[position+1:], l.records[position:])
		l.records[position] = record
	}
	l.index[key] = record
	l.sourceCounts[record.Source]++
	if record.PriceSource != nil {
		l.priceSourceCounts[*record.PriceSource]++
	}
	l.generation++
	return record
}

// AtMillis returns the record's timestamp in Unix milliseconds.
func (r *Record) AtMillis() int64 {
	if r.atCached {
		return r.atMS
	}
	ms, _ := parseInstant(r.At)
	return ms
}

func fillMissing[T any](into **T, from *T) bool {
	if *into != nil || from == nil {
		return false
	}
	*into = from
	return true
}

// merge adds missing evidence and allows a started receipt to become terminal.
func (l *Ledger) merge(into, from *Record) bool {
	changed := false
	changed = fillMissing(&into.ProviderID, from.ProviderID) || changed
	changed = fillMissing(&into.ConnectionID, from.ConnectionID) || changed
	changed = fillMissing(&into.ModelID, from.ModelID) || changed
	changed = fillMissing(&into.ModelAlias, from.ModelAlias) || changed
	changed = fillMissing(&into.Account, from.Account) || changed
	changed = fillMissing(&into.APIKeyID, from.APIKeyID) || changed
	changed = fillMissing(&into.ConversationID, from.ConversationID) || changed
	changed = fillMissing(&into.Protocol, from.Protocol) || changed
	changed = fillMissing(&into.UpstreamProtocol, from.UpstreamProtocol) || changed
	changed = fillMissing(&into.InputTokens, from.InputTokens) || changed
	changed = fillMissing(&into.OutputTokens, from.OutputTokens) || changed
	changed = fillMissing(&into.TotalTokens, from.TotalTokens) || changed
	changed = fillMissing(&into.CacheReadTokens, from.CacheReadTokens) || changed
	changed = fillMissing(&into.CacheWriteTokens, from.CacheWriteTokens) || changed
	changed = fillMissing(&into.LatencyMS, from.LatencyMS) || changed
	changed = fillMissing(&into.FirstByteMS, from.FirstByteMS) || changed
	changed = fillMissing(&into.HTTPStatus, from.HTTPStatus) || changed
	changed = fillMissing(&into.ErrorCode, from.ErrorCode) || changed
	changed = fillMissing(&into.EstimatedCost, from.EstimatedCost) || changed
	if fillMissing(&into.PriceSource, from.PriceSource) {
		l.priceSourceCounts[*into.PriceSource]++
		changed = true
	}
	if into.Status == "started" && from.Status != "started" {
		into.Status = from.Status
		changed = true
	}
	if into.DataSource == "request_only" && from.DataSource == "upstream_usage" {
		into.DataSource = "upstream_usage"
		changed = true
	}
	if changed {
		l.generation++
	}
	return changed
}

func removeCount(counts map[string]int, key string) {
	if counts[key] <= 1 {
		delete(counts, key)
		return
	}
	counts[key]--
}

func (l *Ledger) dropOldest(count int) {
	if count <= 0 {
		return
	}
	if count > len(l.records) {
		count = len(l.records)
	}
	for i := 0; i < count; i++ {
		record := l.records[i]
		delete(l.index, keyOf(record))
		removeCount(l.sourceCounts, record.Source)
		if record.PriceSource != nil {
			removeCount(l.priceSourceCounts, *record.PriceSource)
		}
		l.records[i] = nil
	}
	l.records = l.records[count:]
	l.generation++
	if len(l.records) == 0 {
		l.records = nil
		return
	}
	if cap(l.records) > len(l.records)*2 && cap(l.records) > 64 {
		compacted := make([]*Record, len(l.records))
		copy(compacted, l.records)
		l.records = compacted
	}
}

func (l *Ledger) prune() int {
	cutoff := l.now() - int64(l.maxAgeDays)*dayMillis
	drop := 0
	for drop < len(l.records) && l.records[drop].AtMillis() < cutoff {
		drop++
	}
	if len(l.records)-drop > l.maxRecords {
		drop = len(l.records) - l.maxRecords
	}
	if drop > 0 {
		l.dropOldest(drop)
	}
	return drop
}

func (l *Ledger) quarantineUnreadable() error {
	if !l.readFailed {
		return nil
	}
	stat, err := os.Lstat(l.file)
	if err != nil {
		if os.IsNotExist(err) {
			l.readFailed = false
			l.bytes = 0
			l.lines = 0
			l.appended = 0
			return nil
		}
		return err
	}
	if stat.Mode()&os.ModeSymlink != 0 || !stat.Mode().IsRegular() {
		return errors.New("unsafe_ledger_file")
	}
	backup := l.file + ".corrupt." + strconv.FormatInt(l.now(), 10)
	if _, err := os.Lstat(backup); err == nil {
		backup = backup + "." + randomToken()[:8]
	}
	if err := os.Rename(l.file, backup); err != nil {
		return err
	}
	l.readFailed = false
	l.bytes = 0
	l.lines = 0
	l.appended = 0
	return nil
}

func (l *Ledger) guard() error {
	directory := filepath.Dir(l.file)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return errors.New("unsafe_ledger_file")
	}
	directoryStat, err := os.Lstat(directory)
	if err != nil {
		return errors.New("unsafe_ledger_file")
	}
	// A directory that is a link could be repointed at another user's tree
	// between two writes, taking the history with it.
	if directoryStat.Mode()&os.ModeSymlink != 0 || !directoryStat.IsDir() {
		return errors.New("unsafe_ledger_file")
	}
	stat, err := os.Lstat(l.file)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	// The ledger holds a user's history: it must be a private regular file, not
	// a link someone else can retarget.
	if stat.Mode()&os.ModeSymlink != 0 || !stat.Mode().IsRegular() {
		return errors.New("unsafe_ledger_file")
	}
	return nil
}

func (l *Ledger) append(record *Record) {
	if l.writeIssue == "write_failed" {
		l.compact(0)
		return
	}
	if err := l.guard(); err != nil {
		l.writeIssue = "unsafe_file"
		return
	}
	if err := l.quarantineUnreadable(); err != nil {
		if err.Error() == "unsafe_ledger_file" {
			l.writeIssue = "unsafe_file"
		} else {
			l.writeIssue = "write_failed"
		}
		return
	}
	line, err := json.Marshal(record)
	if err != nil {
		l.writeIssue = "write_failed"
		return
	}
	line = append(line, '\n')
	file, err := platform.OpenPrivateAppend(l.file)
	if err != nil {
		l.writeIssue = "write_failed"
		if errors.Is(err, os.ErrPermission) {
			l.writeIssue = "unsafe_file"
		}
		return
	}
	_, writeErr := file.Write(line)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		l.writeIssue = "write_failed"
		return
	}
	l.bytes += int64(len(line))
	l.appended++
	l.lines++
	stamp := time.UnixMilli(l.now()).UTC().Format("2006-01-02T15:04:05.000Z")
	l.lastWriteAt = &stamp
	l.writeIssue = ""
	if l.bytes >= l.maxFileBytes {
		l.compact(0)
		return
	}
	if l.appended >= l.compactEvery {
		if l.lines > len(l.records) {
			l.compact(0)
		} else {
			l.appended = 0
		}
	}
}

// compact rewrites the retained history atomically: a reader never sees a
// half-written file, and a failed write leaves the previous one in place.
func (l *Ledger) compact(remove int) {
	if err := l.guard(); err != nil {
		l.writeIssue = "unsafe_file"
		return
	}
	if err := l.quarantineUnreadable(); err != nil {
		if err.Error() == "unsafe_ledger_file" {
			l.writeIssue = "unsafe_file"
		} else {
			l.writeIssue = "write_failed"
		}
		return
	}
	retained := l.records[remove:]
	encoded := make([][]byte, len(retained))
	var totalBytes int64
	for i, record := range retained {
		line, err := json.Marshal(record)
		if err != nil {
			l.writeIssue = "write_failed"
			return
		}
		encoded[i] = line
		totalBytes += int64(len(line) + 1)
	}
	drop := 0
	if totalBytes >= l.maxFileBytes {
		targetBytes := l.maxFileBytes/4*3 + l.maxFileBytes%4*3/4
		for drop < len(encoded) && (totalBytes >= l.maxFileBytes || (totalBytes > targetBytes && len(encoded)-drop > 1)) {
			totalBytes -= int64(len(encoded[drop]) + 1)
			drop++
		}
	}
	var body bytes.Buffer
	body.Grow(int(totalBytes))
	for _, line := range encoded[drop:] {
		body.Write(line)
		body.WriteByte('\n')
	}
	temporary := l.file + "." + randomToken() + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		l.writeIssue = "write_failed"
		return
	}
	_, writeErr := file.Write(body.Bytes())
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(temporary)
		l.writeIssue = "write_failed"
		return
	}
	if err := os.Rename(temporary, l.file); err != nil {
		_ = os.Remove(temporary)
		l.writeIssue = "write_failed"
		return
	}
	l.dropOldest(remove + drop)
	l.appended = 0
	l.bytes = int64(body.Len())
	l.lines = len(l.records)
	stamp := time.UnixMilli(l.now()).UTC().Format("2006-01-02T15:04:05.000Z")
	l.lastWriteAt = &stamp
	l.writeIssue = ""
}

func randomToken() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "fallback"
	}
	return hex.EncodeToString(buf[:])
}

// --- writing ---------------------------------------------------------------

// Record stores one receipt. It never returns an error into the request path: a
// caller in the hot path gets an answer about what happened, and a storage
// problem is reported through State instead.
func (l *Ledger) Record(entry Entry) Result {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, err := l.normalize(entry)
	if err != nil {
		return Result{OK: false, Reason: err.Error()}
	}
	key := keyOf(record)
	if existing, ok := l.index[key]; ok {
		if !l.merge(existing, record) {
			return Result{OK: true, Key: key, Duplicate: true, Changed: false, Record: existing.Public()}
		}
		l.append(existing)
		return Result{OK: true, Key: key, Duplicate: true, Changed: true, Record: existing.Public()}
	}
	stored := l.insert(record)
	l.prune()
	// A record outside the retention window is already gone from memory; it
	// must not be appended back to the file.
	if l.index[key] == stored {
		l.append(stored)
	}
	return Result{OK: true, Key: key, Duplicate: false, Changed: true, Record: stored.Public()}
}

// ClearResult reports what a clear removed.
type ClearResult struct {
	OK      bool   `json:"ok"`
	Reason  string `json:"reason,omitempty"`
	Removed int    `json:"removed"`
	State   string `json:"state"`
}

// Clear removes history. A clear is explicit and must never remove more than
// asked, so an unparseable boundary is refused.
func (l *Ledger) Clear(before any, timeZone string) ClearResult {
	zone, err := ResolveTimeZone(timeZone)
	if err != nil {
		return ClearResult{OK: false, Reason: "invalid_time_zone"}
	}
	var cutoff *int64
	if before != nil {
		value, ok := BoundaryMillis(before, zone, "start")
		if !ok {
			return ClearResult{OK: false, Reason: "invalid_before"}
		}
		cutoff = &value
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	removed := len(l.records)
	if cutoff != nil {
		removed = l.sinceIndex(*cutoff)
	}
	l.compact(removed)
	if l.writeIssue != "" {
		return ClearResult{Reason: l.writeIssue, State: l.stateLocked()}
	}
	return ClearResult{OK: true, Removed: removed, State: l.stateLocked()}
}

// --- identity --------------------------------------------------------------

// RedactIdentifier turns a credential into a stable, non-reversible group key.
// The raw value never leaves this function.
func RedactIdentifier(value string) string {
	if value == "" || len(value) > 4096 {
		return ""
	}
	sum := sha256.Sum256([]byte(value))
	return "id_" + hex.EncodeToString(sum[:])[:12]
}

func identifier(value string) string {
	if len(value) > maxIdentifier || !identifierPattern.MatchString(value) {
		return ""
	}
	return value
}
