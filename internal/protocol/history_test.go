package protocol

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatewayForwardsKimiHistoryWithoutForeignThinking(t *testing.T) {
	const assistantContent = `"reasoning_content":"kimi-private","reasoning_details":[{"text":"kimi-private"}],"reasoning":"kimi-private", "content":[{"type":"thinking","thinking":"kimi-private"},%s]`
	chat := `{"model":"switch-to","reasoning_effort":"high","messages":[{"role":"user","content":"original request"},{"role":"assistant",` + strings.Replace(assistantContent, "%s", `{"type":"text","text":"visible text"}`, 1) + `,"tool_calls":[{"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{\"n\":1}"}}]},{"role":"tool","tool_call_id":"call_a","content":"tool answer"},{"role":"user","content":"follow up"},{"role":"assistant","reasoning_content":"active thought","reasoning_details":[{"text":"active details"}],"reasoning":"active reasoning","content":[{"type":"thinking","thinking":"kimi-private"}],"tool_calls":[{"id":"call_b","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_b","content":"active result"}]}`
	responses := `{"model":"switch-to","reasoning":{"effort":"high"},"input":[{"role":"user","content":"original request"},{"type":"message","role":"assistant",` + strings.Replace(assistantContent, "%s", `{"type":"output_text","text":"visible text"}`, 1) + `},{"type":"thinking","thinking":"kimi-private"},{"summary":[{"type":"summary_text","text":"kimi-private"}],"type":"reasoning"},{"type":"reasoning","id":"","encrypted_content":false,"summary":[{"type":"summary_text","text":"kimi-private"}]},{"type":"reasoning","id":"msg_1_item_1","summary":[{"type":"summary_text","text":"kimi-private"}]},{"type":"reasoning","id":"anthropic_item_0","summary":[{"type":"summary_text","text":"kimi-private"}]},{"type":"reasoning","id":"rs_native","summary":[]},{"type":"reasoning","summary":[],"encrypted_content":"native-encrypted"},{"type":"reasoning","id":"msg_1_item_2","summary":[],"encrypted_content":"native-encrypted-synthetic-id"},{"type":"function_call","call_id":"call_a","name":"lookup","arguments":"{\"n\":1}"},{"type":"function_call_output","call_id":"call_a","output":"tool answer"},{"role":"user","content":"follow up"}]}`
	for _, tc := range []struct {
		name, route, path, upstreamPath, payload string
		anthropic                                bool
	}{
		{"chat", ProtocolChat, "/v1/chat/completions", "/chat/completions", chat, false},
		{"responses", ProtocolResponses, "/v1/responses", "/responses", responses, false},
		{"anthropic from chat", ProtocolChat, "/v1/chat/completions", "/messages", chat, true},
		{"anthropic from responses", ProtocolResponses, "/v1/responses", "/messages", responses, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.upstreamPath {
					t.Errorf("upstream path = %s, want %s", r.URL.Path, tc.upstreamPath)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				requests <- string(body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"ok","content":[{"type":"text","text":"done"}]}`)
			}))
			defer server.Close()
			model := Model{ID: "switch-to", Protocol: tc.route}
			if tc.anthropic {
				wire := ProtocolAnthropic
				model.UpstreamProtocol = &wire
			}
			backend, err := NewBackend([]Endpoint{{BaseURL: server.URL, APIKey: "test"}}, []Model{model})
			if err != nil {
				t.Fatal(err)
			}
			gateway, err := NewGateway(Config{Key: "local", Backend: backend})
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.payload))
			r.Header.Set("Authorization", "Bearer local")
			w := httptest.NewRecorder()
			gateway.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			var body string
			select {
			case body = <-requests:
			default:
				t.Fatal("no upstream request")
			}
			if !json.Valid([]byte(body)) || strings.Contains(body, "kimi-private") {
				t.Fatalf("unexpected forwarded history: %s", body)
			}
			for _, value := range []string{"original request", "visible text", "follow up", "call_a", "lookup", "tool answer", "high"} {
				if !strings.Contains(body, value) {
					t.Errorf("missing %q in %s", value, body)
				}
			}
			if tc.anthropic {
				for _, typ := range []string{`"type":"tool_use"`, `"type":"tool_result"`} {
					if !strings.Contains(body, typ) {
						t.Errorf("missing %s in %s", typ, body)
					}
				}
			} else if tc.route == ProtocolResponses {
				for _, item := range []string{
					`{"type":"reasoning","id":"rs_native","summary":[]}`,
					`{"type":"reasoning","summary":[],"encrypted_content":"native-encrypted"}`,
					`{"type":"reasoning","id":"msg_1_item_2","summary":[],"encrypted_content":"native-encrypted-synthetic-id"}`,
				} {
					if !strings.Contains(body, item) {
						t.Errorf("native Responses item %s was changed: %s", item, body)
					}
				}
				for _, forbidden := range []string{`"msg_1_item_1"`, `"anthropic_item_0"`} {
					if strings.Contains(body, forbidden) {
						t.Errorf("synthetic reasoning item %s leaked: %s", forbidden, body)
					}
				}
			} else {
				for _, value := range []string{`"reasoning_content":"active thought"`, `"reasoning_details":[{"text":"active details"}]`, `"reasoning":"active reasoning"`, `"tool_call_id":"call_b"`, `"content":"active result"`} {
					if !strings.Contains(body, value) {
						t.Errorf("current Chat tool loop lost %s: %s", value, body)
					}
				}
			}
		})
	}
}

func TestCleanOpenAIHistoryKeepsToolOnlyTurn(t *testing.T) {
	payload := `{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"remove"}],"tool_calls":[{"id":"a"}]},{"role":"assistant","content":[{"type":"thinking","thinking":"remove"}],"tool_calls": [ ]}]}`
	want := `{"messages":[{"role":"assistant","content":null,"tool_calls":[{"id":"a"}]}]}`
	if got := string(cleanOpenAIHistory([]byte(payload), ProtocolChat)); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestGatewayPreservesReasoningOnSteerAndQueueWithThinkingEnabled(t *testing.T) {
	strictUpstream := func(t *testing.T, captured chan<- string) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/chat/completions" {
				t.Errorf("upstream path = %s, want /chat/completions", r.URL.Path)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			captured <- string(body)

			var req struct {
				Thinking struct {
					Type string `json:"type"`
				} `json:"thinking"`
				Messages []map[string]any `json:"messages"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			if req.Thinking.Type == "enabled" {
				for i, msg := range req.Messages {
					if msg["role"] != "assistant" {
						continue
					}
					calls, _ := msg["tool_calls"].([]any)
					if len(calls) == 0 {
						continue
					}
					if _, hasRC := msg["reasoning_content"]; !hasRC {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"thinking is enabled but reasoning_content is missing in assistant tool call message"}}`)
						t.Errorf("message[%d] with tool_calls lost reasoning_content: %s", i, string(body))
						return
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"chatcmpl-ok","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
		}))
	}

	cases := []struct {
		name      string
		payload   string
		mustHave  []string
		mustNot   []string
	}{
		{
			name:     "mid-turn steer with thinking keep all",
			payload:  `{"model":"kimi-code","thinking":{"effort":"high","keep":"all","type":"enabled"},"messages":[{"role":"system","content":"sys"},{"role":"user","content":"run tool"},{"role":"assistant","reasoning_content":"tool thought","tool_calls":[{"id":"call_repro_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_repro_1","content":"tool output"},{"role":"user","content":"steered follow up"}]}`,
			mustHave: []string{`"reasoning_content":"tool thought"`, `"call_repro_1"`, `"steered follow up"`},
		},
		{
			name:     "queued follow-up after tool turn with thinking keep all",
			payload:  `{"model":"kimi-code","thinking":{"effort":"high","keep":"all","type":"enabled"},"messages":[{"role":"system","content":"sys"},{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"step 1 thought","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"assistant","reasoning_content":"final thought","content":"turn 1 done"},{"role":"user","content":"queued turn 2"}]}`,
			mustHave: []string{`"reasoning_content":"step 1 thought"`, `"reasoning_content":"final thought"`, `"queued turn 2"`},
		},
		{
			name:     "plain model keep all without effort",
			payload:  `{"model":"kimi-code","thinking":{"keep":"all","type":"enabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"plain thought","content":"reply 1"},{"role":"user","content":"steered"}]}`,
			mustHave: []string{`"reasoning_content":"plain thought"`, `"steered"`},
		},
		{
			name:     "thinking enabled without keep all keeps tool-call reasoning",
			payload:  `{"model":"kimi-code","thinking":{"type":"enabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"tool thought","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"assistant","reasoning_content":"prior text thought","content":"turn 1 done"},{"role":"user","content":"turn 2"}]}`,
			mustHave: []string{`"reasoning_content":"tool thought"`, `"turn 1 done"`, `"turn 2"`},
			mustNot:  []string{`"prior text thought"`},
		},
		{
			name:     "thinking keep all still strips foreign content thinking parts",
			payload:  `{"model":"kimi-code","thinking":{"effort":"high","keep":"all","type":"enabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"keep-rc","content":[{"type":"thinking","thinking":"kimi-private"},{"type":"text","text":"visible"}],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"user","content":"steered"}]}`,
			mustHave: []string{`"reasoning_content":"keep-rc"`, `"visible"`, `"steered"`},
			mustNot:  []string{`"kimi-private"`},
		},
		{
			name:     "thinking disabled strips prior completed text-only reasoning",
			payload:  `{"model":"kimi-code","thinking":{"type":"disabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"old-text-rc","content":"reply 1"},{"role":"user","content":"turn 2"}]}`,
			mustHave: []string{`"reply 1"`, `"turn 2"`},
			mustNot:  []string{`"old-text-rc"`, `"reasoning_content"`},
		},
		{
			name:     "thinking disabled preserves active tool-call reasoning on mid-turn steer",
			payload:  `{"model":"kimi-code","thinking":{"type":"disabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"active-rc","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"user","content":"steered"}]}`,
			mustHave: []string{`"call_1"`, `"steered"`, `"reasoning_content":"active-rc"`},
		},
		{
			name:     "thinking disabled preserves tool-call reasoning on queued follow-up while stripping text-only reasoning",
			payload:  `{"model":"kimi-code","thinking":{"type":"disabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"tool-rc","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"assistant","reasoning_content":"done-text-rc","content":"turn 1 done"},{"role":"user","content":"queued turn 2"}]}`,
			mustHave: []string{`"call_1"`, `"reasoning_content":"tool-rc"`, `"turn 1 done"`, `"queued turn 2"`},
			mustNot:  []string{`"done-text-rc"`},
		},
		{
			name:     "thinking disabled still strips foreign content thinking blocks on prior turns",
			payload:  `{"model":"kimi-code","thinking":{"type":"disabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"foreign-rc","content":[{"type":"thinking","thinking":"kimi-private"},{"type":"text","text":"visible"}],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"assistant","content":"turn 1 done"},{"role":"user","content":"turn 2"}]}`,
			mustHave: []string{`"call_1"`, `"visible"`, `"turn 2"`},
			mustNot:  []string{`"kimi-private"`, `"foreign-rc"`},
		},
		{
			name:     "enable_thinking true preserves tool-call reasoning across follow-up turns",
			payload:  `{"model":"kimi-code","enable_thinking":true,"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"step-rc","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"assistant","reasoning_content":"prior-text-rc","content":"done"},{"role":"user","content":"turn 2"}]}`,
			mustHave: []string{`"reasoning_content":"step-rc"`, `"done"`, `"turn 2"`},
			mustNot:  []string{`"prior-text-rc"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			captured := make(chan string, 1)
			server := strictUpstream(t, captured)
			defer server.Close()

			backend, err := NewBackend([]Endpoint{{BaseURL: server.URL, APIKey: "test"}}, []Model{{ID: "kimi-code", Protocol: ProtocolChat}})
			if err != nil {
				t.Fatal(err)
			}
			gateway, err := NewGateway(Config{Key: "local", Backend: backend})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.payload))
			req.Header.Set("Authorization", "Bearer local")
			rec := httptest.NewRecorder()
			gateway.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			body := <-captured
			if !json.Valid([]byte(body)) {
				t.Fatalf("invalid upstream json: %s", body)
			}
			for _, want := range tc.mustHave {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q in upstream body: %s", want, body)
				}
			}
			for _, forbidden := range tc.mustNot {
				if strings.Contains(body, forbidden) {
					t.Errorf("unexpected %q in upstream body: %s", forbidden, body)
				}
			}
		})
	}
}

func TestCleanOpenAIHistoryPreservesActiveToolLoopOnMidTurnSteerWithoutThinkingParam(t *testing.T) {
	payload := `{"model":"deepseek-reasoner","reasoning_effort":"high","messages":[{"role":"user","content":"turn 0"},{"role":"assistant","reasoning_content":"old-turn-0-rc","content":"old reply"},{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"active-tool-rc","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"system","content":"reminder"},{"role":"user","content":"steer 1"},{"role":"user","content":"steer 2"}]}`
	got := string(cleanOpenAIHistory([]byte(payload), ProtocolChat))
	if !json.Valid([]byte(got)) {
		t.Fatalf("invalid json: %s", got)
	}
	if !strings.Contains(got, `"reasoning_content":"active-tool-rc"`) {
		t.Fatalf("active tool-call reasoning_content was stripped on mid-turn steer: %s", got)
	}
	if strings.Contains(got, `"old-turn-0-rc"`) {
		t.Fatalf("prior turn reasoning_content was not stripped: %s", got)
	}
}

func TestCleanOpenAIHistoryIgnoresSystemReminderUserInActiveToolLoop(t *testing.T) {
	payload := `{"model":"qwen3.7-plus","reasoning_effort":"max","messages":[{"role":"user","content":"turn 0"},{"role":"assistant","reasoning_content":"old-turn-0-rc","content":"old reply"},{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"step-1-rc","tool_calls":[{"id":"call_1","type":"function","function":{"name":"Bash","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"},{"role":"user","content":"<system-reminder><tools_added>mcp__canva</tools_added></system-reminder>"},{"role":"assistant","reasoning_content":"step-2-rc","tool_calls":[{"id":"call_2","type":"function","function":{"name":"Bash","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_2","content":"ok2"}]}`
	got := string(cleanOpenAIHistory([]byte(payload), ProtocolChat))
	if !json.Valid([]byte(got)) {
		t.Fatalf("invalid json: %s", got)
	}
	for _, want := range []string{`"reasoning_content":"step-1-rc"`, `"reasoning_content":"step-2-rc"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("active tool loop lost %s: %s", want, got)
		}
	}
	if strings.Contains(got, `"old-turn-0-rc"`) {
		t.Fatalf("prior turn reasoning_content was not stripped: %s", got)
	}
}

func TestResponsesFromChatStillDoesNotLeakReasoningWhenThinkingEnabled(t *testing.T) {
	captured := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("upstream path = %s, want /responses", r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		captured <- string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}`)
	}))
	defer server.Close()

	wire := ProtocolResponses
	model := Model{ID: "bridge-resp", Protocol: ProtocolChat, UpstreamProtocol: &wire}
	backend, err := NewBackend([]Endpoint{{BaseURL: server.URL, APIKey: "test"}}, []Model{model})
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := NewGateway(Config{Key: "local", Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"model":"bridge-resp","thinking":{"effort":"high","keep":"all","type":"enabled"},"messages":[{"role":"user","content":"turn 1"},{"role":"assistant","reasoning_content":"should-not-leak","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"tool output"},{"role":"user","content":"steered"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer local")
	rec := httptest.NewRecorder()
	gateway.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := <-captured
	for _, want := range []string{`"type":"function_call"`, `"type":"function_call_output"`, `"steered"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in responses body: %s", want, body)
		}
	}
	for _, forbidden := range []string{`"reasoning_content"`, `"should-not-leak"`} {
		if strings.Contains(body, forbidden) {
			t.Errorf("unexpected %s leaked to responses body: %s", forbidden, body)
		}
	}
}
