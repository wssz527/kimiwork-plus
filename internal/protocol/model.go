package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Error codes this package reports. They are the bare identifiers the legacy
// gateway used, because callers switch on them and the panel shows them.
var (
	ErrInvalidModels             = errors.New("invalid_models")
	ErrProtocolConflict          = errors.New("protocol_conflict")
	ErrContextWindowExceedsLimit = errors.New("context_window_exceeds_limit")
	ErrInvalidProtocol           = errors.New("invalid_protocol")
	ErrInvalidRequest            = errors.New("invalid_request")
	ErrInvalidInput              = errors.New("invalid_input")
	ErrInvalidMessages           = errors.New("invalid_messages")
	ErrInvalidThinkingBudget     = errors.New("invalid_thinking_budget")
	ErrThinkingToolRoundtrip     = errors.New("anthropic_thinking_tool_roundtrip_unsupported")
	ErrInvalidBaseURL            = errors.New("invalid_base_url")
	ErrInvalidAPIKey             = errors.New("invalid_api_key")
	ErrInvalidConnection         = errors.New("invalid_connection")
	ErrInvalidConnectionID       = errors.New("invalid_connection_id")
	ErrConnectionUnavailable     = errors.New("connection_unavailable")
	ErrCatalogUnavailable        = errors.New("catalog_unavailable")
	ErrInvalidUpstreamResponse   = errors.New("invalid_upstream_response")
	ErrInvalidUpstreamProtocol   = errors.New("invalid_upstream_protocol")
)

const (
	ProtocolChat      = "chat"
	ProtocolResponses = "responses"
	// ProtocolAnthropic is an upstream wire format, never a Kimi-facing route.
	ProtocolAnthropic = "anthropic"
	// ProtocolOpenAI explicitly selects the native OpenAI upstream wire format on
	// a failover standby whose primary row uses another upstream wire.
	ProtocolOpenAI = "openai"

	maxTextChars = 2048
	maxSafeInt   = 1<<53 - 1
	// maxFailoverCandidates bounds one model's standby list. Failover is a
	// hand-configured fallback, not a pool: a long list would turn one request
	// into many upstream attempts.
	maxFailoverCandidates = 8
)

// MetadataSource records where a model row's capabilities came from. A field
// the upstream never stated stays absent instead of becoming a guess.
type MetadataSource struct {
	Kind      string  `json:"kind"`
	URL       *string `json:"url,omitempty"`
	CheckedAt *string `json:"checkedAt,omitempty"`
}

// Model is one catalog row, in the field order the legacy JSON used. Pointers
// distinguish "absent" from "false"/"0"/"[]": an empty modality list is a real
// value that must survive a round trip.
type Model struct {
	ID               string          `json:"id"`
	Protocol         string          `json:"protocol"`
	ContextWindow    int64           `json:"contextWindow"`
	ContextLimit     *int64          `json:"contextLimit,omitempty"`
	MetadataSource   *MetadataSource `json:"metadataSource,omitempty"`
	ConnectionID     *string         `json:"connectionId,omitempty"`
	UpstreamModelID  *string         `json:"upstreamModelId,omitempty"`
	UpstreamProtocol *string         `json:"upstreamProtocol,omitempty"`
	Name             *string         `json:"name,omitempty"`
	MaxOutputTokens  *int64          `json:"maxOutputTokens,omitempty"`
	Tools            *bool           `json:"tools,omitempty"`
	Reasoning        *bool           `json:"reasoning,omitempty"`
	InputModalities  *[]string       `json:"inputModalities,omitempty"`
	ReasoningEfforts *[]string       `json:"reasoningEfforts,omitempty"`
	DefaultEffort    *string         `json:"defaultEffort,omitempty"`
	// Failover lists the standby connections this model may be served from when
	// the primary one cannot answer. Absent means the model has exactly one
	// upstream, which is the behaviour every earlier release had.
	Failover []ModelFailover `json:"failover,omitempty"`
	// Pricing is the user's own cost table for this model, in the budget
	// currency. A model without it has no cost and therefore cannot be limited.
	Pricing *ModelPrice `json:"pricing,omitempty"`
}

// ModelFailover is one explicitly configured standby connection. Only fields
// the row itself does not already state are repeated here, so a standby on the
// same upstream model needs one identifier and nothing else.
type ModelFailover struct {
	ConnectionID     string  `json:"connectionId"`
	UpstreamModelID  *string `json:"upstreamModelId,omitempty"`
	UpstreamProtocol *string `json:"upstreamProtocol,omitempty"`
}

// IsAnthropic reports whether this row is served from a Messages upstream.
func (m Model) IsAnthropic() bool {
	return m.UpstreamProtocol != nil && *m.UpstreamProtocol == ProtocolAnthropic
}

// UpstreamID is the model identifier the upstream receives.
func (m Model) UpstreamID() string {
	if m.UpstreamModelID != nil && *m.UpstreamModelID != "" {
		return *m.UpstreamModelID
	}
	return m.ID
}

// Candidate is one upstream a request for this model may be sent to: a
// connection, the model name that connection knows, and the wire it speaks.
type Candidate struct {
	ConnectionID *string
	UpstreamID   string
	// UpstreamProtocol overrides the row's own upstream wire for this attempt:
	// a Messages upstream, or a Chat/Responses standby that differs from the
	// primary. Nil means the row's protocol decides.
	UpstreamProtocol *string
	// Standby is true for every candidate except the primary one, which is what
	// the failure report uses to say a retry happened.
	Standby bool
}

// Candidates is the ordered attempt list: the primary connection first, then
// each configured standby exactly once. A model with no `failover` returns one
// candidate, so the caller has a single code path.
func (m Model) Candidates() []Candidate {
	primary := Candidate{ConnectionID: m.ConnectionID, UpstreamID: m.UpstreamID(),
		UpstreamProtocol: m.UpstreamProtocol}
	out := []Candidate{primary}
	seen := map[string]bool{m.candidateKey(primary): true}
	for _, standby := range m.Failover {
		connectionID := standby.ConnectionID
		candidate := Candidate{ConnectionID: &connectionID, UpstreamID: m.UpstreamID(),
			UpstreamProtocol: m.UpstreamProtocol, Standby: true}
		if standby.UpstreamModelID != nil && *standby.UpstreamModelID != "" {
			candidate.UpstreamID = *standby.UpstreamModelID
		}
		if standby.UpstreamProtocol != nil {
			value := *standby.UpstreamProtocol
			switch value {
			case ProtocolOpenAI:
				candidate.UpstreamProtocol = nil
			case ProtocolChat, ProtocolResponses, ProtocolAnthropic:
				candidate.UpstreamProtocol = &value
			}
		}
		key := m.candidateKey(candidate)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, candidate)
	}
	return out
}

func (m Model) candidateKey(candidate Candidate) string {
	connection := ""
	if candidate.ConnectionID != nil {
		connection = *candidate.ConnectionID
	}
	protocol := ""
	if candidate.UpstreamProtocol != nil {
		protocol = *candidate.UpstreamProtocol
	}
	return connection + "\x00" + candidate.UpstreamID + "\x00" + protocol
}

// UTF16Len is the JavaScript string length (UTF-16 code units), which is what the
// legacy bounds were written against.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 {
			return true
		}
	}
	return false
}

// textOf mirrors the legacy `text()` guard: a bounded, control-free string or
// the empty string. It never trims, because trimming would silently change an
// identifier the user chose.
func textOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	if UTF16Len(s) > maxTextChars || hasControl(s) {
		return ""
	}
	return s
}

func parseStrictJSONInt64(raw []byte) (int64, bool) {
	raw = bytes.Trim(raw, " \t\r\n")
	if len(raw) == 0 || (raw[0] != '-' && (raw[0] < '0' || raw[0] > '9')) || !json.Valid(raw) {
		return 0, false
	}
	if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return n, n >= -maxSafeInt && n <= maxSafeInt
	}
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || n < -maxSafeInt || n > maxSafeInt || n != math.Trunc(n) {
		return 0, false
	}
	return int64(n), true
}

func present(raw json.RawMessage) bool { return len(raw) > 0 }

func rawString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func rawObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return nil, false
	}
	return out, true
}

func dedupe(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// ModelFamily decides which Kimi endpoint a model name routes to. Kimi reads
// this from the name itself, so a row that contradicts it is refused rather
// than quietly served from the wrong API.
func ModelFamily(id string) string {
	last := id
	if at := strings.LastIndex(id, "/"); at >= 0 {
		last = id[at+1:]
	}
	if strings.HasPrefix(strings.ToLower(last), "kimi-") {
		return ProtocolChat
	}
	return ProtocolResponses
}

// kimiCompatibleModelPrefix makes a generated id satisfy both rules Kimi's own
// model menu applies: the final segment must start with `kimi-` to be a Chat
// model, and with `kimi-k3` to be offered as a K3-compatible target.
const kimiCompatibleModelPrefix = "kimi-k3-kwp-"

// KimiCompatibleModelID derives the id Kimi's own model menu may use for a saved
// Chat model when the K3 compatibility opt-in is on. It is a pure function of
// the saved logical id, so it stays stable across restarts and machines and
// survives nested ids, provider prefixes and the 2048-character id bound: the
// digest fixes the length at 76 characters whatever the input.
func KimiCompatibleModelID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return kimiCompatibleModelPrefix + hex.EncodeToString(sum[:])
}

// IsKimiCompatibleModelID reports whether id is the generated form above: the
// menu-facing alias of a saved model, not a name anyone chose.
func IsKimiCompatibleModelID(id string) bool {
	if !strings.HasPrefix(id, kimiCompatibleModelPrefix) {
		return false
	}
	digest := id[len(kimiCompatibleModelPrefix):]
	if len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil && strings.ToLower(id) == id
}

// ValidateModelsAny accepts rows that already went through a JSON decode.
func ValidateModelsAny(rows []any) ([]Model, error) {
	out := make([]Model, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, value := range rows {
		row, ok := asModelObject(value)
		if !ok || !plainModelJSON(value, 0) {
			b, err := json.Marshal(value)
			if err != nil {
				return nil, ErrInvalidModels
			}
			row, ok = decodeModelObject(b)
			if !ok {
				return nil, ErrInvalidModels
			}
		}
		model, err := validateModelRow(row, seen)
		if err != nil {
			return nil, err
		}
		out = append(out, model)
	}
	return out, nil
}

var modelObjectType = reflect.TypeFor[map[string]any]()

func asModelObject(value any) (map[string]any, bool) {
	if row, ok := value.(map[string]any); ok {
		return row, row != nil
	}
	reflected := reflect.ValueOf(value)
	if reflected.IsValid() && reflected.Kind() == reflect.Map && reflected.Type().ConvertibleTo(modelObjectType) {
		row := reflected.Convert(modelObjectType).Interface().(map[string]any)
		return row, row != nil
	}
	return nil, false
}

// The ordinary configuration path already holds decoded JSON. Values with
// their own JSON encoding still use that encoding, as do non-JSON Go types.
func plainModelJSON(value any, depth int) bool {
	if depth > 64 {
		return false
	}
	if _, custom := value.(json.Marshaler); custom {
		return false
	}
	switch item := value.(type) {
	case nil, bool, int, int64:
		return true
	case string:
		return utf8.ValidString(item)
	case float64:
		return !math.IsInf(item, 0) && !math.IsNaN(item)
	case []string:
		for _, text := range item {
			if !utf8.ValidString(text) {
				return false
			}
		}
		return true
	case []any:
		for _, entry := range item {
			if !plainModelJSON(entry, depth+1) {
				return false
			}
		}
		return true
	}
	row, ok := asModelObject(value)
	if !ok {
		return false
	}
	for key, entry := range row {
		if !utf8.ValidString(key) || !plainModelJSON(entry, depth+1) {
			return false
		}
	}
	return true
}

func decodeModelObject(raw []byte) (map[string]any, bool) {
	var row map[string]any
	if !json.Valid(raw) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&row)
	return row, err == nil && row != nil
}

func modelText(value any) string {
	text, _ := value.(string)
	if UTF16Len(text) > maxTextChars || hasControl(text) {
		return ""
	}
	return strings.ToValidUTF8(text, "\uFFFD")
}

func modelCount(value any) (int64, bool) {
	if raw, ok := value.(json.Number); ok {
		count, ok := parseStrictJSONInt64([]byte(raw))
		return count, ok && count > 0
	}
	n, ok := numberOf(value)
	if !ok || n <= 0 || n > maxSafeInt || n != math.Trunc(n) {
		return 0, false
	}
	return int64(n), true
}

func modelStrings(value any) ([]string, bool) {
	switch rows := value.(type) {
	case nil:
		return []string{}, true
	case []string:
		return append([]string{}, rows...), true
	case []any:
		out := make([]string, 0, len(rows))
		for _, item := range rows {
			text, ok := item.(string)
			if !ok && item != nil {
				return nil, false
			}
			out = append(out, text)
		}
		return out, true
	}
	return nil, false
}

var metadataFields = map[string]bool{"kind": true, "url": true, "checkedAt": true}
var metadataKinds = map[string]bool{"preset": true, "discovery": true, "manual": true}

var connectionIDPattern = func(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case i > 0 && (r == '.' || r == '_' || r == '-'):
		default:
			return false
		}
	}
	return true
}

// checkedAtPattern is `^\d{4}-\d{2}-\d{2}(?:T[\d:.]+Z?)?$`.
func checkedAtPattern(s string) bool {
	if len(s) < 10 {
		return false
	}
	digits := func(v string) bool {
		for _, r := range v {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	if !digits(s[0:4]) || s[4] != '-' || !digits(s[5:7]) || s[7] != '-' || !digits(s[8:10]) {
		return false
	}
	rest := s[10:]
	if rest == "" {
		return true
	}
	if rest[0] != 'T' {
		return false
	}
	rest = rest[1:]
	if strings.HasSuffix(rest, "Z") {
		rest = rest[:len(rest)-1]
	}
	if rest == "" {
		return false
	}
	for _, r := range rest {
		if !(r >= '0' && r <= '9') && r != ':' && r != '.' {
			return false
		}
	}
	return true
}

// ValidateModels normalises a catalog. Every row is checked before any is
// returned, and the result is a copy so a caller cannot mutate its input.
func ValidateModels(rows []json.RawMessage) ([]Model, error) {
	out := make([]Model, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, raw := range rows {
		row, ok := decodeModelObject(raw)
		if !ok {
			return nil, ErrInvalidModels
		}
		model, err := validateModelRow(row, seen)
		if err != nil {
			return nil, err
		}
		out = append(out, model)
	}
	return out, nil
}

func validateModelRow(row map[string]any, seen map[string]struct{}) (Model, error) {
	id := modelText(row["id"])
	if id == "" {
		return Model{}, ErrInvalidModels
	}
	if _, dup := seen[id]; dup {
		return Model{}, ErrInvalidModels
	}
	seen[id] = struct{}{}
	protocol, ok := row["protocol"].(string)
	if !ok || (protocol != ProtocolChat && protocol != ProtocolResponses) {
		return Model{}, ErrInvalidModels
	}
	if ModelFamily(id) != protocol {
		return Model{}, ErrProtocolConflict
	}
	window, ok := modelCount(row["contextWindow"])
	if !ok {
		return Model{}, ErrInvalidModels
	}
	model := Model{ID: id, Protocol: protocol, ContextWindow: window}

	if _, exists := row["maxOutputTokens"]; exists {
		v, ok := modelCount(row["maxOutputTokens"])
		if !ok {
			return Model{}, ErrInvalidModels
		}
		model.MaxOutputTokens = &v
	}
	if _, exists := row["tools"]; exists {
		v, ok := row["tools"].(bool)
		if !ok && row["tools"] != nil {
			return Model{}, ErrInvalidModels
		}
		model.Tools = &v
	}
	if _, exists := row["reasoning"]; exists {
		v, ok := row["reasoning"].(bool)
		if !ok && row["reasoning"] != nil {
			return Model{}, ErrInvalidModels
		}
		model.Reasoning = &v
	}
	if _, exists := row["inputModalities"]; exists {
		values, ok := modelStrings(row["inputModalities"])
		if !ok {
			return Model{}, ErrInvalidModels
		}
		for _, value := range values {
			if value != "text" && value != "image" && value != "video" {
				return Model{}, ErrInvalidModels
			}
		}
		values = dedupe(values)
		model.InputModalities = &values
	}
	if _, exists := row["reasoningEfforts"]; exists {
		values, ok := modelStrings(row["reasoningEfforts"])
		if !ok {
			return Model{}, ErrInvalidModels
		}
		for _, value := range values {
			// A level is a short, control-free token; anything else would be
			// echoed into a UI that cannot render it.
			if value == "" || UTF16Len(value) > 64 || hasControl(value) {
				return Model{}, ErrInvalidModels
			}
		}
		values = dedupe(values)
		model.ReasoningEfforts = &values
	}
	if _, exists := row["defaultEffort"]; exists {
		effort, ok := row["defaultEffort"].(string)
		if !ok || UTF16Len(effort) > 64 {
			return Model{}, ErrInvalidModels
		}
		allowed := false
		if model.ReasoningEfforts != nil {
			for _, value := range *model.ReasoningEfforts {
				if value == effort {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			return Model{}, ErrInvalidModels
		}
		model.DefaultEffort = &effort
	}
	if _, exists := row["contextLimit"]; exists {
		limit, ok := modelCount(row["contextLimit"])
		if !ok {
			return Model{}, ErrInvalidModels
		}
		if model.ContextWindow > limit {
			return Model{}, ErrContextWindowExceedsLimit
		}
		model.ContextLimit = &limit
	}
	if _, exists := row["metadataSource"]; exists {
		source, ok := asModelObject(row["metadataSource"])
		if !ok {
			return Model{}, ErrInvalidModels
		}
		for key := range source {
			if !metadataFields[key] {
				return Model{}, ErrInvalidModels
			}
		}
		kind, _ := source["kind"].(string)
		if !metadataKinds[kind] {
			return Model{}, ErrInvalidModels
		}
		meta := MetadataSource{Kind: kind}
		if _, exists := source["url"]; exists {
			url := modelText(source["url"])
			if url == "" {
				return Model{}, ErrInvalidModels
			}
			meta.URL = &url
		}
		if _, exists := source["checkedAt"]; exists {
			stamp, _ := source["checkedAt"].(string)
			if !checkedAtPattern(stamp) {
				return Model{}, ErrInvalidModels
			}
			meta.CheckedAt = &stamp
		}
		model.MetadataSource = &meta
	}
	if _, exists := row["connectionId"]; exists {
		value, ok := row["connectionId"].(string)
		if !ok || !connectionIDPattern(value) {
			return Model{}, ErrInvalidModels
		}
		model.ConnectionID = &value
	}
	if _, exists := row["upstreamModelId"]; exists {
		value := modelText(row["upstreamModelId"])
		if value == "" {
			return Model{}, ErrInvalidModels
		}
		model.UpstreamModelID = &value
	}
	if _, exists := row["upstreamProtocol"]; exists {
		value, _ := row["upstreamProtocol"].(string)
		if value != ProtocolAnthropic {
			return Model{}, ErrInvalidModels
		}
		model.UpstreamProtocol = &value
	}
	if _, exists := row["failover"]; exists {
		standbys, err := validateFailover(row["failover"], model.ConnectionID)
		if err != nil {
			return Model{}, err
		}
		model.Failover = standbys
	}
	if _, exists := row["pricing"]; exists {
		rawPrice := row["pricing"]
		if object, ok := asModelObject(rawPrice); ok {
			rawPrice = object
		}
		price, err := ParseModelPrice(rawPrice)
		if err != nil {
			return Model{}, err
		}
		model.Pricing = price
	}
	if name := modelText(row["name"]); name != "" {
		model.Name = &name
	}
	return model, nil
}

// validateFailover checks the explicitly configured standby connections. A
// standby that repeats the primary connection is dropped rather than refused:
// it is the shape an older UI would produce after a model was moved to another
// connection, and it adds no authority the row does not already have.
func validateFailover(raw any, primary *string) ([]ModelFailover, error) {
	rows, ok := raw.([]any)
	if !ok && raw != nil {
		encoded, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(encoded, &rows) != nil {
			return nil, ErrInvalidModels
		}
	}
	if len(rows) > maxFailoverCandidates {
		return nil, ErrInvalidModels
	}
	out := make([]ModelFailover, 0, len(rows))
	primaryKey := ""
	if primary != nil {
		primaryKey = *primary
	}
	for _, item := range rows {
		row, ok := asModelObject(item)
		if !ok {
			return nil, ErrInvalidModels
		}
		for key := range row {
			switch key {
			case "connectionId", "upstreamModelId", "upstreamProtocol":
			default:
				return nil, ErrInvalidModels
			}
		}
		connection, ok := row["connectionId"].(string)
		if !ok || !connectionIDPattern(connection) {
			return nil, ErrInvalidModels
		}
		if connection == primaryKey {
			continue
		}
		standby := ModelFailover{ConnectionID: connection}
		if _, exists := row["upstreamModelId"]; exists {
			value := modelText(row["upstreamModelId"])
			if value == "" {
				return nil, ErrInvalidModels
			}
			standby.UpstreamModelID = &value
		}
		if _, exists := row["upstreamProtocol"]; exists {
			value, _ := row["upstreamProtocol"].(string)
			switch value {
			case ProtocolAnthropic, ProtocolOpenAI, ProtocolChat, ProtocolResponses:
			default:
				return nil, ErrInvalidModels
			}
			standby.UpstreamProtocol = &value
		}
		duplicate := false
		for _, previous := range out {
			if previous.ConnectionID == standby.ConnectionID &&
				equalStringPtr(previous.UpstreamModelID, standby.UpstreamModelID) &&
				equalStringPtr(previous.UpstreamProtocol, standby.UpstreamProtocol) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		out = append(out, standby)
	}
	return out, nil
}

func equalStringPtr(left, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

// NativeCatalog renders the catalog Kimi's own model menu reads. The order of
// the rows is the order the menu shows them, so it is preserved by emitting
// JSON directly instead of going through a map.
func NativeCatalog(models []Model, api string) []byte {
	return nativeCatalog(models, api, false)
}

// NativeCatalogCompatible renders the same catalog with the K3 compatibility
// opt-in on: every row, whatever its own protocol, is keyed by its generated
// Kimi-compatible id and offered from the one `kimi` group Kimi's K3 menu reads,
// while the display name stays the one the user saved. The single group is what
// lets one conversation be switched to a model whose upstream speaks
// `/responses` without Kimi resolving a different family from the name.
func NativeCatalogCompatible(models []Model, api string) []byte {
	return nativeCatalog(models, api, true)
}

func nativeCatalog(models []Model, api string, compatible bool) []byte {
	var kimi, responses []Model
	if compatible {
		// The slice order is the menu order, so every row keeps its position.
		kimi = models
	} else {
		for _, model := range models {
			if model.Protocol == ProtocolChat {
				kimi = append(kimi, model)
			} else {
				responses = append(responses, model)
			}
		}
	}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	writeGroup := func(name, kind string, rows []Model) {
		if len(rows) == 0 {
			return
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		b.WriteString(quote(name))
		b.WriteString(`:{"type":`)
		b.WriteString(quote(kind))
		b.WriteString(`,"api":`)
		b.WriteString(quote(api))
		b.WriteString(`,"models":{`)
		for i, model := range rows {
			if i > 0 {
				b.WriteByte(',')
			}
			key := model.ID
			if compatible {
				key = KimiCompatibleModelID(model.ID)
			}
			b.WriteString(quote(key))
			b.WriteByte(':')
			b.Write(nativeModel(model))
		}
		b.WriteString("}}")
	}
	writeGroup("kimi", "kimi", kimi)
	writeGroup("responses", "openai_responses", responses)
	b.WriteByte('}')
	return b.Bytes()
}

// NormalizeKimiEfforts maps model reasoning effort levels onto the exact six
// wire levels Kimi Desktop 3.2.33's ByokSendGuard accepts (off, low, medium,
// high, xhigh, max). Non-Kimi vendor names like "none" and "minimal" are mapped
// to "off" and "low" so Kimi never rejects sends with byok-thinking-unsupported,
// and a non-empty list always carries a valid default_effort.
func NormalizeKimiEfforts(efforts []string, defaultEffort string) ([]string, string) {
	if len(efforts) == 0 {
		return nil, ""
	}
	seen := make(map[string]bool, len(efforts))
	out := make([]string, 0, len(efforts))
	for _, raw := range efforts {
		level := normalizeKimiEffortToken(raw)
		if level == "" || seen[level] {
			continue
		}
		seen[level] = true
		out = append(out, level)
	}
	if len(out) == 0 {
		return nil, ""
	}
	def := normalizeKimiEffortToken(defaultEffort)
	if def != "" && seen[def] {
		return out, def
	}
	for _, level := range out {
		if level != "off" {
			return out, level
		}
	}
	return out, out[0]
}

func normalizeKimiEffortToken(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "off", "none":
		return "off"
	case "minimal", "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh":
		return "xhigh"
	case "max":
		return "max"
	default:
		return ""
	}
}

func nativeModel(model Model) []byte {
	var b bytes.Buffer
	b.WriteString(`{"name":`)
	name := model.UpstreamID()
	if model.Name != nil && *model.Name != "" {
		name = *model.Name
	}
	b.WriteString(quote(name))
	b.WriteString(`,"limit":{"context":`)
	b.WriteString(strconv.FormatInt(model.ContextWindow, 10))
	if model.MaxOutputTokens != nil {
		b.WriteString(`,"output":`)
		b.WriteString(strconv.FormatInt(*model.MaxOutputTokens, 10))
	}
	b.WriteString(`},"tool_call":`)
	b.WriteString(boolString(model.Tools != nil && *model.Tools))
	b.WriteString(`,"reasoning":`)
	b.WriteString(boolString(model.Reasoning != nil && *model.Reasoning))
	b.WriteString(`,"modalities":{"input":["text"`)
	if model.InputModalities != nil && contains(*model.InputModalities, "image") {
		b.WriteString(`,"image"`)
	}
	if model.InputModalities != nil && contains(*model.InputModalities, "video") {
		b.WriteString(`,"video"`)
	}
	b.WriteString(`],"output":["text"]}`)
	if model.ReasoningEfforts != nil && len(*model.ReasoningEfforts) > 0 {
		rawDefault := ""
		if model.DefaultEffort != nil {
			rawDefault = *model.DefaultEffort
		}
		efforts, effort := NormalizeKimiEfforts(*model.ReasoningEfforts, rawDefault)
		if len(efforts) > 0 {
			b.WriteString(`,"support_efforts":[`)
			for i, value := range efforts {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(quote(value))
			}
			b.WriteString(`],"default_effort":`)
			b.WriteString(quote(effort))
		}
	}
	b.WriteByte('}')
	return b.Bytes()
}

// OpenAIModels renders the OpenAI-compatible model list.
func OpenAIModels(models []Model) []byte {
	var b bytes.Buffer
	b.WriteString(`{"object":"list","data":[`)
	for i, model := range models {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"id":`)
		b.WriteString(quote(model.ID))
		b.WriteString(`,"object":"model","context_length":`)
		b.WriteString(strconv.FormatInt(model.ContextWindow, 10))
		b.WriteString(`,"supports_tool_call":`)
		b.WriteString(boolString(model.Tools != nil && *model.Tools))
		b.WriteString(`,"supports_reasoning":`)
		b.WriteString(boolString(model.Reasoning != nil && *model.Reasoning))
		b.WriteString(`,"supports_image_in":`)
		b.WriteString(boolString(model.InputModalities != nil && contains(*model.InputModalities, "image")))
		if model.InputModalities != nil && contains(*model.InputModalities, "video") {
			b.WriteString(`,"supports_video_in":true`)
		}
		b.WriteByte('}')
	}
	b.WriteString(`]}`)
	return b.Bytes()
}

func quote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
