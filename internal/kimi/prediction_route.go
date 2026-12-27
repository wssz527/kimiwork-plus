package kimi

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Do not persist this object, return it to the page, or include it in errors.
// Only the already selected model is provisioned in the isolated kernel.
type predictionRoute struct {
	scope  string
	Model  string `json:"model"`
	Config string `json:"config"`
	Key    string `json:"key"`
}

func predictionAccount(d map[string]any, expected string) string {
	scope := accountScopeFromConfig(d)
	if scope == "" || expected != "" && scope != expected {
		return ""
	}
	// Presence, not truthiness: an official off switch is authoritative too.
	for _, name := range []string{"", "experimental", "experimentalFlags", "features", "capabilities", "settings", "runtime"} {
		section := d
		if name != "" {
			section, _ = d[name].(map[string]any)
		}
		for k := range section {
			if strings.Contains(strings.ToLower(strings.ReplaceAll(k, "_", "")), "promptprediction") {
				return ""
			}
		}
	}
	return scope
}

func readPredictionRoute(home, expected, alias string) (predictionRoute, error) {
	paths, err := newConfigPaths(home)
	if err != nil {
		return predictionRoute{}, errPredictionUnavailable
	}
	raw, issue := loadConfigRaw(paths)
	if issue != "" {
		return predictionRoute{}, errPredictionUnavailable
	}
	d, reason := readJSONFile(filepath.Join(home, NativeWorkConfig), maxConfigBytes)
	if reason != "" {
		return predictionRoute{}, errPredictionUnavailable
	}
	return predictionModelConfig(raw, d, expected, alias)
}

type predictionKernelConfig struct {
	Models    map[string]map[string]any
	Providers map[string]map[string]any
	Thinking  map[string]any
}

func parsePredictionConfig(raw string) (*predictionKernelConfig, error) {
	if strings.TrimSpace(raw) == "" || strings.Contains(raw, "prompt_prediction") {
		return nil, errPredictionUnavailable
	}
	var kernel predictionKernelConfig
	if _, err := toml.Decode(raw, &kernel); err != nil {
		return nil, errPredictionUnavailable
	}
	return &kernel, nil
}

func predictionConfigAvailable(home string) bool {
	paths, err := newConfigPaths(home)
	if err != nil {
		return false
	}
	raw, issue := loadConfigRaw(paths)
	if issue != "" {
		return false
	}
	_, err = parsePredictionConfig(raw)
	return err == nil
}

func safePredictionHeaders(raw any) bool {
	if raw == nil {
		return true
	}
	headers, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	for key, value := range headers {
		name := strings.ToLower(strings.TrimSpace(key))
		if name == "" || len(name) > 128 || strings.ContainsAny(name, "\r\n\x00") {
			return false
		}
		for _, marker := range []string{"auth", "token", "secret", "key", "cookie", "session"} {
			if strings.Contains(name, marker) {
				return false
			}
		}
		s, ok := value.(string)
		if !ok || len(s) > 2048 || strings.ContainsAny(s, "\r\n\x00") {
			return false
		}
	}
	return true
}

func predictionModelConfig(raw string, d map[string]any, expected, alias string) (predictionRoute, error) {
	var empty predictionRoute
	scope := predictionAccount(d, expected)
	kernel, err := parsePredictionConfig(raw)
	if scope == "" || alias == "" || err != nil {
		return empty, errPredictionUnavailable
	}
	model := kernel.Models[alias]
	name := stringField(model, "provider")
	provider := kernel.Providers[name]
	base, kind, key := stringField(provider, "base_url"), stringField(provider, "type"), stringField(provider, "api_key")
	if name == "" || kind == "" || normalizeNativeURL(base) == "" || key == "" || strings.ContainsRune(key, 0) || len(key) > 64<<10 {
		return empty, errPredictionUnavailable
	}
	// Refuse ambiguous profile transitions. Never borrow the default model or
	// resolve a missing credential against a different account/provider.
	workModel, _ := d["model"].(map[string]any)
	providers, _ := workModel["providers"].(map[string]any)
	origin, _ := providers[name].(map[string]any)
	models, _ := workModel["models"].(map[string]any)
	selected, _ := models[alias].(map[string]any)
	credentials, _ := d["credentials"].(map[string]any)
	credential, _ := credentials[stringField(origin, "credential")].(map[string]any)
	if stringField(selected, "provider") != name || stringField(model, "model") == "" || selected["model"] != model["model"] || origin["type"] != kind || normalizeNativeURL(stringField(origin, "baseUrl")) != normalizeNativeURL(base) || stringField(credential, "apiKey") != key {
		return empty, errPredictionUnavailable
	}
	// Closed field sets prevent embedded credentials, custom headers, plugins,
	// tools and external paths from being written to the worker's config.
	for k := range provider {
		switch k {
		case "type", "base_url", "api_key", "display_name", "search_url", "feedback_url", "custom_headers":
		default:
			return empty, errPredictionUnavailable
		}
	}
	if !safePredictionHeaders(provider["custom_headers"]) {
		return empty, errPredictionUnavailable
	}
	for k, v := range model {
		switch k {
		case "provider", "model", "max_context_size", "max_input_size", "max_output_size", "capabilities", "display_name", "reasoning_key", "adaptive_thinking", "beta_api", "support_efforts", "default_effort", "off_effort", "protocol", "name", "aliases":
		default:
			return empty, errPredictionUnavailable
		}
		if _, nested := v.(map[string]any); nested {
			return empty, errPredictionUnavailable
		}
	}
	for k := range kernel.Thinking {
		if k != "enabled" && k != "effort" && k != "keep" {
			return empty, errPredictionUnavailable
		}
	}
	out := map[string]any{
		"default_model": alias,
		"models":        map[string]any{alias: model},
		"providers":     map[string]any{name: map[string]any{"type": kind, "base_url": base, "api_key_env": "KWP_PREDICTION_KEY"}},
	}
	if len(kernel.Thinking) > 0 {
		out["thinking"] = kernel.Thinking
	}
	var config bytes.Buffer
	if toml.NewEncoder(&config).Encode(out) != nil || strings.Contains(config.String(), key) {
		return empty, errPredictionUnavailable
	}
	return predictionRoute{scope: scope, Model: alias, Config: config.String(), Key: key}, nil
}
