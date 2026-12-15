package core

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

func TestProviderPresetsAndCatalogHints(t *testing.T) {
	ids := []string{
		"kimi-code-cn", "kimi-code-global", "deepseek", "zhipu-coding-cn-chat", "zhipu-coding-cn-responses", "zhipu-api-cn", "zai-coding-global-chat", "zai-coding-global-responses", "zai-api-global", "qwen-coding", "qwen-api", "openai", "openrouter", "siliconflow", "volcengine", "moonshot-cn", "moonshot-global", "gemini-openai", "xai", "anthropic",
		"opencode-go", "opencode-zen", "opendesign", "commandcode", "minimax-cn", "minimax-coding-cn", "minimax-global", "minimax-coding-global", "stepfun-cn", "stepfun-plan-cn", "xiaomi-mimo", "xiaomi-mimo-plan-cn", "tencent-tokenhub", "tencent-hunyuan", "baidu-qianfan", "modelscope", "groq", "mistral", "together", "fireworks", "deepinfra", "ollama", "lmstudio",
	}
	providers := Providers()
	got := []string{}
	for index, value := range Rows(providers["presets"]) {
		row := Object(value)
		id := String(row["id"])
		got = append(got, id)
		if _, err := ValidateBaseURL(String(row["baseURL"])); err != nil || (id != "lmstudio" && len(Rows(row["models"])) == 0) {
			t.Fatalf("invalid preset %s: %v", id, err)
		}
		for _, name := range []string{"modelsURL", "sessionHeader", "userAgent", "requiresGateway", "optionalApiKey", "translatesAllTextModels"} {
			if _, ok := row[name]; !ok {
				t.Errorf("preset %s is missing %s", id, name)
			}
		}
		if index >= 19 {
			for _, value := range Rows(row["models"]) {
				model := Object(value)
				for _, field := range []string{"contextWindow", "maxOutputTokens", "tools", "reasoning", "inputModalities", "reasoningEfforts", "source"} {
					if _, ok := model[field]; !ok {
						t.Errorf("%s model %s is missing %s", id, model["id"], field)
					}
				}
			}
		}
	}
	if !slices.Equal(ids, got) {
		t.Fatalf("provider ids = %v", got)
	}
	if len(Rows(providers["modelCatalogHints"])) != len(modelCatalogHints) {
		t.Fatal("providers did not expose catalog hints")
	}
	candidate := Object(Rows(SearchModels("anthropic", "claude-sonnet-4-6")["models"])[0])
	if candidate["upstreamProtocol"] != "anthropic" || !slices.Contains(Rows(candidate["protocols"]), any("chat")) {
		t.Fatalf("missing Anthropic protocol in search: %v", candidate)
	}
}

func TestMergeModelsUsesKnownAndUnknownDefaults(t *testing.T) {
	d := Document{"connections": []any{}, "models": []any{}}
	if err := MergeModels(d, []any{
		Document{"id": "alias", "upstreamModelId": "openai/gpt-5-mini-2025-08-07", "protocol": "responses", "contextWindow": float64(0)},
		Document{"id": "model-a", "protocol": "responses"},
		Document{"id": "gpt-5", "protocol": "responses", "contextWindow": 16000, "tools": false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}
	models, err := protocol.ValidateModelsAny(Rows(d["models"]))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		context int64
		tools   bool
	}{{400000, true}, {131072, true}, {16000, false}} {
		if models[i].ContextWindow != want.context || models[i].Tools == nil || *models[i].Tools != want.tools {
			t.Fatalf("model = %+v; want context %d and tools %v", models[i], want.context, want.tools)
		}
	}
	if _, err := protocol.ValidateModelsAny([]any{Document{"id": "model-a", "protocol": "responses", "contextWindow": 0}}); err == nil {
		t.Fatal("underlying protocol parser accepted a zero context window")
	}
}

func TestModelCatalogHintsExposeMaxOutputTokens(t *testing.T) {
	for _, want := range []struct {
		id    string
		value int
	}{
		{"deepseek-chat", 8192},
		{"deepseek-reasoner", 65536},
		{"deepseek-v4-pro", 384000},
		{"deepseek-v4-flash", 384000},
		{"glm-4.6", 131072},
		{"glm-4.7", 131072},
		{"glm-5", 131072},
		{"glm-5.3-flash", 131072},
		{"glm-5.3", 131072},
		{"qwen3.8-max", 131072},
		{"qwen3.7-plus", 131072},
		{"gpt-4o-mini", 16384},
		{"gpt-4o", 16384},
		{"gpt-4.1-nano", 32768},
		{"gpt-4.1-mini", 32768},
		{"gpt-4.1", 32768},
		{"gpt-5-mini", 128000},
		{"gpt-5", 128000},
		{"claude-3-7-sonnet", 64000},
		{"claude-sonnet-4-5", 64000},
		{"claude-sonnet-4-6", 64000},
		{"claude-sonnet-4", 64000},
		{"claude-opus-4-6", 64000},
		{"claude-opus-4-5", 64000},
		{"claude-opus-4", 32000},
		{"gemini-2.5-pro", 65536},
		{"gemini-2.5-flash-lite", 65536},
		{"gemini-2.5-flash", 65536},
		{"gemini-3-pro-preview", 65536},
		{"gemini-3-flash-preview", 65536},
		{"gemini-3.1-pro-preview", 65536},
	} {
		hint := modelCatalogHint(Document{"id": want.id})
		if hint == nil || hint.MaxOutputTokens != want.value {
			t.Fatalf("%s maxOutputTokens = %v; want %d", want.id, hint, want.value)
		}
	}
	for _, id := range []string{"k3", "k3-256k", "glm-4.5", "glm-4.5-air", "gpt-5-nano", "o3", "o4-mini", "qwen-max", "grok-4", "kimi-k2.5", "model-a"} {
		if hint := modelCatalogHint(Document{"id": id}); hint != nil && hint.MaxOutputTokens != 0 {
			t.Fatalf("%s invented maxOutputTokens %d", id, hint.MaxOutputTokens)
		}
	}
	for _, value := range Rows(Providers()["modelCatalogHints"]) {
		row := Object(value)
		switch String(row["id"]) {
		case "gpt-4o":
			if row["maxOutputTokens"] != float64(16384) {
				t.Fatalf("providers gpt-4o maxOutputTokens = %v", row["maxOutputTokens"])
			}
		case "k3":
			if _, ok := row["maxOutputTokens"]; ok {
				t.Fatalf("providers k3 published maxOutputTokens %v", row["maxOutputTokens"])
			}
		}
	}
}

func TestMergeModelsFillsKnownMaxOutputTokens(t *testing.T) {
	d := Document{"connections": []any{}, "models": []any{}}
	if err := MergeModels(d, []any{
		Document{"id": "gpt-4o", "protocol": "responses"},
		Document{"id": "gpt-5", "protocol": "responses", "maxOutputTokens": 4096},
		Document{"id": "model-a", "protocol": "responses"},
		Document{"id": "deepseek-chat", "protocol": "responses", "maxOutputTokens": 0},
	}); err != nil {
		t.Fatal(err)
	}
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}
	models, err := protocol.ValidateModelsAny(Rows(d["models"]))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{16384, 4096, 0, 8192} {
		got := models[i].MaxOutputTokens
		if want == 0 {
			if got != nil {
				t.Fatalf("%s maxOutputTokens = %d; want unset", models[i].ID, *got)
			}
			continue
		}
		if got == nil || *got != want {
			t.Fatalf("%s maxOutputTokens = %v; want %d", models[i].ID, got, want)
		}
	}
}

func TestBudgetCatalogPricingRespectsCurrencyAndManualPrices(t *testing.T) {
	d := Document{"models": []any{
		Document{"id": "aliased", "upstreamModelId": "openai/gpt-4.1-mini"},
		Document{"id": "model-a"}, Document{"id": "gpt-test"}, Document{"id": "gpt-5-test"},
		Document{"id": "gpt-4o", "pricing": map[string]any{"inputPerMillion": 9, "outputPerMillion": 10}},
		Document{"id": "qwen-plus"},
	}}
	if err := MergeBudget(d, map[string]any{"currency": "USD", "enabled": true, "serialize": true}); err != nil {
		t.Fatal(err)
	}
	budget := Object(d["budget"])
	if budget["timeZone"] != time.Local.String() || budget["serialize"] != true {
		t.Fatal(budget)
	}
	prices, err := PriceTable(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"model-a", "gpt-test", "gpt-5-test", "qwen-plus"} {
		if prices.Has(id) {
			t.Fatalf("price was assigned to %s", id)
		}
	}
	if !prices.Has("aliased") || !prices.Has("gpt-4o") {
		t.Fatal("price table missing an upstream alias or inline price")
	}
	collected, err := modelPrices(Rows(d["models"]), "USD")
	if err != nil || *collected["aliased"].InputPerMillion != 0.40 || *collected["gpt-4o"].InputPerMillion != 9 {
		t.Fatalf("prices = %v (%v)", collected, err)
	}
	if err := MergeBudget(d, map[string]any{"currency": "CNY", "enabled": true}); err != nil {
		t.Fatal(err)
	}
	prices, err = PriceTable(d)
	if err != nil || !prices.Has("qwen-plus") || prices.Has("aliased") || !prices.Has("gpt-4o") {
		t.Fatalf("CNY price table = %v (%v)", prices, err)
	}
}

func TestLatestModelFamiliesResolveVendorAliases(t *testing.T) {
	for _, tc := range []struct {
		id, family string
		output     int
	}{
		{"deepseek/deepseek-v4.1-flash-1017", "deepseek-v4.1-flash", 384000},
		{"moonshotai/kimi-k3.1-pro-highspeed", "kimi-k3.1-pro", 1048576},
		{"MiniMaxAI/MiniMax-M2.7-highspeed", "minimax-m2.7", 131072},
		{"MiniMaxAI/MiniMax-M3.1-Flash-fast", "minimax-m3.1-flash", 524288},
		{"xiaomi/MiMo-V2.6-Pro-UltraSpeed", "mimo-v2.6-pro", 131072},
		{"stepfun/step-3.5-flash-2603", "step-3.5-flash", 256000},
		{"tencent/hy4-preview", "hy4", 65536},
		{"zhipu/glm-5.3-flashx", "glm-5.3-flash", 131072},
		{"openai/gpt-6.2-astra-2026-10-15", "gpt-6.2-astra", 128000},
		{"anthropic/claude-haiku-5-5-2026-10-07", "claude-haiku-5-5", 128000},
		{"google/gemini-4-neon-preview", "gemini-4-neon", 65536},
		{"mistral/mistral-large-4-2610", "mistral-large-4-0", 262144},
		{"k3.1-pro", "kimi-k3.1-pro", 1048576},
		{"k3.1-pro-highspeed", "kimi-k3.1-pro", 1048576},
		{"kimi-k3-1-pro-261024", "kimi-k3.1-pro", 1048576},
		{"z-ai/glm-5.4", "glm-5.4", 131072},
		{"glm-5-4-261123", "glm-5.4", 131072},
		{"minimax/minimax-m4", "minimax-m4", 262144},
		{"qwen/qwen4-max", "qwen4-max", 262144},
		{"qwen/qwen4-35b-a3b", "qwen4-35b-a3b", 262144},
		{"stepfun/step-5", "step-5", 65536},
		{"tencent/hy4-flash", "hy4-flash", 65536},
		{"anthropic/claude-fable-5.2", "claude-fable-5-2", 128000},
		{"anthropic/claude-opus-5.5", "claude-opus-5-5", 128000},
		{"anthropic/claude-sonnet-5.5", "claude-sonnet-5-5", 128000},
		{"google/gemini-4-hydrogen", "gemini-4-hydrogen", 65536},
		{"google/gemini-4-carbon", "gemini-4-carbon", 65536},
		{"doubao-seed-2-1-pro-260915", "doubao-seed-2-1-pro", 262144},
		{"deepseek-v4.1-flash-ultra-fast", "deepseek-v4.1-flash", 384000},
		{"deepseek-v4-1-flash-261017", "deepseek-v4.1-flash", 384000},
		{"amazon-ergo-1.0", "amazon-ergo-1.0", 131072},
		{"longcat-2.5", "longcat-2.5", 262144},
	} {
		hint := modelCatalogHint(Document{"upstreamModelId": tc.id})
		if hint == nil || hint.ID != tc.family || hint.MaxOutputTokens != tc.output {
			t.Errorf("%s: hint = %+v", tc.id, hint)
		}
	}
}

func TestProviderPresetsExposeLatestKimiCodeOpenCodeAndProtocols(t *testing.T) {
	presetModelIDs := func(presetID string) []string {
		p := Preset(presetID)
		if p == nil {
			t.Fatalf("missing preset %s", presetID)
		}
		var out []string
		for _, v := range Rows(p["models"]) {
			out = append(out, String(Object(v)["id"]))
		}
		return out
	}
	for _, pid := range []string{"kimi-code-cn", "kimi-code-global"} {
		ids := presetModelIDs(pid)
		if !slices.Contains(ids, "k3.1-pro") || !slices.Contains(ids, "k3.1-pro-highspeed") {
			t.Fatalf("%s missing K3.1 Pro models: %v", pid, ids)
		}
	}
	goIDs := presetModelIDs("opencode-go")
	for _, want := range []string{"glm-5.4", "minimax-m4", "qwen4-max", "step-5", "hy4-flash", "kimi-k3.1-pro", "deepseek-v4.1-flash"} {
		if !slices.Contains(goIDs, want) {
			t.Errorf("opencode-go missing %s (got %v)", want, goIDs)
		}
	}
	zenIDs := presetModelIDs("opencode-zen")
	for _, want := range []string{"deepseek-v4.1-flash-ultra-fast", "gpt-6.2-astra", "gpt-6.2-sol", "claude-fable-5-2", "claude-opus-5-5", "claude-sonnet-5-5", "gemini-4-neon", "kimi-k3.1-pro"} {
		if !slices.Contains(zenIDs, want) {
			t.Errorf("opencode-zen missing %s (got %v)", want, zenIDs)
		}
	}
	for _, id := range zenIDs {
		if id == "big-pickle" || strings.HasSuffix(id, "-free") {
			t.Errorf("opencode-zen preset should not recommend OpenCode-only free model %s", id)
		}
	}
	for _, pid := range []string{"xai", "volcengine"} {
		protos := PresetProtocols(Preset(pid))
		if !slices.Equal(protos, []string{"chat", "responses"}) {
			t.Errorf("%s protocols = %v; want [chat responses]", pid, protos)
		}
	}
}

func TestProvidersJSONMenuAndDetailsStayInSyncWithPresets(t *testing.T) {
	var doc Document
	if err := json.Unmarshal(providersJSON, &doc); err != nil {
		t.Fatal(err)
	}
	presetByID := map[string]map[string]any{}
	for _, v := range Rows(doc["presets"]) {
		p := Object(v)
		presetByID[String(p["id"])] = p
	}
	menu := Object(doc["menu"])
	for _, fv := range Rows(menu["families"]) {
		for _, rv := range Rows(Object(fv)["regions"]) {
			for _, pv := range Rows(Object(rv)["plans"]) {
				for _, vv := range Rows(Object(pv)["variants"]) {
					v := Object(vv)
					pid := String(v["presetId"])
					p := presetByID[pid]
					if p == nil {
						t.Fatalf("menu references unknown preset %s", pid)
					}
					if String(v["baseURL"]) != String(p["baseURL"]) {
						t.Errorf("menu %s baseURL = %q; preset = %q", pid, v["baseURL"], p["baseURL"])
					}
					if !slices.Equal(PresetProtocols(v), PresetProtocols(p)) {
						t.Errorf("menu %s protocols = %v; preset = %v", pid, v["protocols"], p["protocols"])
					}
					if int(v["modelCount"].(float64)) != len(Rows(p["models"])) {
						t.Errorf("menu %s modelCount = %v; preset len = %d", pid, v["modelCount"], len(Rows(p["models"])))
					}
				}
			}
		}
	}
	details := Object(doc["details"])
	for pid, dv := range details {
		p := presetByID[pid]
		if p == nil {
			t.Fatalf("details references unknown preset %s", pid)
		}
		d := Object(dv)
		if String(d["baseURL"]) != String(p["baseURL"]) {
			t.Errorf("details %s baseURL = %q; preset = %q", pid, d["baseURL"], p["baseURL"])
		}
		if !slices.Equal(PresetProtocols(d), PresetProtocols(p)) {
			t.Errorf("details %s protocols = %v; preset = %v", pid, d["protocols"], p["protocols"])
		}
		var detailIDs, presetIDs []string
		for _, m := range Rows(d["models"]) {
			detailIDs = append(detailIDs, String(Object(m)["upstreamModelId"]))
		}
		for _, m := range Rows(p["models"]) {
			presetIDs = append(presetIDs, String(Object(m)["id"]))
		}
		if !slices.Equal(detailIDs, presetIDs) {
			t.Errorf("details %s model IDs = %v; preset = %v", pid, detailIDs, presetIDs)
		}
	}
}
