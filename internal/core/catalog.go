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

type prefixHint struct {
	prefix    string
	hintIndex int
}

type providerCatalog struct {
	providersDoc Document
	presets      map[string]map[string]any
	hints        []ModelCatalogHint
	exactHints   map[string]int
	prefixHints  [256][]prefixHint
	catchAllHint int
}

func buildProviderCatalog(providers []byte, hints []ModelCatalogHint) *providerCatalog {
	var doc Document
	if json.Unmarshal(providers, &doc) != nil {
		return nil
	}
	rows := Rows(doc["presets"])
	if rows == nil {
		return nil
	}
	presets := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		preset := Object(row)
		id := String(preset["id"])
		if id == "" || presets[id] != nil {
			return nil
		}
		presets[id] = preset
	}
	encoded, err := json.Marshal(hints)
	if err != nil {
		return nil
	}
	var hintsDoc []any
	if json.Unmarshal(encoded, &hintsDoc) != nil {
		return nil
	}
	hints = nil
	if json.Unmarshal(encoded, &hints) != nil {
		return nil
	}
	doc["modelCatalogHints"] = hintsDoc
	catalog := &providerCatalog{providersDoc: doc, presets: presets, hints: hints, exactHints: make(map[string]int), catchAllHint: -1}
	for i, hint := range hints {
		for _, pattern := range hint.Patterns {
			if prefix, wildcard := strings.CutSuffix(pattern, "*"); wildcard {
				if prefix == "" {
					if catalog.catchAllHint < 0 {
						catalog.catchAllHint = i
					}
				} else {
					key := prefix[0]
					catalog.prefixHints[key] = append(catalog.prefixHints[key], prefixHint{prefix, i})
				}
			} else if _, exists := catalog.exactHints[pattern]; !exists {
				catalog.exactHints[pattern] = i
			}
		}
	}
	// Preserve the original declaration order even when an exact id also
	// matches a wildcard declared earlier.
	for id, index := range catalog.exactHints {
		if prefix := catalog.prefixMatch(id); prefix >= 0 && prefix < index {
			catalog.exactHints[id] = prefix
		}
	}
	return catalog
}

func (catalog *providerCatalog) prefixMatch(id string) int {
	fallback := catalog.catchAllHint
	if id != "" {
		for _, hint := range catalog.prefixHints[id[0]] {
			if fallback >= 0 && hint.hintIndex >= fallback {
				break
			}
			if strings.HasPrefix(id, hint.prefix) {
				return hint.hintIndex
			}
		}
	}
	return fallback
}

var embeddedCatalog = buildProviderCatalog(providersJSON, modelCatalogHints)
var catalogOverride atomic.Pointer[providerCatalog]

// SetProvidersOverride replaces the supplied catalog inputs as one snapshot.
// A nil input uses the corresponding embedded data. Invalid data leaves the active snapshot in place.
func SetProvidersOverride(providersBytes []byte, hints []ModelCatalogHint) {
	if providersBytes == nil && hints == nil {
		catalogOverride.Store(nil)
		return
	}
	if providersBytes == nil {
		providersBytes = providersJSON
	}
	if hints == nil {
		hints = modelCatalogHints
	}
	if catalog := buildProviderCatalog(providersBytes, hints); catalog != nil {
		catalogOverride.Store(catalog)
	}
}

func activeProviderCatalog() *providerCatalog {
	if catalog := catalogOverride.Load(); catalog != nil {
		return catalog
	}
	return embeddedCatalog
}

func Providers() Document {
	return cloneDocument(activeProviderCatalog().providersDoc)
}

func presetReadOnly(id string) map[string]any { return activeProviderCatalog().presets[id] }

func Preset(id string) map[string]any {
	return map[string]any(cloneDocument(Document(presetReadOnly(id))))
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
	return parseDiscovered(rows, presetReadOnly(presetID), sourceURL, checkedAt)
}

func parseDiscovered(rows []any, preset map[string]any, sourceURL, checkedAt string) []any {
	models := protocol.ParseCatalogModels(rows, PresetProtocols(preset), preset["translatesAllTextModels"] == true)
	out := make([]any, 0, len(models))
	source := Document{"checkedAt": checkedAt[:min(len(checkedAt), 10)]}
	if u, err := url.Parse(sourceURL); err == nil && u.Scheme == "https" && u.User == nil {
		source["url"] = u.String()
	}
	for _, model := range models {
		model["source"] = cloneDocument(source)
		out = append(out, model)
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

var discoveryClient = http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func Discover(ctx context.Context, base, key, presetID string) (Document, error) {
	return DiscoverWithClient(ctx, base, key, presetID, nil)
}

func DiscoverWithClient(ctx context.Context, base, key, presetID string, client *http.Client) (Document, error) {
	return DiscoverWithClientOrg(ctx, base, key, presetID, client, "")
}

func DiscoverWithClientOrg(ctx context.Context, base, key, presetID string, client *http.Client, org string) (Document, error) {
	if client == nil {
		client = &discoveryClient
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryClient.Timeout)
	defer cancel()
	base, e := BaseURL(base)
	if e != nil {
		return nil, e
	}
	preset := presetReadOnly(presetID)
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
	if org != "" && req.URL.Scheme == "https" && req.URL.Host == "opencode.ai" {
		req.Header.Set("x-opencode-org-id", org)
	}
	req.Header.Set("Accept", "application/json")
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
