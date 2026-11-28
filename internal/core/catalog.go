package core

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

//go:embed providers.json
var providersJSON []byte

type providerCatalog struct {
	providers []byte
	presets   map[string]json.RawMessage
	hints     []ModelCatalogHint
	hintsJSON []byte
}

func indexPresets(providers []byte) map[string]json.RawMessage {
	var data struct {
		Presets []json.RawMessage `json:"presets"`
	}
	if json.Unmarshal(providers, &data) != nil || data.Presets == nil {
		return nil
	}
	presets := make(map[string]json.RawMessage, len(data.Presets))
	for _, raw := range data.Presets {
		var preset struct{ ID string }
		if json.Unmarshal(raw, &preset) != nil || preset.ID == "" || presets[preset.ID] != nil {
			return nil
		}
		presets[preset.ID] = raw
	}
	return presets
}

var embeddedCatalog = func() *providerCatalog {
	encoded, _ := json.Marshal(modelCatalogHints)
	return &providerCatalog{providers: providersJSON, presets: indexPresets(providersJSON), hints: modelCatalogHints, hintsJSON: encoded}
}()
var catalogOverride atomic.Pointer[providerCatalog]

// SetProvidersOverride replaces the supplied catalog inputs as one snapshot.
// A nil input uses the corresponding embedded data. Invalid data leaves the active snapshot in place.
func SetProvidersOverride(providersBytes []byte, hints []ModelCatalogHint) {
	if providersBytes == nil && hints == nil {
		catalogOverride.Store(nil)
		return
	}
	catalog := *embeddedCatalog
	if providersBytes != nil {
		catalog.providers = append([]byte(nil), providersBytes...)
		catalog.presets = indexPresets(catalog.providers)
		if catalog.presets == nil {
			return
		}
	}
	if hints != nil {
		var err error
		catalog.hintsJSON, err = json.Marshal(hints)
		catalog.hints = nil
		if err != nil || json.Unmarshal(catalog.hintsJSON, &catalog.hints) != nil {
			return
		}
	}
	catalogOverride.Store(&catalog)
}

func activeProviderCatalog() *providerCatalog {
	if catalog := catalogOverride.Load(); catalog != nil {
		return catalog
	}
	return embeddedCatalog
}

func Providers() Document {
	catalog := activeProviderCatalog()
	var d Document
	_ = json.Unmarshal(catalog.providers, &d)
	var hints []any
	_ = json.Unmarshal(catalog.hintsJSON, &hints)
	d["modelCatalogHints"] = hints
	return d
}

func Preset(id string) map[string]any {
	raw := activeProviderCatalog().presets[id]
	if raw == nil {
		return nil
	}
	var preset map[string]any
	_ = json.Unmarshal(raw, &preset)
	return preset
}

var effortPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func PresetProtocols(preset map[string]any) []string {
	var protocols []string
	for _, value := range Rows(preset["protocols"]) {
		if wire := String(value); wire == protocol.ProtocolChat || wire == protocol.ProtocolResponses {
			protocols = append(protocols, wire)
		}
	}
	return protocols
}

func ParseDiscovered(rows []any, presetID, sourceURL, checkedAt string) []any {
	return parseDiscovered(rows, Preset(presetID), sourceURL, checkedAt)
}

func parseDiscovered(rows []any, preset map[string]any, sourceURL, checkedAt string) []any {
	models := protocol.ParseCatalogModels(rows, PresetProtocols(preset), preset["translatesAllTextModels"] == true)
	out := make([]any, 0, len(models))
	source := Document{"checkedAt": checkedAt[:min(len(checkedAt), 10)]}
	if u, err := url.Parse(sourceURL); err == nil && u.Scheme == "https" && u.User == nil {
		source["url"] = u.String()
	}
	for _, model := range models {
		model["source"] = source
		out = append(out, model)
	}
	return out
}

func uniqueStrings(values []any, scan, limit int, valid func(string) bool) []any {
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
func PresetOptionalAPIKey(base string, preset map[string]any) bool {
	return preset["optionalApiKey"] == true && protocol.IsLoopbackBaseURL(base)
}

func PresetModelsURL(base string, preset map[string]any) (endpoint string, public bool) {
	presetBase, err := BaseURL(String(preset["baseURL"]))
	if err != nil || !protocol.SameUpstreamOrigin(base, presetBase) {
		return "", false
	}
	actual, _ := url.Parse(base)
	expected, _ := url.Parse(presetBase)
	if actual.EscapedPath() != expected.EscapedPath() {
		return "", false
	}
	endpoint, err = BaseURL(String(preset["modelsURL"]))
	if err != nil || !protocol.SameUpstreamOrigin(base, endpoint) {
		return "", false
	}
	return endpoint, preset["publicModels"] == true
}

func Discover(ctx context.Context, base, key, presetID string) (Document, error) {
	base, e := BaseURL(base)
	if e != nil {
		return nil, e
	}
	preset := Preset(presetID)
	modelsURL, public := PresetModelsURL(base, preset)
	if modelsURL == "" {
		modelsURL = base + "/models"
	}
	optional := PresetOptionalAPIKey(base, preset)
	if strings.ContainsAny(key, "\r\n\x00") || (key == "" && !optional && !public) {
		return nil, protocol.ErrInvalidAPIKey
	}
	if optional && key == "local" {
		key = ""
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if e != nil {
		return nil, e
	}
	if presetID == "anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", protocol.AnthropicVersion)
	} else if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if ua := String(preset["userAgent"]); ua != "" && protocol.SameUpstreamOrigin(base, String(preset["baseURL"])) {
		req.Header.Set("User-Agent", ua)
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		reason := "discovery_unavailable"
		if ctx.Err() != nil {
			reason = "discovery_timeout"
		}
		return Document{"state": "failed", "reason": reason, "models": []any{}, "modelCount": 0}, nil
	}
	defer res.Body.Close()
	failed := func(reason string) Document {
		return Document{"state": "failed", "reason": reason, "httpStatus": res.StatusCode, "models": []any{}, "modelCount": 0}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return failed("discovery_http_error"), nil
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 2*1024*1024+1))
	if e != nil {
		return failed("discovery_unavailable"), nil
	}
	if len(b) > 2*1024*1024 {
		return failed("discovery_too_large"), nil
	}
	rows, ok := protocol.DecodeCatalog(b)
	if !ok {
		return failed("discovery_invalid_catalog"), nil
	}
	checkedAt := time.Now().UTC().Format(time.RFC3339Nano)
	models := parseDiscovered(rows, preset, modelsURL, checkedAt)
	return Document{"state": "passed", "models": models, "modelCount": len(models), "httpStatus": res.StatusCode, "source": "discovery", "sourceURL": modelsURL, "presetId": presetID, "checkedAt": checkedAt}, nil
}
