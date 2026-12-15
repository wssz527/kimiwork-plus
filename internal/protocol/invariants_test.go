package protocol

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func referenceUsageScan(raw []byte) (*Usage, Outcome) {
	var scanner UsageScanner
	var pending []string
	lines := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(raw))
	for _, line := range strings.Split(lines+"\n", "\n") {
		if len(line) > UsageLineLimit+6 {
			continue
		}
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		data = strings.TrimSpace(data)
		if strings.TrimSpace(line) == "" && len(pending) > 0 {
			data = strings.Join(pending, "\n")
			pending = nil
		} else if !ok {
			continue
		} else {
			pending = append(pending, data)
			if !strings.HasSuffix(data, "}") && data != "[DONE]" {
				continue
			}
			data = strings.Join(pending, "\n")
			if !json.Valid([]byte(data)) && data != "[DONE]" {
				continue
			}
			pending = nil
		}
		if data == "[DONE]" {
			if scanner.outcome == "" {
				scanner.outcome = OutcomeCompleted
			}
			continue
		}
		var payload map[string]json.RawMessage
		if json.Unmarshal([]byte(data), &payload) == nil {
			if usage := usageFromJSON(payload); usage != nil {
				scanner.usage = usage
			}
			scanner.classify(payload)
		}
	}
	return scanner.usage, scanner.outcome
}

func eachChunk(raw []byte, size int, push func([]byte)) {
	for len(raw) != 0 {
		n := min(size, len(raw))
		push(raw[:n])
		raw = raw[n:]
	}
}

func FuzzUsageScannerEquivalence(f *testing.F) {
	f.Add([]byte("data: {\"usage\":\r\ndata: {\"total_tokens\":17}}\r\n\r\ndata: [DONE]"), byte(3))
	f.Add([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"🐈中文\"},\"finish_reason\":null}]}\r\n\r\ndata: {\"usage\":{\"total_tokens\":3}}\n\ndata: [DONE]\n\n"), byte(7))
	f.Add([]byte("data: {\"\\u0065rror\":{}}\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":42}}}\n"), byte(9))
	f.Add([]byte("data: {\"choices\":[{\"finish_reason\":null},{\"finish_reason\" : \"length\"}]}\n"), byte(1))
	f.Fuzz(func(t *testing.T, raw []byte, chunk byte) {
		if len(raw) > 64*1024 {
			return
		}
		want, outcome := referenceUsageScan(raw)
		for _, size := range []int{1, 3, 1 + int(chunk), len(raw) + 1} {
			s := NewUsageScanner(ScanSSE)
			eachChunk(raw, size, s.Push)
			if got := s.Finish(); !reflect.DeepEqual(got, want) || s.Outcome() != outcome {
				t.Fatalf("chunk %d: got %+v/%q, want %+v/%q", size, got, s.Outcome(), want, outcome)
			}
		}
	})
}

func TestGatewayFirstByteForEmptySuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	model := Model{ID: "kimi-empty", Protocol: ProtocolChat, ContextWindow: 8000}
	backend, err := NewBackend([]Endpoint{{BaseURL: server.URL, APIKey: "fake-key"}}, []Model{model})
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := NewGateway(Config{Backend: backend, Key: "gateway-key", RecordRequests: true})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"kimi-empty","messages":[]}`))
	r.Header.Set("Authorization", "Bearer gateway-key")
	w := httptest.NewRecorder()
	gateway.ServeHTTP(w, r)
	record := gateway.Metrics().Recent[0]
	if w.Code != 200 || record.FirstByteMS == nil || *record.FirstByteMS < 0 || record.Outcome == string(OutcomeCompleted) {
		t.Fatalf("HTTP %d, record %+v", w.Code, record)
	}
}

func FuzzResponsesChatStreamTranslator(f *testing.F) {
	f.Add([]byte(`data: {"type":"response.function_call_arguments.done","output_index":2,"arguments":"{\"path\":\"中文\"}"}

data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"tool","name":"read"}}

data: {"type":"response.reasoning_summary_text.delta","output_index":1,"delta":"想法🐈"}

data: {"type":"response.reasoning_text.delta","output_index":1,"delta":"hidden"}

data: {"type":"response.output_text.delta","delta":"你好"}

data: {"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"}}}

`), byte(2))
	f.Add([]byte("data:\r\ndata: {}\r\n\r\ndata: {\"broken\":\"\xff\"}\r\n"), byte(8))
	f.Fuzz(func(t *testing.T, raw []byte, chunk byte) {
		checkStreamChunks(t, raw, chunk, func() streamTranslator {
			tr, _ := NewResponsesChatTranslator(4096)
			return tr
		})
	})
}

func FuzzAnthropicStreamTranslator(f *testing.F) {
	f.Add([]byte(`event: message_start
data: {"type":"message_start","message":{"id":"m","model":"model"}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"😀中文"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}

`), byte(10))
	f.Add([]byte("event: error\rdata: {\"type\":\"error\",\"error\":{\"message\":\"\xff\"}}\r\r"), byte(1))
	f.Fuzz(func(t *testing.T, raw []byte, chunk byte) {
		for _, route := range []string{ProtocolChat, ProtocolResponses} {
			checkStreamChunks(t, raw, chunk, func() streamTranslator {
				tr, _ := NewStreamTranslator(route, 4096)
				return tr
			})
		}
	})
}

func checkStreamChunks(t *testing.T, raw []byte, chunk byte, create func() streamTranslator) {
	t.Helper()
	if len(raw) > 32*1024 {
		return
	}
	whole := create()
	want := append(whole.Push(raw), whole.End()...)
	if !utf8.Valid(want) {
		t.Fatal("invalid UTF-8 in translated output")
	}
	for _, size := range []int{1, 1 + int(chunk)} {
		piecewise := create()
		var got []byte
		eachChunk(raw, size, func(p []byte) { got = append(got, piecewise.Push(p)...) })
		got = append(got, piecewise.End()...)
		if !bytes.Equal(got, want) {
			t.Fatalf("output changes with chunk size %d\nwhole: %q\nchunked: %q", size, want, got)
		}
	}
}

func FuzzCleanOpenAIHistory(f *testing.F) {
	f.Add([]byte(`{"model":"kimi","messages":[{"role":"user","content":"hello"}]}`), false)
	f.Add([]byte(`{"input":[{"type":"redacted_thin\u006bing"},{"type":"message","role":"user","content":"hi"}]}`), true)
	f.Fuzz(func(t *testing.T, raw []byte, responses bool) {
		route := ProtocolChat
		if responses {
			route = ProtocolResponses
		}
		got := cleanOpenAIHistory(raw, route)
		if !historyCanContainThinking(raw) && !bytes.Equal(got, raw) {
			t.Fatal("unrelated payload changed")
		}
		if json.Valid(raw) && !json.Valid(got) {
			t.Fatal("cleaning produced invalid JSON")
		}
	})
}

func TestHistoryKeepsUnmodifiedToolCallBytes(t *testing.T) {
	const calls = `[ {"id":"write","arguments": { "a" : 1e2 } } ]`
	raw := []byte(`{"messages":[{"role":"assistant","reasoning_\u0063ontent":"old","tool_calls":` + calls + `},{"role":"user","content":"next"}],"other":{ "shape" : 1e-2 }}`)
	out := cleanOpenAIHistory(raw, ProtocolChat)
	if bytes.Contains(out, []byte(`"old"`)) || !bytes.Contains(out, []byte(calls)) || !bytes.Contains(out, []byte(`{ "shape" : 1e-2 }`)) {
		t.Fatalf("lost history bytes: %s", out)
	}
}

func FuzzParseDocument(f *testing.F) {
	f.Add([]byte(`{"a": [ 1e2, {"x":true}],"x":null,"a": { "replacement" : 2 }}`))
	f.Add([]byte(`{"messages":[{"role":"user","content":"中文😀"}],"model":"old"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64*1024 {
			return
		}
		doc, err := ParseDocument(raw)
		if err != nil {
			return
		}
		original := make(map[string][]byte)
		for _, key := range doc.Keys() {
			v, _ := doc.Get(key)
			original[key] = append([]byte(nil), v...)
		}
		doc.SetString("model", "new")
		rebuilt, err := ParseDocument(doc.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		for key, want := range original {
			if key != "model" {
				if got, ok := rebuilt.Get(key); !ok || !bytes.Equal(got, want) {
					t.Fatalf("untouched value %q changed from %q to %q", key, want, got)
				}
			}
		}
	})
}

func TestPropertyFailoverPreSendBoundary(t *testing.T) {
	for _, test := range []struct {
		err      error
		canRetry bool
	}{
		{&net.OpError{Op: "dial", Err: io.EOF}, true},
		{&net.DNSError{Err: "missing host"}, true},
		{tls.RecordHeaderError{}, true},
		{&connectedError{tls.RecordHeaderError{}}, false},
		{&connectedError{&net.OpError{Op: "dial", Err: io.EOF}}, false},
		{&net.OpError{Op: "read", Err: io.ErrUnexpectedEOF}, false},
		{io.EOF, false}, {context.Canceled, false}, {context.DeadlineExceeded, false},
	} {
		if retryableError(test.err) != test.canRetry {
			t.Errorf("unexpected retry classification for %v", test.err)
		}
	}
	wanted := map[int]bool{429: true, 500: true, 502: true, 503: true, 504: true, 529: true}
	for status := 100; status < 600; status++ {
		if RetryableStatus(status) != wanted[status] {
			t.Errorf("bad retry status %d", status)
		}
	}
	missing, spare := "missing", "spare"
	model := Model{ID: "kimi-model", Protocol: ProtocolChat, ConnectionID: &missing, Failover: []ModelFailover{{ConnectionID: spare}}}
	backend, err := NewBackend([]Endpoint{{ID: spare, BaseURL: "https://vendor.example.test/v1", APIKey: "fake"}}, []Model{model})
	if err != nil {
		t.Fatal(err)
	}
	gateway, _ := NewGateway(Config{Backend: backend, Key: "fake"})
	doc, _ := ParseDocument([]byte(`{"model":"kimi-model"}`))
	choice := gateway.tryCandidates(context.Background(), ProtocolChat, doc, &model, nil, "")
	if !choice.unavailable || choice.tried != 0 {
		t.Fatalf("missing primary triggered failover: %+v", choice)
	}
}

func TestPropertyBackendRoutingAndAuth(t *testing.T) {
	for _, declared := range [][]string{nil, {ProtocolChat}, {ProtocolResponses}} {
		e := &Endpoint{Protocols: declared}
		want := ProtocolChat
		if len(declared) == 1 {
			want = declared[0]
		}
		if got := upstreamWire(ProtocolChat, &Model{Protocol: ProtocolChat}, e); got != want {
			t.Fatalf("wire %v: %q", declared, got)
		}
	}
	for _, test := range []struct {
		base string
		ok   bool
	}{{"http://127.1.2.3/v1", true}, {"http://[::1]/v1", true}, {"http://LOCALHOST/v1", true}, {"https://vendor.example.test/v1", false}} {
		_, err := NewBackend([]Endpoint{{BaseURL: test.base, OptionalAPIKey: true}}, nil)
		if (err == nil) != test.ok {
			t.Fatalf("auth for %s: %v", test.base, err)
		}
	}
	endpoint := &Endpoint{ID: "opencode-go", SessionHeader: "x-provider-session"}
	hash := func(text string) string {
		s := sha256.Sum256([]byte(endpoint.ID + "\x00" + text))
		return "ses_kwp_" + hex.EncodeToString(s[:8])
	}
	for _, test := range []struct{ key, body, headers, want string }{
		{"stored", `{"prompt_cache_key":"body"}`, "first", "first"},
		{"stored", `{"prompt_cache_key":"body"}`, "", "stored"},
		{"", `{"prompt_cache_key":" body ","input":"ignored"}`, "", "body"},
		{"", `{"messages":[{"role":"system","content":"ignored"},{"role":"user","content":[{"type":"text","text":"😀 hi"},"there"]},{"role":"user","content":"ignored"}]}`, "", hash("😀 hi there")},
		{"", `{"messages":[{"role":"user","content":""},{"role":"user","content":"ignored"}],"instructions":" fallback \t text "}`, "", hash("fallback text")},
		{"", `{"messages":null,"input":"first string"}`, "", hash("first string")},
	} {
		headers := http.Header{"X-Session-Id": {test.headers}}
		payload := []byte(test.body)
		doc, _ := ParseDocument(payload)
		for _, supplied := range []*Document{nil, doc} {
			got := upstreamSessionID(endpoint, headers, payload, RequestOptions{PromptCacheKey: test.key, sessionDocument: supplied})
			if got != test.want {
				t.Fatalf("cached and decoded session headers differ: got %q want %q", got, test.want)
			}
		}
	}
}

func TestFailedResponsesBridgeKeepsPartialOutput(t *testing.T) {
	translator, err := NewStreamTranslator(ProtocolResponses, 4096)
	if err != nil {
		t.Fatal(err)
	}
	translator.Push([]byte(`data: {"type":"message_start","message":{"id":"m","model":"example"}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial answer"}}

`))
	out := translator.End()
	if translator.Outcome() != OutcomeFailed || !bytes.Contains(out, []byte(`"text":"partial answer"`)) {
		t.Fatalf("terminal response lost partial output: %s", out)
	}
}

func TestModelValidationDirectRowsMatchWireRows(t *testing.T) {
	type configDocument map[string]any
	cases := []any{
		configDocument{"id": "kimi-chat", "protocol": "chat", "contextWindow": int64(16000), "tools": nil, "maxOutputTokens": float64(32000), "name": "Test", "metadataSource": configDocument{"kind": "preset"}},
		configDocument{"id": "kimi-chat", "protocol": "chat", "contextWindow": uint32(16000), "pricing": configDocument{"inputPerMillion": 1, "outputPerMillion": 2}},
		configDocument{"id": "kimi-chat", "protocol": "chat", "contextWindow": json.Number("1.6e4"), "failover": []configDocument{{"connectionId": "other"}}},
		configDocument{"id": "kimi-chat", "protocol": "responses", "contextWindow": 16000},
		configDocument{"id": "kimi-chat", "protocol": "chat", "contextWindow": 1 << 53},
		configDocument{"id": "kimi-chat", "protocol": "chat", "contextWindow": 16000, "future": func() {}},
	}
	for _, value := range cases {
		direct, directErr := ValidateModelsAny([]any{value})
		raw, err := json.Marshal(value)
		if err != nil {
			if directErr != ErrInvalidModels {
				t.Fatalf("accepted unencodable model: %v", directErr)
			}
			continue
		}
		wire, wireErr := ValidateModels([]json.RawMessage{raw})
		if directErr != wireErr || !reflect.DeepEqual(direct, wire) {
			t.Fatalf("direct model validation differs for %s: %+v %v vs %+v %v", raw, direct, directErr, wire, wireErr)
		}
	}
}

func TestDrainStopsAtReadDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, tooLarge, err := readBody(&trackedWriter{ResponseWriter: w}, r)
		if !tooLarge || err == nil {
			t.Error("oversized body reached request parsing")
		}
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	}))
	defer server.Close()
	connection, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(drainTimeout + 2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(connection, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: %d\r\n\r\n", BodyLimit+1); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge || !response.Close {
		t.Fatalf("slow oversized body returned %+v", response)
	}
}
