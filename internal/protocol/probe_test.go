package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeFallsBackAndClosesStreamingAfterFirstFrame(t *testing.T) {
	closed := make(chan struct{})
	var chatAttempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("missing bearer authentication")
		}
		switch r.URL.Path {
		case "/models":
			http.NotFound(w, r)
		case "/responses":
			var request map[string]any
			_ = json.NewDecoder(r.Body).Decode(&request)
			if request["input"] != "ping" || request["max_output_tokens"] != float64(16) {
				t.Errorf("Responses request = %v", request)
			}
			http.NotFound(w, r)
		case "/chat/completions":
			chatAttempts.Add(1)
			var request map[string]any
			_ = json.NewDecoder(r.Body).Decode(&request)
			if request["stream"] != true {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, `{"error":{"message":"stream must be true"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, ": keepalive\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"pong\"}}]}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(closed)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := Probe(ctx, ProbeRequest{BaseURL: server.URL, APIKey: "synthetic", Model: "openai/gpt-5-codex", Protocol: "auto"})
	if !result.OK || result.Catalog.Supported || result.DetectedProtocol != "chat" || chatAttempts.Load() != 2 || !slices.Equal(result.TriedProtocols, []string{"responses", "chat"}) {
		t.Fatalf("result = %+v, chat attempts = %d", result, chatAttempts.Load())
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("probe left the successful SSE response open")
	}
}

func TestProbeStopsOnAuthorizationAndRedactsDetails(t *testing.T) {
	const key = "secret-synthetic-123"
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `{"error":{"message":%q}}`, key+" "+strings.Repeat("错误", 150))
	}))
	defer server.Close()
	result := Probe(context.Background(), ProbeRequest{BaseURL: server.URL, APIKey: key, Model: "gpt-5"})
	body, _ := json.Marshal(result)
	if result.OK || result.Reason != "probe_unauthorized" || result.HTTPStatus != 403 || attempts.Load() != 1 || len([]rune(result.Detail)) != 200 || strings.Contains(string(body), key) {
		t.Fatalf("result = %+v, attempts = %d", result, attempts.Load())
	}
}

func TestProbeRefusesRedirectsWithoutReplayingCredentials(t *testing.T) {
	var called atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called.Store(true) }))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	result := Probe(context.Background(), ProbeRequest{BaseURL: redirector.URL, APIKey: "synthetic", Model: "custom", Protocol: "chat"})
	if result.OK || result.HTTPStatus != 307 || called.Load() || !slices.Equal(result.TriedProtocols, []string{"chat"}) {
		t.Fatalf("result = %+v, redirected = %v", result, called.Load())
	}
}

func TestProbeEmptyDirectoryAndDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Error(r.URL.Path)
		}
		if r.Header.Get("Authorization") == "Bearer fast" {
			_, _ = fmt.Fprint(w, `{"data":[]}`)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	result := Probe(context.Background(), ProbeRequest{BaseURL: server.URL, APIKey: "fast", PresetID: "openai"})
	if !result.OK || !result.Catalog.Supported || result.DetectedProtocol != "responses" || len(result.TriedProtocols) != 0 {
		t.Fatalf("directory-only result = %+v", result)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	result = Probe(ctx, ProbeRequest{BaseURL: server.URL, APIKey: "slow", Model: "sample"})
	if result.OK || result.Reason != "probe_timeout" {
		t.Fatalf("timeout result = %+v", result)
	}
}

func TestProbeUsesPresetDirectoryAndProviderHeaders(t *testing.T) {
	var gets, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "KimiWorkPlus/test" {
			t.Errorf("User-Agent = %q", r.UserAgent())
		}
		switch r.URL.Path {
		case "/directory/models":
			gets.Add(1)
			if r.Header.Get("x-opencode-session") != "" {
				t.Error("catalog received an inference session")
			}
			_, _ = fmt.Fprint(w, `{"data":[{"id":"vector","type":"embedding"},{"id":"nested","type":"chat","go":{"featured":true},"limit":{"context":1000000,"output":65536},"capabilities":{"tools":{"supported":true},"reasoning":{"supported":true,"effort":["low","max"]}},"api":{"interactions":{}},"modalities":{"input":["text","image/jpeg","image/webp"]}}]}`)
		case "/wire/chat/completions":
			posts.Add(1)
			if r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("x-opencode-session") != "ses_kwp_probe" {
				t.Errorf("inference headers = %v", r.Header)
			}
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	request := ProbeRequest{BaseURL: server.URL + "/wire/", ModelsURL: server.URL + "/directory/models", PresetID: "opencode-go", Protocol: "chat",
		SessionHeader: "x-opencode-session", UserAgent: "KimiWorkPlus/test", PublicModels: true, CatalogProtocols: []string{"chat", "responses"}, TranslatesAllTextModels: true}
	public := Probe(t.Context(), request)
	if public.OK || public.Reason != "probe_missing_key" || !public.Catalog.Supported || posts.Load() != 0 || gets.Load() != 1 {
		t.Fatalf("anonymous catalog probe = %+v, GETs %d, POSTs %d", public, gets.Load(), posts.Load())
	}
	request.APIKey = "fixture"
	result := Probe(t.Context(), request)
	if !result.OK || !result.Catalog.ModelFound || result.TestedModel != "nested" || len(result.Catalog.Models) != 1 || posts.Load() != 1 || gets.Load() != 2 {
		t.Fatalf("keyed probe = %+v, GETs %d, POSTs %d", result, gets.Load(), posts.Load())
	}
	model := result.Catalog.Models[0]
	if model.ID != "nested" || !model.Featured || model.ContextWindow != 1000000 || model.MaxOutputTokens != 65536 || model.Tools == nil || !*model.Tools || model.Reasoning == nil || !*model.Reasoning || !slices.Equal(model.Protocols, []string{"chat", "responses"}) || !slices.Equal(model.InputModalities, []string{"text", "image"}) || !slices.Equal(model.ReasoningEfforts, []string{"low", "max"}) {
		t.Fatalf("probe catalog capability row = %+v", model)
	}
}

func TestProbeRejectsCrossOriginCatalogOverride(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("foreign directory was contacted")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer foreign.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wire/models" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Errorf("fallback directory request: %s %v", r.URL.Path, r.Header)
		}
		_, _ = fmt.Fprint(w, `{"data":[]}`)
	}))
	defer server.Close()
	request := ProbeRequest{BaseURL: server.URL + "/wire", ModelsURL: foreign.URL + "/directory/models", PublicModels: true, APIKey: "fixture"}
	if result := Probe(t.Context(), request); !result.OK || !result.Catalog.Supported {
		t.Fatalf("fallback directory = %+v", result)
	}
	request.APIKey = ""
	request.OptionalAPIKey = true
	request.BaseURL = "https://nonloopback.invalid/v1"
	if result := Probe(t.Context(), request); result.Reason != "probe_missing_key" {
		t.Fatalf("remote key exemption = %+v", result)
	}
}

func TestProbeCatalogReturnsFullSortedListAndSkipsFreeDefaultModel(t *testing.T) {
	var testedModel string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			rows := make([]map[string]any, 0, 85)
			rows = append(rows, map[string]any{
				"id":           "big-pickle",
				"type":         "chat",
				"release_date": "2025-10-17",
				"cost":         map[string]any{"text": map[string]any{"input": map[string]any{"price": 0}, "output": map[string]any{"price": 0}}},
			})
			for i := 1; i < 80; i++ {
				rows = append(rows, map[string]any{
					"id":           fmt.Sprintf("legacy-%02d", i),
					"type":         "chat",
					"release_date": "2026-01-15",
					"cost":         map[string]any{"text": map[string]any{"input": map[string]any{"price": 1.0}, "output": map[string]any{"price": 2.0}}},
				})
			}
			rows = append(rows,
				map[string]any{
					"id":           "latest-free",
					"type":         "chat",
					"release_date": "2026-12-06",
					"cost":         map[string]any{"text": map[string]any{"input": map[string]any{"price": 0}, "output": map[string]any{"price": 0}}},
				},
				map[string]any{
					"id":           "latest-paid",
					"type":         "chat",
					"release_date": "2026-12-05",
					"cost":         map[string]any{"text": map[string]any{"input": map[string]any{"price": 1.4}, "output": map[string]any{"price": 4.4}}},
				},
				map[string]any{
					"id":           "featured-free",
					"type":         "chat",
					"go":           map[string]any{"featured": true},
					"release_date": "2026-12-06",
					"cost":         map[string]any{"text": map[string]any{"input": map[string]any{"price": 0}, "output": map[string]any{"price": 0}}},
				},
				map[string]any{
					"id":           "featured-paid",
					"type":         "chat",
					"go":           map[string]any{"featured": true},
					"release_date": "2026-12-03",
					"cost":         map[string]any{"text": map[string]any{"input": map[string]any{"price": 1.4}, "output": map[string]any{"price": 4.4}}},
				},
				map[string]any{
					"id":           "featured-older",
					"type":         "chat",
					"go":           map[string]any{"featured": true},
					"release_date": "2026-10-23",
					"cost":         map[string]any{"text": map[string]any{"input": map[string]any{"price": 2.0}, "output": map[string]any{"price": 10.0}}},
				},
			)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
		case "/v1/chat/completions":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			testedModel, _ = payload["model"].(string)
			_, _ = fmt.Fprint(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	result := Probe(t.Context(), ProbeRequest{BaseURL: server.URL + "/v1", APIKey: "fixture", Protocol: "chat"})
	if !result.OK || result.Catalog.ModelCount != 85 || len(result.Catalog.Models) != 85 {
		t.Fatalf("large catalog was truncated or failed: ok=%v count=%d len=%d", result.OK, result.Catalog.ModelCount, len(result.Catalog.Models))
	}
	gotTop := []string{
		result.Catalog.Models[0].ID,
		result.Catalog.Models[1].ID,
		result.Catalog.Models[2].ID,
		result.Catalog.Models[3].ID,
		result.Catalog.Models[4].ID,
	}
	wantTop := []string{"featured-free", "featured-paid", "featured-older", "latest-free", "latest-paid"}
	if !slices.Equal(gotTop, wantTop) {
		t.Fatalf("catalog top order = %v; want %v", gotTop, wantTop)
	}
	if result.TestedModel != "featured-paid" || testedModel != "featured-paid" || !result.Catalog.ModelFound {
		t.Fatalf("default probe did not skip free model: tested=%q upstream=%q found=%v", result.TestedModel, testedModel, result.Catalog.ModelFound)
	}
}

func TestProbeDefaultModelSkipsOpenRouterZeroPricingAndFallsBackWhenAllFree(t *testing.T) {
	var tested string
	onlyFree := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			if onlyFree {
				_, _ = fmt.Fprint(w, `{"data":[{"id":"demo:free","created":1796352012,"pricing":{"prompt":"0","completion":"0"}}]}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"data":[
				{"id":"older-paid","created":1796000000,"pricing":{"prompt":"0.000001","completion":"0.000002"}},
				{"id":"stealth/zero-cost","created":1796352012,"pricing":{"prompt":"0","completion":"0"}},
				{"id":"newer-paid","created":1796350868,"pricing":{"prompt":"0.0000008","completion":"0.0000031"}}
			]}`)
		case "/chat/completions":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			tested, _ = payload["model"].(string)
			_, _ = fmt.Fprint(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	res := Probe(t.Context(), ProbeRequest{BaseURL: server.URL, APIKey: "fixture", Protocol: "chat"})
	if !res.OK || res.TestedModel != "newer-paid" || tested != "newer-paid" || res.Catalog.Models[0].ID != "stealth/zero-cost" || res.Catalog.Models[1].ID != "newer-paid" {
		t.Fatalf("openrouter-style probe = %+v, tested=%q", res, tested)
	}
	onlyFree = true
	res = Probe(t.Context(), ProbeRequest{BaseURL: server.URL, APIKey: "fixture", Protocol: "chat"})
	if !res.OK || res.TestedModel != "demo:free" || tested != "demo:free" {
		t.Fatalf("all-free fallback probe = %+v, tested=%q", res, tested)
	}
}

func TestProbePreservesPaymentRequiredAndRespectsCatalogProtocols(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/models":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"MiniMax-M3.1-Flash"}]}`)
		case "/v1/chat/completions":
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = fmt.Fprint(w, `{"error":{"message":"insufficient balance (1008)"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `404 page not found`)
		}
	}))
	defer server.Close()

	res := Probe(t.Context(), ProbeRequest{
		BaseURL:          server.URL + "/v1",
		APIKey:           "fixture",
		Model:            "MiniMax-M3.1-Flash",
		Protocol:         "auto",
		CatalogProtocols: []string{ProtocolChat, ProtocolResponses},
	})
	if res.OK || res.HTTPStatus != http.StatusPaymentRequired || !strings.Contains(res.Detail, "insufficient balance") {
		t.Fatalf("402 probe was masked: %+v (paths=%v)", res, paths)
	}
	if slices.Contains(paths, "/v1/messages") || slices.Contains(res.TriedProtocols, ProtocolAnthropic) {
		t.Fatalf("probe ignored CatalogProtocols and hit anthropic: paths=%v tried=%v", paths, res.TriedProtocols)
	}
	if !slices.Equal(res.TriedProtocols, []string{ProtocolChat}) {
		t.Fatalf("402 did not short-circuit fallback: tried=%v", res.TriedProtocols)
	}
}

func TestProbePrefersBadRequestOverTrailingNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			http.NotFound(w, r)
		case "/v1/chat/completions":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":{"message":"model not supported for this key"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `404 page not found`)
		}
	}))
	defer server.Close()

	res := Probe(t.Context(), ProbeRequest{BaseURL: server.URL + "/v1", APIKey: "fixture", Model: "custom-model", Protocol: "auto"})
	if res.OK || res.HTTPStatus != http.StatusBadRequest || !strings.Contains(res.Detail, "model not supported") {
		t.Fatalf("400 error was overwritten by trailing 404: %+v", res)
	}
}
