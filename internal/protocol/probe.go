package protocol

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxCatalogModels = 500

type ProbeRequest struct {
	OpenCodeOrg             string
	BaseURL                 string
	APIKey                  string
	PresetID                string
	Model                   string
	Protocol                string
	ModelsURL               string
	SessionHeader           string
	UserAgent               string
	OptionalAPIKey          bool
	PublicModels            bool
	CatalogProtocols        []string
	TranslatesAllTextModels bool
	ProxyPolicy             string
	ProxyURL                string
}

type ProbeModel struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Protocols        []string `json:"protocols"`
	ContextWindow    int      `json:"contextWindow,omitempty"`
	MaxOutputTokens  int      `json:"maxOutputTokens,omitempty"`
	Tools            *bool    `json:"tools,omitempty"`
	Reasoning        *bool    `json:"reasoning,omitempty"`
	InputModalities  []string `json:"inputModalities,omitempty"`
	ReasoningEfforts []string `json:"reasoningEfforts,omitempty"`
	Aliases          []string `json:"aliases,omitempty"`
	Description      string   `json:"description,omitempty"`
	Featured         bool     `json:"featured,omitempty"`
}

type ProbeCatalog struct {
	Supported  bool         `json:"supported"`
	ModelCount int          `json:"modelCount"`
	ModelFound bool         `json:"modelFound"`
	Models     []ProbeModel `json:"models"`
}

type ProbeResult struct {
	OK                 bool         `json:"ok"`
	State              string       `json:"state"`
	Reason             string       `json:"reason"`
	HTTPStatus         int          `json:"httpStatus"`
	LatencyMs          int64        `json:"latencyMs"`
	DetectedProtocol   string       `json:"detectedProtocol"`
	ConnectionProtocol string       `json:"connectionProtocol"`
	UpstreamProtocol   string       `json:"upstreamProtocol"`
	TriedProtocols     []string     `json:"triedProtocols"`
	TestedModel        string       `json:"testedModel"`
	Catalog            ProbeCatalog `json:"catalog"`
	Message            string       `json:"message"`
	Detail             string       `json:"detail"`
}

func probeProtocols(in ProbeRequest) []string {
	if in.Protocol != "" && in.Protocol != "auto" {
		return []string{in.Protocol}
	}
	model := strings.ToLower(in.Model)
	if slash := strings.LastIndexByte(model, '/'); slash >= 0 {
		model = model[slash+1:]
	}
	isAnthropic := strings.Contains(strings.ToLower(in.BaseURL), "anthropic") || in.PresetID == ProtocolAnthropic
	var order []string
	if isAnthropic {
		order = []string{ProtocolAnthropic, ProtocolChat, ProtocolResponses}
	} else {
		preferResponses := in.PresetID == "openai" || strings.HasSuffix(in.PresetID, "-responses")
		if (model == "" && preferResponses) || (strings.HasPrefix(model, "gpt-5") || strings.HasPrefix(model, "gpt-6")) || strings.HasPrefix(model, "o3") || strings.HasPrefix(model, "o4") || strings.Contains(model, "-codex") {
			order = []string{ProtocolResponses, ProtocolChat, ProtocolAnthropic}
		} else {
			order = []string{ProtocolChat, ProtocolResponses, ProtocolAnthropic}
		}
	}
	if len(in.CatalogProtocols) > 0 {
		filtered := make([]string, 0, len(order))
		for _, wire := range order {
			if slices.Contains(in.CatalogProtocols, wire) || (wire == ProtocolAnthropic && isAnthropic) {
				filtered = append(filtered, wire)
			}
		}
		if len(filtered) > 0 {
			return filtered
		}
	}
	return order
}

func Probe(ctx context.Context, in ProbeRequest) (result ProbeResult) {
	started := time.Now()
	defer func() { result.LatencyMs = time.Since(started).Milliseconds() }()
	result.State = "failed"
	result.TriedProtocols = []string{}
	result.Catalog.Models = []ProbeModel{}
	base, err := ValidateBaseURL(in.BaseURL)
	if err != nil {
		result.Reason = err.Error()
		return result
	}
	in.BaseURL = base
	modelsURL := base + "/models"
	publicCatalog := false
	if override, err := ValidateBaseURL(in.ModelsURL); err == nil && SameUpstreamOrigin(base, override) {
		modelsURL, publicCatalog = override, in.PublicModels
	}
	optionalKey := in.OptionalAPIKey && IsLoopbackBaseURL(base)
	if optionalKey && in.APIKey == "local" {
		in.APIKey = ""
	}
	missingInferenceKey := in.APIKey == "" && !optionalKey
	if missingInferenceKey && !publicCatalog {
		result.Reason = "probe_missing_key"
		return result
	}
	client, err := HTTPClientForProxy(base, in.ProxyPolicy, in.ProxyURL, nil)
	if err != nil {
		result.Reason = err.Error()
		return result
	}
	protocols := probeProtocols(in)
	catalogCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	resp, err := probeHTTP(catalogCtx, client, in, protocols[0], modelsURL, nil)
	model := in.Model
	if err == nil {
		result.HTTPStatus = resp.StatusCode
		if result.HTTPStatus == http.StatusOK {
			const catalogLimit = 4 << 20
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, catalogLimit+1))
			if rows, ok := DecodeCatalog(body); readErr == nil && len(body) <= catalogLimit && ok {
				result.Catalog.Supported = true
				entries := parseCatalogEntries(rows, in.CatalogProtocols, in.TranslatesAllTextModels)
				result.Catalog.ModelCount = len(entries)
				if model == "" && !missingInferenceKey {
					model = defaultProbeModel(entries)
				}
				for i, entry := range entries {
					id := catalogString(entry.model["id"])
					result.Catalog.ModelFound = result.Catalog.ModelFound || id == model
					if i < maxCatalogModels {
						result.Catalog.Models = append(result.Catalog.Models, makeProbeModel(entry.model, in.APIKey))
					}
				}
			}
		} else {
			result.Detail, _ = probeDetail(resp.Body, in.APIKey)
		}
		resp.Body.Close()
	}
	cancel()
	if probeUnauthorized(result.HTTPStatus) {
		result.Reason = "probe_unauthorized"
		return result
	}
	if missingInferenceKey {
		result.Reason = "probe_missing_key"
		return result
	}
	if model == "" {
		switch {
		case result.Catalog.Supported:
			result.pass(protocols[0])
		case ctx.Err() != nil:
			result.Reason = "probe_timeout"
		case result.HTTPStatus == 0:
			result.Reason = "probe_unreachable"
		default:
			result.Reason = "probe_model_required"
		}
		return result
	}
	result.TestedModel = probeRedact(model, in.APIKey)
	in.Model = model
	bestPriority := -1
	bestStatus := 0
	bestDetail := ""
	for _, wire := range probeProtocols(in) {
		if ctx.Err() != nil {
			break
		}
		result.TriedProtocols = append(result.TriedProtocols, wire)
		status, detail, ok := probeInference(ctx, client, in, wire)
		if ok {
			result.HTTPStatus, result.Detail = status, detail
			result.pass(wire)
			return result
		}
		if probeUnauthorized(status) {
			result.HTTPStatus, result.Detail = status, detail
			result.Reason = "probe_unauthorized"
			return result
		}
		if status == http.StatusPaymentRequired {
			result.HTTPStatus, result.Detail = status, detail
			result.Reason = "probe_inference_failed"
			return result
		}
		priority := probeErrorPriority(status)
		if priority > bestPriority || (priority == bestPriority && bestDetail == "" && detail != "") {
			bestPriority, bestStatus, bestDetail = priority, status, detail
		}
	}
	if bestPriority >= 0 {
		result.HTTPStatus, result.Detail = bestStatus, bestDetail
	}
	switch {
	case ctx.Err() != nil:
		result.Reason = "probe_timeout"
	case result.HTTPStatus == 0:
		result.Reason = "probe_unreachable"
	default:
		result.Reason = "probe_inference_failed"
	}
	return result
}

func probeErrorPriority(status int) int {
	switch {
	case status == http.StatusPaymentRequired || status == http.StatusTooManyRequests:
		return 4
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return 3
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return 1
	case status > 0:
		return 2
	default:
		return 0
	}
}

func (r *ProbeResult) pass(wire string) {
	r.State, r.OK, r.Detail = "passed", true, ""
	r.DetectedProtocol, r.ConnectionProtocol = wire, wire
	if wire == ProtocolAnthropic {
		r.ConnectionProtocol, r.UpstreamProtocol = ProtocolChat, ProtocolAnthropic
	}
}

func probeUnauthorized(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

func probeHTTP(ctx context.Context, client *http.Client, in ProbeRequest, wire, endpoint string, payload []byte) (*http.Response, error) {
	method := http.MethodGet
	if payload != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
		if in.SessionHeader != "" {
			req.Header.Set(in.SessionHeader, "ses_kwp_probe")
		}
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if in.UserAgent != "" {
		req.Header.Set("User-Agent", in.UserAgent)
	}
	if in.OpenCodeOrg != "" && req.URL.Scheme == "https" && req.URL.Host == "opencode.ai" {
		req.Header.Set("x-opencode-org-id", in.OpenCodeOrg)
	}
	setUpstreamAuth(req.Header, in.APIKey, wire == ProtocolAnthropic)
	return client.Do(req)
}

func probeInference(ctx context.Context, client *http.Client, in ProbeRequest, wire string) (int, string, bool) {
	payload := map[string]any{"model": in.Model, "stream": false}
	path := "/chat/completions"
	if wire == ProtocolResponses {
		path = "/responses"
		payload["input"], payload["max_output_tokens"] = "ping", 16
	} else {
		if wire == ProtocolAnthropic {
			path = "/messages"
		}
		payload["messages"] = []map[string]string{{"role": "user", "content": "ping"}}
		payload["max_tokens"] = 16
	}
	status, detail, retry, ok := probeAttempt(ctx, client, in, wire, path, payload, false)
	if retry {
		payload["stream"] = true
		status, detail, _, ok = probeAttempt(ctx, client, in, wire, path, payload, true)
	}
	return status, detail, ok
}

func probeAttempt(ctx context.Context, client *http.Client, in ProbeRequest, wire, path string, payload map[string]any, stream bool) (int, string, bool, bool) {
	body, _ := json.Marshal(payload)
	resp, err := probeHTTP(ctx, client, in, wire, in.BaseURL+path, body)
	if err != nil {
		return 0, "", false, false
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status >= 200 && status < 300 {
		if !stream || probeFrame(resp.Body) {
			return status, "", false, true
		}
		return status, "", false, false
	}
	detail, requiresStream := probeDetail(resp.Body, in.APIKey)
	return status, detail, !stream && !probeUnauthorized(status) && requiresStream, false
}

func probeFrame(body io.Reader) bool {
	scan := bufio.NewScanner(io.LimitReader(body, 256<<10))
	scan.Buffer(make([]byte, 4096), 256<<10)
	for scan.Scan() {
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		var frame map[string]json.RawMessage
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &frame) == nil && len(frame) > 0 {
			switch textOf(frame["type"]) {
			case "ping":
				continue
			case "error", "response.failed":
				return false
			}
			return frame["error"] == nil
		}
	}
	return false
}

func probeDetail(body io.Reader, key string) (string, bool) {
	const maxDetailBody = 16 << 10
	raw, _ := io.ReadAll(io.LimitReader(body, maxDetailBody+1))
	if len(raw) > maxDetailBody {
		return "", false
	}
	detail := string(raw)
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		var nested struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(envelope.Error, &nested)
		for _, candidate := range []string{nested.Message, textOf(envelope.Error), envelope.Message} {
			if candidate != "" {
				detail = candidate
				break
			}
		}
	}
	lower := strings.ToLower(detail)
	requiresStream := strings.Contains(lower, "stream") && (strings.Contains(lower, "must") || strings.Contains(lower, "required") || strings.Contains(lower, "only") || strings.Contains(lower, "unsupported") || strings.Contains(lower, "not support"))
	detail = strings.Join(strings.Fields(probeRedact(detail, key)), " ")
	if chars := []rune(detail); len(chars) > 200 {
		detail = string(chars[:200])
	}
	return detail, requiresStream
}

func probeRedact(value, key string) string {
	if key == "" {
		return value
	}
	encoded, _ := json.Marshal(key)
	for _, secret := range []string{key, url.QueryEscape(key), url.PathEscape(key), string(encoded[1 : len(encoded)-1])} {
		value = strings.ReplaceAll(value, secret, "[redacted]")
	}
	return value
}

func makeProbeModel(row map[string]any, key string) ProbeModel {
	id := catalogString(row["id"])
	name := catalogString(row["name"])
	if name == "" {
		name = id
	}
	context, _ := row["contextWindow"].(float64)
	output, _ := row["maxOutputTokens"].(float64)
	model := ProbeModel{
		ID: probeRedact(id, key), Name: probeRedact(name, key),
		ContextWindow: int(context), MaxOutputTokens: int(output),
		Protocols:        probeCatalogStrings(row["protocols"], key),
		InputModalities:  probeCatalogStrings(row["inputModalities"], key),
		ReasoningEfforts: probeCatalogStrings(row["reasoningEfforts"], key),
		Aliases:          probeCatalogStrings(row["aliases"], key),
		Description:      probeRedact(catalogString(row["description"]), key), Featured: row["featured"] == true,
	}
	if tools, ok := row["tools"].(bool); ok {
		model.Tools = &tools
	}
	if reasoning, ok := row["reasoning"].(bool); ok {
		model.Reasoning = &reasoning
	}
	return model
}

func probeCatalogStrings(value any, key string) []string {
	rows := catalogRows(value)
	if rows == nil {
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, probeRedact(catalogString(row), key))
	}
	return out
}

func DecodeCatalog(body []byte) ([]any, bool) {
	var catalog any
	if json.Unmarshal(body, &catalog) != nil {
		return nil, false
	}
	rows, ok := catalog.([]any)
	if !ok {
		obj := catalogObject(catalog)
		rows, ok = obj["data"].([]any)
		if !ok {
			rows, ok = obj["models"].([]any)
		}
	}
	return rows, ok
}

type catalogEntry struct {
	model      map[string]any
	featured   bool
	releasedAt int64
	free       bool
}

func defaultProbeModel(entries []catalogEntry) string {
	for _, entry := range entries {
		if !entry.free {
			return catalogString(entry.model["id"])
		}
	}
	if len(entries) > 0 {
		return catalogString(entries[0].model["id"])
	}
	return ""
}

func ParseCatalogModels(rows []any, allowed []string, translates bool) []map[string]any {
	entries := parseCatalogEntries(rows, allowed, translates)
	limit := min(len(entries), maxCatalogModels)
	out := make([]map[string]any, 0, limit)
	for _, entry := range entries[:limit] {
		out = append(out, entry.model)
	}
	return out
}

func parseCatalogEntries(rows []any, allowed []string, translates bool) []catalogEntry {
	entries := []catalogEntry{}
	seen := map[string]bool{}
	for _, value := range rows[:min(len(rows), 2000)] {
		row := catalogObject(value)
		if kind := strings.TrimSpace(catalogString(row["type"])); kind != "" && !strings.EqualFold(kind, "chat") {
			continue
		}
		id := catalogText(row["id"], 200)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		model := map[string]any{"id": id, "protocols": CatalogProtocols(row, allowed, translates)}
		name := catalogText(row["name"], 200)
		if name == "" {
			name = catalogText(row["display_name"], 200)
		}
		if name != "" && name != id {
			model["name"] = name
		}
		limit := catalogObject(row["limit"])
		context := catalogLimit(100000000, row["context_window"], row["contextWindow"], row["context_length"], limit["context"])
		output := catalogLimit(10000000, row["max_output_tokens"], row["maxOutputTokens"], limit["output"])
		if context > 0 {
			model["contextWindow"] = context
		}
		if output > 0 && (context == 0 || output <= context) {
			model["maxOutputTokens"] = output
		}
		caps := catalogObject(row["capabilities"])
		if tools, ok := catalogSupport(row["tools"], row["supports_tools"], row["supports_tool_call"], row["tool_call"], caps["tools"], caps["toolcall"]); ok {
			model["tools"] = tools
		}
		if reasoning, ok := catalogSupport(row["reasoning"], row["supports_reasoning"], caps["reasoning"]); ok {
			model["reasoning"] = reasoning
		}
		modalities := catalogRows(row["input_modalities"], row["inputModalities"], catalogObject(row["modalities"])["input"])
		if mods := catalogInputModalities(modalities); len(mods) != 0 {
			model["inputModalities"] = mods
		}
		efforts := catalogRows(catalogObject(row["effort"])["supported_levels"], row["reasoning_efforts"], row["reasoningEfforts"], row["reasoning_levels"], catalogObject(caps["reasoning"])["effort"])
		if efforts == nil {
			levels := catalogRows(row["supported_reasoning_levels"])
			for _, level := range levels[:min(len(levels), 32)] {
				efforts = append(efforts, catalogObject(level)["effort"])
			}
		}
		if es := UniqueCatalogStrings(efforts, 32, 16, catalogEffortPattern.MatchString); len(es) != 0 && model["reasoning"] != false {
			model["reasoningEfforts"] = es
		}
		aliases := UniqueCatalogStrings(catalogRows(row["aliases"]), 16, 8, func(s string) bool { return s != "" && s != id && catalogText(s, 200) == s })
		if len(aliases) > 0 {
			model["aliases"] = aliases
		}
		if desc := catalogText(row["description"], 1000); desc != "" {
			model["description"] = desc
		}
		featured := row["featured"] == true || catalogObject(row["go"])["featured"] == true
		if featured {
			model["featured"] = true
		}
		entries = append(entries, catalogEntry{
			model:      model,
			featured:   featured,
			releasedAt: catalogReleasedAt(row),
			free:       catalogFreeRow(id, row),
		})
	}
	slices.SortStableFunc(entries, func(a, b catalogEntry) int {
		if a.featured != b.featured {
			if a.featured {
				return -1
			}
			return 1
		}
		if a.releasedAt != b.releasedAt {
			if a.releasedAt > b.releasedAt {
				return -1
			}
			return 1
		}
		return 0
	})
	return entries
}

func catalogReleasedAt(row map[string]any) int64 {
	for _, key := range []string{"release_date", "releaseDate"} {
		s := strings.TrimSpace(catalogString(row[key]))
		if len(s) == 10 {
			if t, err := time.Parse("2006-01-02", s); err == nil {
				return t.Unix()
			}
		}
	}
	if created, ok := row["created"].(float64); ok && created >= 946684800 {
		if created >= 946684800000 {
			created /= 1000
		}
		if created < 4102444800 {
			return int64(created)
		}
	}
	return 0
}

func catalogFreeRow(id string, row map[string]any) bool {
	lower := strings.ToLower(id)
	if strings.HasSuffix(lower, "-free") || strings.HasSuffix(lower, ":free") {
		return true
	}
	if textCost := catalogObject(catalogObject(row["cost"])["text"]); textCost != nil {
		inPrice, inOK := catalogPrice(catalogObject(textCost["input"])["price"])
		outPrice, outOK := catalogPrice(catalogObject(textCost["output"])["price"])
		if inOK && outOK && inPrice == 0 && outPrice == 0 {
			return true
		}
	}
	if pricing := catalogObject(row["pricing"]); pricing != nil {
		promptPrice, promptOK := catalogPrice(pricing["prompt"])
		compPrice, compOK := catalogPrice(pricing["completion"])
		if promptOK && compOK && promptPrice == 0 && compPrice == 0 {
			return true
		}
	}
	return false
}

func catalogPrice(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

var catalogEffortPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func catalogObject(v any) map[string]any {
	obj, _ := v.(map[string]any)
	return obj
}

func catalogString(v any) string {
	str, _ := v.(string)
	return str
}

func catalogRows(values ...any) []any {
	for _, value := range values {
		if rows, ok := value.([]any); ok {
			return rows
		}
	}
	return nil
}

func catalogWire(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "chat", "chat-completions", "chat_completions", "completions":
		return ProtocolChat
	case "responses":
		return ProtocolResponses
	default:
		return ""
	}
}

func catalogLimit(maximum float64, values ...any) float64 {
	for _, value := range values {
		if n, ok := value.(float64); ok && n > 0 && n <= maximum && n == float64(int64(n)) {
			return n
		}
	}
	return 0
}

func catalogSupport(values ...any) (bool, bool) {
	for _, value := range values {
		if obj := catalogObject(value); obj != nil {
			value = obj["supported"]
		}
		if supported, ok := value.(bool); ok {
			return supported, true
		}
	}
	return false, false
}

func catalogInputModalities(values []any) []any {
	var text, image, video bool
	for _, value := range values[:min(len(values), 32)] {
		modality := strings.ToLower(strings.TrimSpace(catalogString(value)))
		text = text || modality == "text"
		image = image || modality == "image" || strings.HasPrefix(modality, "image/")
		video = video || modality == "video" || strings.HasPrefix(modality, "video/")
	}
	if !text && !image && !video {
		return nil
	}
	out := []any{"text"}
	if image {
		out = append(out, "image")
	}
	if video {
		out = append(out, "video")
	}
	return out
}

func CatalogProtocols(row map[string]any, allowed []string, translates bool) []any {
	if translates {
		out := make([]any, 0, len(allowed))
		for _, wire := range allowed {
			out = append(out, wire)
		}
		return out
	}
	status := map[string]string{"chat": "absent", "responses": "absent"}
	stated := false
	declared := 0
	if ps, ok := row["protocols"].([]any); ok {
		stated = true
		for _, v := range ps[:min(len(ps), 8)] {
			p := catalogString(v)
			if p == "chat" || p == "responses" {
				declared++
				status[p] = "yes"
			}
		}
	}
	if api := catalogString(row["recommended_api"]); api != "" {
		stated = true
		if wire := catalogWire(api); wire != "" {
			declared++
			status[wire] = "yes"
		}
	}
	for _, declarations := range []map[string]any{catalogObject(row["api_capabilities"]), catalogObject(row["api"])} {
		if declarations == nil {
			continue
		}
		stated = true
		for name, v := range declarations {
			p := catalogWire(name)
			if p == "" {
				continue
			}
			declared++
			verdict := "unreadable"
			if v == nil || v == false {
				verdict = "no"
			} else if v == true {
				verdict = "yes"
			} else if obj := catalogObject(v); obj != nil {
				if supported, ok := obj["supported"]; !ok || supported == true {
					verdict = "yes"
				} else if supported == nil || supported == false {
					verdict = "no"
				}
			}
			if verdict == "no" {
				status[p] = "no"
			} else if verdict == "yes" && status[p] != "no" {
				status[p] = "yes"
			} else if status[p] == "absent" {
				status[p] = verdict
			}
		}
	}
	out := []any{}
	if stated && declared == 0 {
		return out
	}
	affirmative := status["chat"] == "yes" || status["responses"] == "yes"
	for _, p := range []string{"chat", "responses"} {
		inPreset := slices.Contains(allowed, p)
		if affirmative {
			if status[p] == "yes" && (len(allowed) == 0 || inPreset) {
				out = append(out, p)
			}
		} else if inPreset && status[p] == "absent" {
			out = append(out, p)
		}
	}
	return out
}
func catalogText(v any, max int) string {
	s := strings.TrimSpace(catalogString(v))
	if UTF16Len(s) > max {
		return ""
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return ""
		}
	}
	return s
}

// UniqueCatalogStrings returns the first distinct matching strings in the scan window.
func UniqueCatalogStrings(values []any, scan, limit int, valid func(string) bool) []any {
	out := []any{}
	seen := map[string]bool{}
	for _, v := range values[:min(len(values), scan)] {
		s, ok := v.(string)
		if ok && !seen[s] && valid(s) {
			seen[s] = true
			out = append(out, s)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}
