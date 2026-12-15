package ledger

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"time"
	_ "time/tzdata"

	"github.com/wssz527/kimiwork-plus/internal/civiltime"
)

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+%-]{0,127}$`)
	sourcePattern     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	errorCodePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	digestPattern     = regexp.MustCompile(`^id_[a-f0-9]{12}$`)
)

// --- usage normalisation ---------------------------------------------------

type usageCounts struct {
	input, output, total, cacheRead, cacheWrite *int64
}

func countOf(value any) *int64 {
	switch item := value.(type) {
	case float64:
		if item < 0 || !safeFloatMillis(item) {
			return nil
		}
		return int64Ptr(int64(item))
	case int64:
		if item < 0 {
			return nil
		}
		return int64Ptr(item)
	case int:
		if item < 0 {
			return nil
		}
		return int64Ptr(int64(item))
	case json.Number:
		parsed, err := item.Int64()
		if err != nil || parsed < 0 {
			return nil
		}
		return int64Ptr(parsed)
	}
	return nil
}

func sumKnown(values ...*int64) *int64 {
	var total int64
	found := false
	for _, value := range values {
		if value != nil {
			total += *value
			found = true
		}
	}
	if !found {
		return nil
	}
	return int64Ptr(total)
}

// cacheCreation reads Anthropic's cache creation, which is either the flat
// counter or a nested per-lifetime breakdown. Only known parts are summed: a
// missing breakdown is unknown, not zero.
func cacheCreation(value map[string]any) *int64 {
	if flat := countOf(value["cache_creation_input_tokens"]); flat != nil {
		return flat
	}
	nested, ok := value["cache_creation"].(map[string]any)
	if !ok {
		return nil
	}
	return sumKnown(countOf(nested["ephemeral_5m_input_tokens"]), countOf(nested["ephemeral_1h_input_tokens"]))
}

func anthropicUsage(value map[string]any) usageCounts {
	// Anthropic splits the complete input three ways: ordinary input, cache read
	// and cache creation. The sum is what the request actually fed the model, so
	// dropping the cache parts would understate every cached conversation.
	cacheWrite := cacheCreation(value)
	input := sumKnown(countOf(value["input_tokens"]), countOf(value["cache_read_input_tokens"]), cacheWrite)
	output := countOf(value["output_tokens"])
	var total *int64
	if input != nil && output != nil {
		total = int64Ptr(*input + *output)
	}
	return usageCounts{input: input, output: output, total: total,
		cacheRead: countOf(value["cache_read_input_tokens"]), cacheWrite: cacheWrite}
}

func openAIUsage(value map[string]any) usageCounts {
	input := countOf(value["prompt_tokens"])
	if input == nil {
		input = countOf(value["input_tokens"])
	}
	output := countOf(value["completion_tokens"])
	if output == nil {
		output = countOf(value["output_tokens"])
	}
	// A cached prompt is a subset of the prompt, not an extra charge on top of
	// it, so it is reported separately and never added to the total again.
	var cached *int64
	if details, ok := value["prompt_tokens_details"].(map[string]any); ok {
		cached = countOf(details["cached_tokens"])
	}
	if cached == nil {
		if details, ok := value["input_tokens_details"].(map[string]any); ok {
			cached = countOf(details["cached_tokens"])
		}
	}
	total := countOf(value["total_tokens"])
	if total == nil && input != nil && output != nil {
		total = int64Ptr(*input + *output)
	}
	return usageCounts{input: input, output: output, total: total, cacheRead: cached}
}

func scannerUsage(value map[string]any) usageCounts {
	input := countOf(value["inputTokens"])
	output := countOf(value["outputTokens"])
	total := countOf(value["totalTokens"])
	if total == nil && input != nil && output != nil {
		total = int64Ptr(*input + *output)
	}
	return usageCounts{input: input, output: output, total: total,
		cacheRead: countOf(value["cachedInputTokens"]), cacheWrite: countOf(value["cacheWriteTokens"])}
}

func isScannerUsage(value map[string]any) bool {
	for _, field := range []string{"inputTokens", "outputTokens", "totalTokens", "cachedInputTokens"} {
		if _, ok := value[field]; ok {
			return true
		}
	}
	return false
}

// normalizeUsage covers the three shapes this project meets: the gateway
// scanner's counts, an OpenAI envelope and an Anthropic `usage` object.
func normalizeUsage(value map[string]any, protocol string) usageCounts {
	if value == nil {
		return usageCounts{}
	}
	if isScannerUsage(value) {
		return scannerUsage(value)
	}
	if protocol == "anthropic" {
		return anthropicUsage(value)
	}
	return openAIUsage(value)
}

// --- local calendar arithmetic ---------------------------------------------

// ResolveTimeZone validates a zone name. An empty name means the machine's own
// zone, which is what the panel shows when the user never chose one.
func ResolveTimeZone(value string) (*time.Location, error) {
	if value == "" {
		return time.Local, nil
	}
	if len(value) > 64 {
		return nil, ErrInvalidTimeZone
	}
	location, err := time.LoadLocation(value)
	if err != nil {
		return nil, ErrInvalidTimeZone
	}
	return location, nil
}

func safeFloatMillis(value float64) bool {
	const maxSafeInteger = 1<<53 - 1
	return value >= -maxSafeInteger && value <= maxSafeInteger && math.Trunc(value) == value
}

// BoundaryMillis turns a boundary value into an instant. A date without a time
// names a local calendar day, and the end of a range includes that whole day; a
// timestamp is taken as the instant it names.
func BoundaryMillis(value any, zone *time.Location, edge string) (int64, bool) {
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
		return parsed, err == nil
	case string:
		if match := datePattern.FindStringSubmatch(item); match != nil {
			date, err := time.Parse("2006-01-02", item)
			if err != nil {
				return 0, false
			}
			year, month, day := date.Date()
			if edge == "end" {
				day++
			}
			return dayStartMillis(year, int(month), day, zone), true
		}
		parsed, err := time.Parse(time.RFC3339Nano, item)
		if err != nil {
			return 0, false
		}
		return parsed.UnixMilli(), true
	}
	return 0, false
}

var datePattern = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)

func dayStartMillis(year, month, day int, zone *time.Location) int64 {
	return civiltime.DayStart(year, time.Month(month), day, zone).UnixMilli()
}

func localParts(ms int64, zone *time.Location) time.Time { return time.UnixMilli(ms).In(zone) }

func localLabel(ms int64, zone *time.Location) string {
	return localParts(ms, zone).Format("2006-01-02T15:04")
}

// nextBoundary steps to the next bucket. An hour is an hour everywhere, so
// stepping in absolute time keeps a spring-forward day 23 buckets long and a
// fall-back day 25, each labelled with the local hour it really is.
func nextBoundary(ms int64, unit string, zone *time.Location) int64 {
	if unit == "hour" {
		return ms + 3600000
	}
	parts := localParts(ms, zone)
	switch unit {
	case "day":
		return dayStartMillis(parts.Year(), int(parts.Month()), parts.Day()+1, zone)
	case "week":
		return dayStartMillis(parts.Year(), int(parts.Month()), parts.Day()+7, zone)
	default:
		return dayStartMillis(parts.Year(), int(parts.Month())+1, 1, zone)
	}
}

type timeRange struct {
	preset string
	unit   string
	zone   *time.Location
	fromMS int64
	toMS   int64
}

func rangeOf(preset string, from, to any, zone *time.Location, now int64) (timeRange, error) {
	if preset == "custom" {
		fromMS, ok := BoundaryMillis(from, zone, "start")
		if !ok {
			return timeRange{}, ErrInvalidRange
		}
		toMS, ok := BoundaryMillis(to, zone, "end")
		if !ok || toMS <= fromMS {
			return timeRange{}, ErrInvalidRange
		}
		span := uint64(toMS) - uint64(fromMS)
		// The unit follows the length of the range: an hour-by-hour chart over a
		// month is unreadable, a daily chart over a day is empty.
		unit := "month"
		switch {
		case span <= 48*3600000:
			unit = "hour"
		case span <= 62*dayMillis:
			unit = "day"
		case span <= 400*dayMillis:
			unit = "week"
		}
		return timeRange{preset: "custom", unit: unit, zone: zone, fromMS: fromMS, toMS: toMS}, nil
	}
	if now < -8640000000000000 || now > 8640000000000000 {
		return timeRange{}, ErrInvalidNow
	}
	parts := localParts(now, zone)
	dayStart := dayStartMillis(parts.Year(), int(parts.Month()), parts.Day(), zone)
	dayEnd := dayStartMillis(parts.Year(), int(parts.Month()), parts.Day()+1, zone)
	if preset == "today" || preset == "" {
		return timeRange{preset: "today", unit: "hour", zone: zone, fromMS: dayStart, toMS: dayEnd}, nil
	}
	match := daysPattern.FindStringSubmatch(preset)
	if match == nil {
		return timeRange{}, ErrInvalidRangePreset
	}
	days, _ := strconv.Atoi(match[1])
	if days < 1 || days > 400 {
		return timeRange{}, ErrInvalidRangePreset
	}
	fromMS := dayStartMillis(parts.Year(), int(parts.Month()), parts.Day()-(days-1), zone)
	return timeRange{preset: preset, unit: "day", zone: zone, fromMS: fromMS, toMS: dayEnd}, nil
}

var daysPattern = regexp.MustCompile(`^(\d{1,3})d$`)

func bucketStarts(r timeRange) ([]int64, error) {
	starts := []int64{}
	cursor := r.fromMS
	for cursor < r.toMS {
		starts = append(starts, cursor)
		if len(starts) > maxBuckets {
			return nil, ErrRangeTooLarge
		}
		if r.unit == "hour" && uint64(r.toMS)-uint64(cursor) <= 3600000 {
			break
		}
		next := nextBoundary(cursor, r.unit, r.zone)
		if next <= cursor {
			return nil, ErrInvalidRange
		}
		cursor = next
	}
	return starts, nil
}

// --- query -----------------------------------------------------------------

// Filter names one dimension a query may narrow. An unknown field is refused
// even when the range happens to be empty.
var FilterFields = map[string]bool{"connectionId": true, "providerId": true, "modelId": true,
	"conversationId": true, "account": true}

// Query is one read request.
type Query struct {
	Preset   string            `json:"preset"`
	From     any               `json:"from"`
	To       any               `json:"to"`
	TimeZone string            `json:"timeZone"`
	Filters  map[string]string `json:"filters"`
	Now      *int64            `json:"now"`
	// Limit caps the detail rows. Zero means the panel's default (2000), and
	// Unlimited removes the cap entirely, which is what an export needs. The
	// legacy API expressed "no cap" as a null limit, so a negative value is
	// refused rather than silently meaning the same thing: a caller that got
	// the sign wrong would otherwise export everything by accident.
	Limit     int  `json:"limit"`
	Unlimited bool `json:"unlimited"`
}

// Bucket is one calendar slice of the range.
type Bucket struct {
	Start             string   `json:"start"`
	End               string   `json:"end"`
	LocalStart        string   `json:"localStart"`
	UTCOffsetMinutes  int      `json:"utcOffsetMinutes"`
	Requests          int      `json:"requests"`
	RequestsWithUsage int      `json:"requestsWithUsage"`
	Errors            int      `json:"errors"`
	InputTokens       *int64   `json:"inputTokens"`
	OutputTokens      *int64   `json:"outputTokens"`
	TotalTokens       *int64   `json:"totalTokens"`
	CacheReadTokens   *int64   `json:"cacheReadTokens"`
	CacheWriteTokens  *int64   `json:"cacheWriteTokens"`
	EstimatedCost     *float64 `json:"estimatedCost"`
}

// Summary aggregates the filtered set.
type Summary struct {
	Requests                     int            `json:"requests"`
	RequestsWithUsage            int            `json:"requestsWithUsage"`
	Errors                       int            `json:"errors"`
	ByStatus                     map[string]int `json:"byStatus"`
	InputTokens                  *int64         `json:"inputTokens"`
	OutputTokens                 *int64         `json:"outputTokens"`
	TotalTokens                  *int64         `json:"totalTokens"`
	CacheReadTokens              *int64         `json:"cacheReadTokens"`
	CacheWriteTokens             *int64         `json:"cacheWriteTokens"`
	EstimatedCost                *float64       `json:"estimatedCost"`
	PriceSources                 []string       `json:"priceSources"`
	AverageLatencyMS             *int64         `json:"averageLatencyMs"`
	AverageFirstByteMS           *int64         `json:"averageFirstByteMs"`
	AverageOutputTokensPerSecond *float64       `json:"averageOutputTokensPerSecond"`
	SpeedSamples                 int            `json:"speedSamples"`
	DataSources                  map[string]int `json:"dataSources"`
}

// ModelSpeed summarises real-world observed generation speed and TTFT for one model.
type ModelSpeed struct {
	AverageOutputTokensPerSecond *float64 `json:"averageOutputTokensPerSecond"`
	AverageFirstByteMS           *int64   `json:"averageFirstByteMs"`
	Samples                      int      `json:"samples"`
	FirstByteSamples             int      `json:"firstByteSamples"`
}

// Option is one filter candidate.
type Option struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// ModelOption is a model candidate that also names its Kimi-facing aliases.
type ModelOption struct {
	Value   string   `json:"value"`
	Count   int      `json:"count"`
	Aliases []string `json:"aliases"`
}

// Filters lists what the current range contains, before the filter is applied,
// so a filter can always be widened again.
type Filters struct {
	Connections   []Option      `json:"connections"`
	Providers     []Option      `json:"providers"`
	Models        []ModelOption `json:"models"`
	Conversations []Option      `json:"conversations"`
	Accounts      []Option      `json:"accounts"`
}

// Coverage says what this history can and cannot account for.
type Coverage struct {
	Scope           string         `json:"scope"`
	Sources         []string       `json:"sources"`
	RecordingSince  *string        `json:"recordingSince"`
	LastRecordAt    *string        `json:"lastRecordAt"`
	RecordsInLedger int            `json:"recordsInLedger"`
	RecordsInRange  int            `json:"recordsInRange"`
	Pricing         string         `json:"pricing"`
	PriceSources    []string       `json:"priceSources"`
	Retention       map[string]int `json:"retention"`
	State           string         `json:"state"`
	SkippedLines    int            `json:"skippedLines"`
}

// RangeInfo is the resolved range.
type RangeInfo struct {
	Preset      string `json:"preset"`
	Unit        string `json:"unit"`
	TimeZone    string `json:"timeZone"`
	From        string `json:"from"`
	To          string `json:"to"`
	BucketCount int    `json:"bucketCount"`
}

// QueryResult is the whole panel payload for one read.
type QueryResult struct {
	SchemaVersion    int              `json:"schemaVersion"`
	Range            RangeInfo        `json:"range"`
	Summary          Summary          `json:"summary"`
	Buckets          []Bucket         `json:"buckets"`
	Records          []map[string]any `json:"records"`
	RecordsTotal     int              `json:"recordsTotal"`
	RecordsTruncated bool             `json:"recordsTruncated"`
	Filters          Filters          `json:"filters"`
	Coverage         Coverage         `json:"coverage"`
}

func isoOf(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

// Query reads one range. One filtered set feeds the summary, the buckets and
// the detail rows, so a filter or a date change can never leave the three
// showing different data.
func (l *Ledger) Query(q Query) (QueryResult, error) {
	zone, err := ResolveTimeZone(q.TimeZone)
	if err != nil {
		return QueryResult{}, err
	}
	now := l.now()
	if q.Now != nil {
		now = *q.Now
	}
	limit := q.Limit
	if limit == 0 {
		limit = 2000
	}
	if limit < 1 {
		return QueryResult{}, ErrInvalidLimit
	}
	unlimited := q.Unlimited
	accepted, err := filterOf(q.Filters)
	if err != nil {
		return QueryResult{}, err
	}
	preset := q.Preset
	if preset == "" {
		preset = "today"
	}
	rng, err := rangeOf(preset, q.From, q.To, zone, now)
	if err != nil {
		return QueryResult{}, err
	}
	starts, err := bucketStarts(rng)
	if err != nil {
		return QueryResult{}, err
	}
	if len(starts) == 0 {
		return QueryResult{}, ErrInvalidRange
	}
	buckets := make([]Bucket, len(starts))
	bucketTotals := make([]totals, len(starts))
	for i, start := range starts {
		end := rng.toMS
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		buckets[i] = emptyBucket(start, end, zone)
	}
	options := queryOptions{connections: map[string]int{}, providers: map[string]int{}, conversations: map[string]int{}, accounts: map[string]int{}, models: map[string]*modelTally{}}
	summary := newSummary()
	l.mu.RLock()
	first, last := l.sinceIndex(rng.fromMS), l.sinceIndex(rng.toMS)
	// Retain only the newest requested rows while aggregating in time order.
	capacity := last - first
	if !unlimited {
		capacity = min(capacity, limit)
	}
	matched := make([]*Record, capacity)
	count, cursor := 0, 0
	for _, record := range l.records[first:last] {
		options.add(record)
		if !matches(record, accepted) {
			continue
		}
		for cursor+1 < len(starts) && record.AtMillis() >= starts[cursor+1] {
			cursor++
		}
		bucketTotals[cursor].add(record)
		summary.add(record)
		matched[count%capacity] = record
		count++
	}
	rows := make([]map[string]any, 0, min(count, capacity))
	for i := count - 1; i >= max(0, count-capacity); i-- {
		rows = append(rows, matched[i%capacity].Public())
	}
	coverage := l.coverageLocked(last - first)
	l.mu.RUnlock()
	for i := range buckets {
		bucketTotals[i].apply(&buckets[i])
	}
	return QueryResult{SchemaVersion: SchemaVersion,
		Range: RangeInfo{Preset: rng.preset, Unit: rng.unit, TimeZone: zone.String(),
			From: isoOf(rng.fromMS), To: isoOf(rng.toMS), BucketCount: len(buckets)},
		Summary: summary.result(), Buckets: buckets, Records: rows,
		RecordsTotal: count, RecordsTruncated: count > capacity, Filters: options.result(), Coverage: coverage}, nil
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func filterOf(filters map[string]string) (map[string]string, error) {
	accepted := map[string]string{}
	for field, value := range filters {
		if value == "" {
			continue
		}
		if !FilterFields[field] {
			return nil, ErrInvalidFilter
		}
		if len(value) > maxIdentifier {
			return nil, ErrInvalidFilter
		}
		accepted[field] = value
	}
	return accepted, nil
}

func matches(record *Record, filters map[string]string) bool {
	for field, value := range filters {
		if field == "modelId" {
			if deref(record.ModelID) != value && deref(record.ModelAlias) != value {
				return false
			}
			continue
		}
		if deref(record.fieldPtr(field)) != value {
			return false
		}
	}
	return true
}

func (r *Record) fieldPtr(name string) *string {
	switch name {
	case "connectionId":
		return r.ConnectionID
	case "providerId":
		return r.ProviderID
	case "conversationId":
		return r.ConversationID
	case "account":
		return r.Account
	}
	return nil
}

func emptyBucket(start, end int64, zone *time.Location) Bucket {
	_, seconds := time.UnixMilli(start).In(zone).Zone()
	offset := int64(seconds) / 60
	return Bucket{Start: isoOf(start), End: isoOf(end), LocalStart: localLabel(start, zone),
		UTCOffsetMinutes: int(offset)}
}

type amount[T int64 | float64] struct {
	value T
	known bool
}

func (a *amount[T]) add(value *T) {
	if value != nil {
		a.value += *value
		a.known = true
	}
}

func (a amount[T]) pointer() *T {
	if !a.known {
		return nil
	}
	return &a.value
}

type totals struct {
	input, output, total, read, write amount[int64]
	cost                              amount[float64]
	requests, withUsage, errors       int
}

func (t *totals) add(record *Record) {
	t.requests++
	if record.DataSource == "upstream_usage" {
		t.withUsage++
	}
	if record.Status == "failed" || record.Status == "cancelled" {
		t.errors++
	}
	t.input.add(record.InputTokens)
	t.output.add(record.OutputTokens)
	t.total.add(record.TotalTokens)
	t.read.add(record.CacheReadTokens)
	t.write.add(record.CacheWriteTokens)
	t.cost.add(record.EstimatedCost)
}

func (t totals) apply(bucket *Bucket) {
	bucket.Requests, bucket.RequestsWithUsage, bucket.Errors = t.requests, t.withUsage, t.errors
	bucket.InputTokens, bucket.OutputTokens, bucket.TotalTokens = t.input.pointer(), t.output.pointer(), t.total.pointer()
	bucket.CacheReadTokens, bucket.CacheWriteTokens = t.read.pointer(), t.write.pointer()
	if !math.IsInf(t.cost.value, 0) {
		bucket.EstimatedCost = t.cost.pointer()
	}
}

type summaryTotals struct {
	totals
	summary                      Summary
	latency, latencySamples      int64
	firstByte, firstByteSamples  int64
	speedTokens, speedDurationMS int64
	speedSamples                 int
	priceSources                 map[string]bool
}

func newSummary() summaryTotals {
	summary := Summary{ByStatus: map[string]int{}, DataSources: map[string]int{"upstream_usage": 0, "request_only": 0}}
	for _, status := range statuses {
		summary.ByStatus[status] = 0
	}
	return summaryTotals{summary: summary, priceSources: make(map[string]bool)}
}

func (s *summaryTotals) add(record *Record) {
	s.totals.add(record)
	s.summary.ByStatus[record.Status]++
	s.summary.DataSources[record.DataSource]++
	if record.LatencyMS != nil {
		s.latency += *record.LatencyMS
		s.latencySamples++
	}
	if record.FirstByteMS != nil {
		s.firstByte += *record.FirstByteMS
		s.firstByteSamples++
	}
	if tokens, durationMS, ok := outputSpeedParts(record); ok {
		s.speedTokens += tokens
		s.speedDurationMS += durationMS
		s.speedSamples++
	}
	if record.EstimatedCost != nil && record.PriceSource != nil {
		s.priceSources[*record.PriceSource] = true
	}
}

func (s *summaryTotals) result() Summary {
	result := s.summary
	result.Requests, result.RequestsWithUsage, result.Errors = s.requests, s.withUsage, s.errors
	result.InputTokens, result.OutputTokens, result.TotalTokens = s.input.pointer(), s.output.pointer(), s.total.pointer()
	result.CacheReadTokens, result.CacheWriteTokens = s.read.pointer(), s.write.pointer()
	if s.latencySamples > 0 {
		result.AverageLatencyMS = int64Ptr(s.latency / s.latencySamples)
	}
	if s.firstByteSamples > 0 {
		result.AverageFirstByteMS = int64Ptr(s.firstByte / s.firstByteSamples)
	}
	if s.speedSamples > 0 && s.speedDurationMS > 0 {
		speed := roundTenths(float64(s.speedTokens) * 1000.0 / float64(s.speedDurationMS))
		result.AverageOutputTokensPerSecond = &speed
		result.SpeedSamples = s.speedSamples
	}
	result.PriceSources = sortedKeys(s.priceSources)
	if s.cost.known && len(s.priceSources) <= 1 && !math.IsInf(s.cost.value, 0) {
		rounded := s.cost.value
		if rounded < (1<<53)/1e6 {
			rounded = math.Round(rounded*1e6) / 1e6
		}
		result.EstimatedCost = &rounded
	}
	return result
}

func outputSpeedParts(record *Record) (int64, int64, bool) {
	if record == nil || record.Status != "completed" {
		return 0, 0, false
	}
	if record.OutputTokens == nil || *record.OutputTokens <= 0 || record.LatencyMS == nil || *record.LatencyMS <= 0 {
		return 0, 0, false
	}
	durationMS := *record.LatencyMS
	if record.FirstByteMS != nil && *record.FirstByteMS >= 0 && *record.FirstByteMS < durationMS {
		// Subtract TTFT only when decode spans a real streaming window; non-streaming
		// JSON responses finish transferring in milliseconds right after headers.
		if decodeMS := durationMS - *record.FirstByteMS; decodeMS >= 100 {
			durationMS = decodeMS
		}
	}
	return *record.OutputTokens, durationMS, true
}

// RecordOutputSpeed returns one completed request's observed output rate in tokens/sec.
func RecordOutputSpeed(record *Record) *float64 {
	tokens, durationMS, ok := outputSpeedParts(record)
	if !ok || durationMS <= 0 {
		return nil
	}
	value := roundTenths(float64(tokens) * 1000.0 / float64(durationMS))
	return &value
}

func roundTenths(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return math.Round(value*10) / 10
}

type speedBucket struct {
	tokens           int64
	durationMS       int64
	samples          int
	firstByteMS      int64
	firstByteSamples int
}

// ModelSpeeds returns generation-cached per-model real-world speed statistics,
// keyed by both upstream model ID and local model alias when distinct.
func (l *Ledger) ModelSpeeds() map[string]ModelSpeed {
	gen := l.Generation()
	l.speedMu.Lock()
	if l.speedCacheValid && l.speedGen == gen {
		out := cloneModelSpeeds(l.speedCache)
		l.speedMu.Unlock()
		return out
	}
	l.speedMu.Unlock()

	buckets := map[string]*speedBucket{}
	addTo := func(key string, tokens, durationMS int64, hasSpeed bool, firstByte *int64) {
		if key == "" {
			return
		}
		b := buckets[key]
		if b == nil {
			b = &speedBucket{}
			buckets[key] = b
		}
		if hasSpeed {
			b.tokens += tokens
			b.durationMS += durationMS
			b.samples++
		}
		if firstByte != nil {
			b.firstByteMS += *firstByte
			b.firstByteSamples++
		}
	}

	l.mu.RLock()
	computedGen := l.generation
	for _, record := range l.records {
		if record.Status != "completed" {
			continue
		}
		tokens, durationMS, hasSpeed := outputSpeedParts(record)
		if !hasSpeed && record.FirstByteMS == nil {
			continue
		}
		modelID := deref(record.ModelID)
		modelAlias := deref(record.ModelAlias)
		if modelID != "" {
			addTo(modelID, tokens, durationMS, hasSpeed, record.FirstByteMS)
		}
		if modelAlias != "" && modelAlias != modelID {
			addTo(modelAlias, tokens, durationMS, hasSpeed, record.FirstByteMS)
		}
	}
	l.mu.RUnlock()

	computed := make(map[string]ModelSpeed, len(buckets))
	for key, b := range buckets {
		item := ModelSpeed{Samples: b.samples, FirstByteSamples: b.firstByteSamples}
		if b.samples > 0 && b.durationMS > 0 {
			speed := roundTenths(float64(b.tokens) * 1000.0 / float64(b.durationMS))
			item.AverageOutputTokensPerSecond = &speed
		}
		if b.firstByteSamples > 0 {
			avg := b.firstByteMS / int64(b.firstByteSamples)
			item.AverageFirstByteMS = &avg
		}
		computed[key] = item
	}

	l.speedMu.Lock()
	if !l.speedCacheValid || computedGen >= l.speedGen {
		l.speedGen = computedGen
		l.speedCache = computed
		l.speedCacheValid = true
	}
	out := cloneModelSpeeds(computed)
	l.speedMu.Unlock()
	return out
}

func cloneModelSpeeds(src map[string]ModelSpeed) map[string]ModelSpeed {
	out := make(map[string]ModelSpeed, len(src))
	for key, item := range src {
		out[key] = ModelSpeed{
			AverageOutputTokensPerSecond: copyPointer(item.AverageOutputTokensPerSecond),
			AverageFirstByteMS:           copyPointer(item.AverageFirstByteMS),
			Samples:                      item.Samples,
			FirstByteSamples:             item.FirstByteSamples,
		}
	}
	return out
}

// ConversationTotal aggregates token volume, request count, and estimated cost
// observed for one conversation key/ID in the ledger.
type ConversationTotal struct {
	TotalTokens   int64   `json:"totalTokens"`
	RequestCount  int     `json:"requestCount"`
	EstimatedCost float64 `json:"estimatedCost"`
	PriceSource   string  `json:"-"`
	MixedPrices   bool    `json:"-"`
}

func (t *ConversationTotal) Add(other ConversationTotal) {
	t.TotalTokens += other.TotalTokens
	t.RequestCount += other.RequestCount
	if t.MixedPrices || other.MixedPrices || (t.EstimatedCost > 0 && other.EstimatedCost > 0 && t.PriceSource != other.PriceSource) {
		t.MixedPrices, t.PriceSource, t.EstimatedCost = true, "", 0
		return
	}
	if other.EstimatedCost > 0 {
		t.PriceSource = other.PriceSource
		t.EstimatedCost += other.EstimatedCost
	}
}

// ConversationTotals returns generation-cached per-conversation usage totals.
func (l *Ledger) ConversationTotals() map[string]ConversationTotal {
	gen := l.Generation()
	l.convTotalMu.Lock()
	if l.convTotalValid && l.convTotalGen == gen {
		out := make(map[string]ConversationTotal, len(l.convTotalCache))
		for k, v := range l.convTotalCache {
			out[k] = v
		}
		l.convTotalMu.Unlock()
		return out
	}
	l.convTotalMu.Unlock()

	computed := map[string]ConversationTotal{}
	l.mu.RLock()
	computedGen := l.generation
	for _, record := range l.records {
		convID := deref(record.ConversationID)
		if convID == "" {
			continue
		}
		item := computed[convID]
		item.RequestCount++
		if record.TotalTokens != nil && *record.TotalTokens > 0 {
			item.TotalTokens += *record.TotalTokens
		} else {
			var sum int64
			if record.InputTokens != nil && *record.InputTokens > 0 {
				sum += *record.InputTokens
			}
			if record.OutputTokens != nil && *record.OutputTokens > 0 {
				sum += *record.OutputTokens
			}
			item.TotalTokens += sum
		}
		if record.EstimatedCost != nil && *record.EstimatedCost > 0 {
			item.Add(ConversationTotal{EstimatedCost: *record.EstimatedCost, PriceSource: deref(record.PriceSource)})
		}
		computed[convID] = item
	}
	l.mu.RUnlock()

	l.convTotalMu.Lock()
	if !l.convTotalValid || computedGen >= l.convTotalGen {
		l.convTotalGen = computedGen
		l.convTotalCache = computed
		l.convTotalValid = true
	}
	out := make(map[string]ConversationTotal, len(computed))
	for k, v := range computed {
		out[k] = v
	}
	l.convTotalMu.Unlock()
	return out
}

type modelTally struct {
	count   int
	aliases map[string]bool
}

type queryOptions struct {
	connections, providers, conversations, accounts map[string]int
	models                                          map[string]*modelTally
}

func addOption(counts map[string]int, value *string) {
	if key := deref(value); key != "" {
		counts[key]++
	}
}

func (o *queryOptions) add(record *Record) {
	addOption(o.connections, record.ConnectionID)
	addOption(o.providers, record.ProviderID)
	addOption(o.conversations, record.ConversationID)
	addOption(o.accounts, record.Account)
	value, alias := deref(record.ModelID), deref(record.ModelAlias)
	if value == "" {
		value = alias
	}
	if value == "" {
		return
	}
	current := o.models[value]
	if current == nil {
		current = &modelTally{}
		o.models[value] = current
	}
	current.count++
	if alias != "" && alias != value {
		if current.aliases == nil {
			current.aliases = make(map[string]bool)
		}
		current.aliases[alias] = true
	}
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (o *queryOptions) result() Filters {
	models := make([]ModelOption, 0, len(o.models))
	for value, model := range o.models {
		models = append(models, ModelOption{Value: value, Count: model.count, Aliases: sortedKeys(model.aliases)})
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].Count != models[j].Count {
			return models[i].Count > models[j].Count
		}
		return models[i].Value < models[j].Value
	})
	return Filters{Connections: optionList(o.connections), Providers: optionList(o.providers), Models: models,
		Conversations: optionList(o.conversations), Accounts: optionList(o.accounts)}
}

func optionList(counts map[string]int) []Option {
	options := make([]Option, 0, len(counts))
	for value, count := range counts {
		options = append(options, Option{Value: value, Count: count})
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].Count != options[j].Count {
			return options[i].Count > options[j].Count
		}
		return options[i].Value < options[j].Value
	})
	return options
}

func (l *Ledger) coverageLocked(recordsInRange int) Coverage {
	cov := Coverage{Scope: "gateway_observed", Sources: sortedKeys(l.sourceCounts), PriceSources: sortedKeys(l.priceSourceCounts),
		RecordsInLedger: len(l.records), RecordsInRange: recordsInRange,
		Retention: map[string]int{"maxRecords": l.maxRecords, "maxAgeDays": l.maxAgeDays},
		State:     l.stateLocked(), SkippedLines: l.skippedLines}
	if len(l.records) > 0 {
		first, last := l.records[0].At, l.records[len(l.records)-1].At
		cov.RecordingSince, cov.LastRecordAt = &first, &last
	}
	switch len(cov.PriceSources) {
	case 0:
		cov.Pricing = "not_provided"
	case 1:
		cov.Pricing = "estimated"
	default:
		cov.Pricing = "mixed_price_sources"
	}
	return cov
}

// ExportJSON is the same redacted record set the query returns: no key, no
// prompt and no response body ever entered it.
func (l *Ledger) ExportJSON(q Query) ([]byte, error) {
	if q.Preset == "" {
		q.Preset = "90d"
	}
	q.Unlimited = true
	result, err := l.Query(q)
	if err != nil {
		return nil, err
	}
	exported := map[string]any{"schemaVersion": SchemaVersion,
		"exportedAt": isoOf(l.now()), "range": result.Range, "summary": result.Summary,
		"coverage": result.Coverage, "records": result.Records}
	return json.Marshal(exported)
}

func int64Ptr(value int64) *int64 { return &value }
