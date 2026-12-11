package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

func TestDiscoveryDeclarationsAndMetadata(t *testing.T) {
	p := []string{"chat", "responses"}
	for _, tc := range []struct {
		raw  string
		want int
	}{{`{}`, 2}, {`{"protocols":[]}`, 0}, {`{"api_capabilities":{}}`, 0}, {`{"api_capabilities":{"chat":false,"responses":true}}`, 1}, {`{"api_capabilities":{"chat":"unknown","responses":null}}`, 0}, {`{"protocols":["chat"],"api_capabilities":{"chat":false}}`, 1}} {
		var row map[string]any
		_ = json.Unmarshal([]byte(tc.raw), &row)
		if got := protocol.CatalogProtocols(row, p, false); len(got) != tc.want {
			t.Errorf("%s: %v", tc.raw, got)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/models" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"vendor-model","api_capabilities":{"chat":false,"responses":true},"context_window":100000,"max_output_tokens":5000,"tools":false,"reasoning":true,"input_modalities":["text","image"],"reasoning_efforts":["low","high"],"aliases":["nickname"]},{"id":"magpie-model","reasoning":true,"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"max"}]}]}`))
	}))
	defer server.Close()
	result, e := Discover(context.Background(), server.URL, "synthetic", "openai")
	if e != nil {
		t.Fatal(e)
	}
	if result["state"] != "passed" {
		t.Fatal(result)
	}
	model := Object(Rows(result["models"])[0])
	if model["tools"] != false || len(Rows(model["protocols"])) != 1 || len(Rows(model["inputModalities"])) != 2 {
		t.Fatal(model)
	}
	magpie := Object(Rows(result["models"])[1])
	efforts := Rows(magpie["reasoningEfforts"])
	if len(efforts) != 3 || efforts[0] != "low" || efforts[1] != "high" || efforts[2] != "max" {
		t.Fatalf("Magpie reasoning levels were not preserved: %v", magpie)
	}
	searched := SearchCatalog(Preset("openai"), result, "nickname")
	if Object(Rows(searched["models"])[0])["id"] != "vendor-model" {
		t.Fatal(searched)
	}
}
func TestSearchPreservesExplicitNegatives(t *testing.T) {
	p := map[string]any{"models": []any{map[string]any{"id": "alpha", "tools": true, "contextWindow": 100000, "protocols": []any{"chat"}, "aliases": []any{"first"}}}, "source": map[string]any{"url": "https://example.invalid/docs", "checkedAt": "2026-11-10"}}
	result := SearchCatalog(p, Document{"models": []any{map[string]any{"id": "alpha", "tools": false, "protocols": []any{}, "aliases": []any{"second"}}}, "sourceURL": "https://example.invalid/v1/models"}, "second")
	m := Object(Rows(result["models"])[0])
	if m["tools"] != false || len(Rows(m["protocols"])) != 0 || Object(m["metadataSource"])["kind"] != "preset" {
		t.Fatal(m)
	}
}

func TestOpenCodeDirectoryNestedCapabilities(t *testing.T) {
	rows, ok := protocol.DecodeCatalog([]byte(`{"data":[
		{"id":"repeat","type":"decision"},
		{"id":"repeat","type":" ChAt ","go":{"featured":true},"modalities":{"input":["image/webp","image/jpeg","text","image/png","image/gif","video/mp4","image"]},"limit":{"context":1000000,"output":384000},"capabilities":{"tools":{"supported":true},"reasoning":{"supported":true,"effort":["low","max","low","INVALID"]}},"api":{"messages":{}},"recommended_api":"messages"},
		{"id":"second","featured":true,"max_output_tokens":8000,"limit":{"context":16384,"output":16000},"capabilities":{"toolcall":true,"reasoning":false},"modalities":{"input":["text","audio/wav"]},"api":{"chat-completions":{},"responses":false}},
		{"id":"vector","type":"embedding"},{"id":"audio","type":"audio"},{"id":"image","type":"image"},{"id":"moderation","type":"moderation"},{"id":"rerank","type":"rerank"}
	]}`))
	if !ok {
		t.Fatal("directory could not be decoded")
	}
	const endpoint = "https://opencode.ai/inference/go/v1/models"
	models := ParseDiscovered(rows, "opencode-go", endpoint, "2026-11-29T01:02:03Z")
	if len(models) != 2 {
		t.Fatalf("non-chat types entered catalog: %v", models)
	}
	first := Object(models[0])
	if first["id"] != "repeat" || first["tools"] != true || first["reasoning"] != true || first["featured"] != true || first["contextWindow"] != float64(1000000) || first["maxOutputTokens"] != float64(384000) {
		t.Fatalf("nested capabilities = %v", first)
	}
	if !slices.Equal(Rows(first["protocols"]), []any{"chat", "responses"}) || !slices.Equal(Rows(first["inputModalities"]), []any{"text", "image", "video"}) || !slices.Equal(Rows(first["reasoningEfforts"]), []any{"low", "max"}) || Object(first["source"])["url"] != endpoint {
		t.Fatalf("protocols, modalities, efforts or source = %v", first)
	}
	second := Object(models[1])
	if second["tools"] != true || second["reasoning"] != false || second["featured"] != true || second["contextWindow"] != float64(16384) || second["maxOutputTokens"] != float64(8000) || !slices.Equal(Rows(second["inputModalities"]), []any{"text"}) {
		t.Fatalf("mixed flat and nested fields = %v", second)
	}
	standard := ParseDiscovered(rows, "openai", endpoint, "2026-11-29")
	if len(Rows(Object(standard[0])["protocols"])) != 0 || !slices.Equal(Rows(Object(standard[1])["protocols"]), []any{"chat"}) {
		t.Fatalf("non-translating preset widened protocols: %v", standard)
	}
	for _, preset := range []string{"opencode-zen", "opendesign"} {
		first := Object(ParseDiscovered(rows[:2], preset, endpoint, "2026-11-29")[0])
		if !slices.Equal(Rows(first["protocols"]), []any{"chat", "responses"}) {
			t.Errorf("%s dropped translation protocols: %v", preset, first)
		}
	}
}

func TestDiscoveryUsesAlternateDirectoryOnlyForMatchingPreset(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/directory/models":
			if r.Header.Get("Authorization") != "" || r.UserAgent() != "KimiWorkPlus" {
				t.Errorf("public directory authorization = %q, agent = %q", r.Header.Get("Authorization"), r.UserAgent())
			}
			_, _ = w.Write([]byte(`{"models":[{"id":"alternate","type":"chat"}]}`))
		case "/custom/models":
			if r.Header.Get("Authorization") != "Bearer fixture-key" {
				t.Error("custom directory was missing its key")
			}
			_, _ = w.Write([]byte(`[{"id":"custom"}]`))
		default:
			t.Errorf("unexpected directory %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	raw := fmt.Appendf(nil, `{"presets":[{"id":"open-catalog","baseURL":%q,"modelsURL":%q,"userAgent":"KimiWorkPlus","publicModels":true}]}`, server.URL+"/wire/", server.URL+"/directory/models")
	SetProvidersOverride(raw, nil)
	t.Cleanup(func() { SetProvidersOverride(nil, nil) })
	for _, tc := range []struct{ base, key, id, path string }{
		{"/wire/", "", "alternate", "/directory/models"},
		{"/custom", "fixture-key", "custom", "/custom/models"},
	} {
		result, err := Discover(context.Background(), server.URL+tc.base, tc.key, "open-catalog")
		if err != nil || result["state"] != "passed" || result["sourceURL"] != server.URL+tc.path || Object(Rows(result["models"])[0])["id"] != tc.id {
			t.Fatalf("%s: discovery = %v, err = %v", tc.base, result, err)
		}
	}
	if _, err := Discover(context.Background(), server.URL+"/custom", "", "open-catalog"); !errors.Is(err, protocol.ErrInvalidAPIKey) {
		t.Fatalf("custom base received public credential exemption: %v", err)
	}
	if _, public := PresetModelsURL("https://unrelated.invalid/v1", Preset("open-catalog")); public {
		t.Fatal("different host received public credential exemption")
	}
}

func TestSetProvidersOverrideUsesImmutableSnapshot(t *testing.T) {
	t.Cleanup(func() { SetProvidersOverride(nil, nil) })
	providers := []byte(`{"presets":[{"id":"override","baseURL":"https://fixture.invalid/v1","protocols":["chat"]}]}`)
	hints := []ModelCatalogHint{{ID: "override-model", Patterns: []string{"override-model*"}, ContextWindow: 64000, MaxOutputTokens: 8000, Tools: true, InputModalities: []string{"text"}}}
	SetProvidersOverride(providers, hints)
	providers[0] = 'X'
	hints[0].Patterns[0] = "mutated"
	hints[0].InputModalities[0] = "mutated"
	doc := Providers()
	Object(Rows(doc["presets"])[0])["id"] = "mutated"
	Object(Rows(doc["modelCatalogHints"])[0])["contextWindow"] = -1
	preset := Preset("override")
	if preset == nil || Preset("openai") != nil {
		t.Fatalf("override preset not used: %v", preset)
	}
	if hint := modelCatalogHint(Document{"id": "vendor/override-model-version"}); hint == nil || hint.ContextWindow != 64000 || hint.MaxOutputTokens != 8000 || hint.InputModalities[0] != "text" {
		t.Fatalf("override model hint = %v", hint)
	}
	rows := []any{map[string]any{"id": "model"}}
	if model := Object(ParseDiscovered(rows, "override", "https://fixture.invalid/v1/models", "2026-11-29")[0]); !slices.Equal(Rows(model["protocols"]), []any{"chat"}) {
		t.Fatalf("discover ignored override: %v", model)
	}
	SetProvidersOverride([]byte(`{"presets":null}`), nil)
	if Preset("override") == nil {
		t.Fatal("invalid override replaced the current one")
	}
	SetProvidersOverride(nil, nil)
	if Preset("override") != nil || Preset("openai") == nil || modelCatalogHint(Document{"id": "override-model"}) != nil {
		t.Fatal("nil did not restore the embedded catalog")
	}
}

func TestProviderOverridePublishesPresetAndHintsTogether(t *testing.T) {
	t.Cleanup(func() { SetProvidersOverride(nil, nil) })
	presets := []byte(`{"presets":[{"id":"override"}]}`)
	hints := []ModelCatalogHint{{ID: "override", Patterns: []string{"override"}}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20 {
			SetProvidersOverride(presets, hints)
			SetProvidersOverride(nil, nil)
		}
	}()
	for range 20 {
		doc := Providers()
		presets := Rows(doc["presets"])
		hints := Rows(doc["modelCatalogHints"])
		if len(presets) == 0 || len(hints) == 0 || (Object(presets[0])["id"] == "override") != (Object(hints[0])["id"] == "override") {
			t.Error("presets and hints were read from different snapshots")
			break
		}
	}
	<-done
}
