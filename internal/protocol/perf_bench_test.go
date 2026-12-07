package protocol

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func BenchmarkCleanOpenAIHistoryNoOp(b *testing.B) {
	message := `{"role":"user","content":"` + strings.Repeat("ordinary chat history ", 45) + `"}`
	payload := []byte(`{"model":"test","messages":[` + strings.Repeat(message+",", 199) + message + `]}`)
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := cleanOpenAIHistory(payload, ProtocolChat); len(got) != len(payload) {
			b.Fatal("history changed")
		}
	}
}

func BenchmarkUsageScannerStream1000(b *testing.B) {
	delta := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello 中文\"},\"finish_reason\":null}]}\n\n")
	ending := []byte("data: {\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n")
	b.SetBytes(int64(1000*len(delta) + len(ending)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := NewUsageScanner(ScanSSE)
		for j := 0; j < 1000; j++ {
			s.Push(delta)
		}
		s.Push(ending)
		if s.Finish() == nil {
			b.Fatal("missing usage")
		}
	}
}

func BenchmarkResponsesBridgeStream500(b *testing.B) {
	frames := [][]byte{
		[]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg\",\"delta\":\"hello 中文\"}\n\n"),
		[]byte("event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"reason\",\"delta\":\"why\"}\n\n"),
		[]byte("event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"tool\",\"delta\":\"argument\"}\n\n"),
	}
	tool := []byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\",\"id\":\"tool\",\"call_id\":\"call\",\"name\":\"read\"}}\n\n")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := NewResponsesChatTranslator(1 << 20)
		if err != nil {
			b.Fatal(err)
		}
		_ = s.Push(tool)
		for j := 0; j < 500; j++ {
			_ = s.Push(frames[j%len(frames)])
		}
		_ = s.End()
	}
}

type benchmarkResponseWriter struct{ header http.Header }

func (w benchmarkResponseWriter) Header() http.Header       { return w.header }
func (benchmarkResponseWriter) WriteHeader(int)             {}
func (benchmarkResponseWriter) Write(p []byte) (int, error) { return len(p), nil }

func BenchmarkGatewayModelsEndpoint(b *testing.B) {
	models := make([]Model, 60)
	for i := range models {
		models[i] = Model{ID: fmt.Sprintf("benchmark-model-%d", i), Protocol: ProtocolChat, ContextWindow: 128000}
	}
	backend, err := NewBackend(nil, models)
	if err != nil {
		b.Fatal(err)
	}
	g, err := NewGateway(Config{Backend: backend, Key: "benchmark-key", KimiK3Compatibility: true})
	if err != nil {
		b.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r.Header.Set("Authorization", "Bearer benchmark-key")
	recorder := httptest.NewRecorder()
	g.ServeHTTP(recorder, r)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), models[0].ID) {
		b.Fatalf("models endpoint HTTP %d: %s", recorder.Code, recorder.Body.String())
	}
	w := benchmarkResponseWriter{header: make(http.Header)}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g.ServeHTTP(w, r)
	}
}
