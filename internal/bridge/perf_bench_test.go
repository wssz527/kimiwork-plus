package bridge

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/ledger"
	"github.com/wssz527/kimiwork-plus/internal/platform"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

func benchService(b *testing.B, mode string) *Service {
	b.Helper()
	dir := filepath.Join(b.TempDir(), "state")
	store, err := core.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	_, rev, err := store.Read()
	if err != nil {
		b.Fatal(err)
	}
	keys := testKeys{}
	_, _, err = store.Update(rev, func(d core.Document) error {
		d["integrationMode"] = mode
		connections, models := []any{}, []any{}
		for i := 0; i < 10; i++ {
			id := fmt.Sprintf("connection%d", i)
			ref := fmt.Sprintf("ref%d", i)
			keys[ref] = "benchmark-key"
			connections = append(connections, core.Document{"id": id, "name": id, "baseURL": fmt.Sprintf("https://host%d.example/v1", i), "apiKeyRef": ref, "protocols": []any{"chat"}})
			for j := 0; j < 4; j++ {
				model := fmt.Sprintf("kimi-model%d", j)
				models = append(models, core.Document{"id": id + "/" + model, "connectionId": id, "upstreamModelId": model, "protocol": "chat", "contextWindow": 32768, "tools": true})
			}
		}
		d["connections"], d["models"] = connections, models
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	gateway, err := NewRuntime(dir, store, keys)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	benchRecords(gateway.usage, now, 2000)
	manager := openServiceManager
	openServiceManager = func(platform.ManagerOptions) (platform.Manager, error) { return statusOnlyManager{}, nil }
	b.Cleanup(func() { openServiceManager = manager })
	return &Service{Store: store, Keys: keys, StateDir: dir, Gateway: gateway, Endpoint: Endpoint{URL: "http://127.0.0.1:5678", Key: RandomKey()}}
}

func benchRecords(l *ledger.Ledger, now time.Time, count int) {
	cost, tokens := 0.001, int64(19)
	source := protocol.BudgetSourcePrefix + "USD"
	for i := 0; i < count; i++ {
		at := now.Add(time.Duration(i-count) * time.Second)
		l.Record(ledger.Entry{OperationID: fmt.Sprint(i), Source: "gateway", At: at.UnixMilli(), Status: "completed", PriceSource: &source, EstimatedCost: &cost, OutputTokens: &tokens})
	}
}

func BenchmarkServiceStateCold(b *testing.B) {
	for _, mode := range []string{"gateway", "direct"} {
		b.Run(mode, func(b *testing.B) {
			s := benchService(b, mode)
			for b.Loop() {
				if _, err := s.State(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func benchHTTP(b *testing.B, s *Service, path string, conditional bool) {
	b.Helper()
	r := httptest.NewRequest(http.MethodGet, s.Endpoint.URL+path, nil)
	r.Header.Set("Authorization", "Bearer "+s.Endpoint.Key)
	warm := httptest.NewRecorder()
	s.ServeHTTP(warm, r)
	if warm.Code != http.StatusOK {
		b.Fatalf("warm response: %d %s", warm.Code, warm.Body)
	}
	expected := http.StatusOK
	if conditional {
		r.Header.Set("If-None-Match", warm.Header().Get("ETag"))
		expected = http.StatusNotModified
	}
	for b.Loop() {
		recorder := httptest.NewRecorder()
		s.ServeHTTP(recorder, r)
		if recorder.Code != expected {
			b.Fatalf("status %d, want %d", recorder.Code, expected)
		}
	}
}

func BenchmarkHTTPState200Cached(b *testing.B) {
	benchHTTP(b, benchService(b, "gateway"), "/api/state", false)
}
func BenchmarkHTTPState304(b *testing.B) {
	benchHTTP(b, benchService(b, "gateway"), "/api/state", true)
}
func BenchmarkReadFrontend(b *testing.B) {
	var s Service
	for b.Loop() {
		if _, ok := s.readFrontend("app.js"); !ok {
			b.Fatal("app.js missing")
		}
	}
}
func BenchmarkReadFrontend304(b *testing.B) {
	benchHTTP(b, &Service{Endpoint: Endpoint{URL: "http://127.0.0.1:5678"}}, "/app.js", true)
}

func benchUsage(b *testing.B, incremental bool) {
	b.Helper()
	dir, home := filepath.Join(b.TempDir(), "state"), b.TempDir()
	store, err := core.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	l, err := ledger.New(ledger.Options{File: filepath.Join(dir, "usage", "ledger.jsonl"), MaxRecords: 20000, Now: now.UnixMilli})
	if err != nil {
		b.Fatal(err)
	}
	if incremental {
		benchRecords(l, now, 10000)
	}
	root := filepath.Join(home, "runtime", "kimi-code", "home", "sessions")
	var active string
	for i := 0; i < 200; i++ {
		session := filepath.Join(root, fmt.Sprint(i), "agents", "main")
		if err := os.MkdirAll(session, 0o700); err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 7; j++ {
			file := filepath.Join(session, fmt.Sprintf("noise%d.json", j))
			if j == 0 {
				file = filepath.Join(session, "wire.jsonl")
			}
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				b.Fatal(err)
			}
			if j == 0 {
				when := now.Add(-time.Hour)
				if i == 0 && incremental {
					active, when = file, now
				}
				if err := os.Chtimes(file, when, when); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
	collector := newWorkUsageCollector(dir, home, l, store, nil)
	collector.Sync()
	if !incremental && len(collector.active) != 0 {
		b.Fatalf("idle fixture contains %d active files", len(collector.active))
	}
	var file *os.File
	if incremental {
		file, err = os.OpenFile(active, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = file.Close() })
	}
	lines := make([]byte, 0, 1024)
	for i := 0; i < 10; i++ {
		if i < 2 {
			lines = fmt.Appendf(lines, `{"type":"usage.record","agentId":"main","model":"k3-agent","usage":{"inputOther":4,"output":20},"usageScope":"turn","time":%d}`+"\n", now.UnixMilli())
		} else {
			lines = append(lines, "{\"type\":\"message\"}\n"...)
		}
	}
	for b.Loop() {
		if file != nil {
			if _, err := file.Write(lines); err != nil {
				b.Fatal(err)
			}
		}
		collector.SyncBackground()
	}
}

func BenchmarkWorkUsageScanIdle(b *testing.B)        { benchUsage(b, false) }
func BenchmarkWorkUsageScanIncremental(b *testing.B) { benchUsage(b, true) }

func benchBudget(b *testing.B) (*budgetGate, time.Time) {
	b.Helper()
	now := time.Now()
	l, err := ledger.New(ledger.Options{File: filepath.Join(b.TempDir(), "ledger.jsonl"), MaxRecords: 20000, Now: now.UnixMilli})
	if err != nil {
		b.Fatal(err)
	}
	benchRecords(l, now, 10000)
	gate := newBudgetGate(l, func() time.Time { return now })
	gate.configure(protocol.BudgetPolicy{Enabled: true, Currency: "USD", Location: time.UTC, Daily: &protocol.BudgetLimit{Limit: 1000}, Monthly: &protocol.BudgetLimit{Limit: 1000}}, nil)
	return gate, now
}

func BenchmarkBudgetAdmitHot(b *testing.B) {
	gate, _ := benchBudget(b)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, release := gate.Admit(context.Background(), protocol.BudgetRequest{})
			if release != nil {
				release()
			}
		}
	})
}

func BenchmarkBudgetSpendCold(b *testing.B) {
	gate, now := benchBudget(b)
	for b.Loop() {
		gate.invalidateSpendCache()
		gate.spend(now, time.UTC, protocol.BudgetSourcePrefix+"USD")
	}
}

func BenchmarkServiceStateHot(b *testing.B) {
	s := benchService(b, "gateway")
	ctx := context.Background()
	if _, err := s.stateSnapshot(ctx); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := s.stateSnapshot(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSSEBroadcast64Clients(b *testing.B) {
	hub := eventHub{subscribers: make(map[chan stateEvent]struct{}, 64)}
	for i := 0; i < 64; i++ {
		hub.subscribers[make(chan stateEvent, eventLimit)] = struct{}{}
	}
	event := stateEvent{Version: 1, Topics: []string{"config"}}
	for b.Loop() {
		hub.broadcast(event)
	}
}
