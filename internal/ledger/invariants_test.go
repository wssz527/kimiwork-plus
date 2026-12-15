package ledger

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func FuzzLedgerNormalizeJSON(f *testing.F) {
	f.Add([]byte(`{"operationId":"op","at":"2026-11-01T06:30:00Z","status":"started","dataSource":"request_only","futureField":42}`))
	f.Add([]byte(`{"operationId":"op","account":"private","estimatedCost":1e400}`))
	f.Add([]byte(`{"operationId":"op"}{"trailing":true}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		l := &Ledger{now: func() int64 { return 1793514600000 }}
		row, err := l.normalizeJSON(raw)
		if err != nil {
			return
		}
		if !json.Valid(raw) || row.AtMillis() < 0 || row.OperationID == "" {
			t.Fatal("accepted a malformed receipt")
		}
		for _, item := range []*string{row.Account, row.APIKeyID} {
			if item != nil && !digestPattern.MatchString(*item) {
				t.Fatalf("unredacted identifier %q", *item)
			}
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		reloaded, err := l.normalizeJSON(encoded)
		if err != nil || !reflect.DeepEqual(row, reloaded) {
			t.Fatalf("persisted record changed: %v", err)
		}
	})
}

func TestLedgerDiscardsNonFiniteCostsAcrossCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	now := time.Now().UnixMilli()
	opts := Options{File: path, Now: func() int64 { return now }, MaxFileBytes: 3700}
	l, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	for i, cost := range []float64{math.Inf(1), math.Inf(-1), math.NaN(), 0, 2.5} {
		result := l.Record(Entry{OperationID: fmt.Sprintf("cost-%d", i), EstimatedCost: &cost})
		if !result.OK || i < 3 && result.Record["estimatedCost"] != nil {
			t.Fatalf("cost %v produced %+v", cost, result)
		}
	}
	for i := 0; i < 6; i++ {
		l.Record(Entry{OperationID: fmt.Sprintf("more-%d", i)})
	}
	stat, err := os.Stat(path)
	if err != nil || stat.Size() >= opts.MaxFileBytes {
		t.Fatalf("uncompacted file: %v, %v", stat, err)
	}
	reloaded, err := New(opts)
	if err != nil || reloaded.State() != "ok" || len(reloaded.Records()) == 0 {
		t.Fatalf("unreadable compacted ledger: %v", err)
	}
}

func FuzzLedgerQueryBoundary(f *testing.F) {
	f.Add(int64(1793514600000), int64(1793500000000), int64(1793550000000), byte(0))
	f.Add(int64(0), int64(0), int64(time.Hour.Milliseconds()), byte(1))
	f.Add(int64(math.MaxInt64), int64(math.MinInt64), int64(math.MaxInt64), byte(2))
	l := &Ledger{now: func() int64 { return 1793514600000 }, maxRecords: 20000, maxAgeDays: 90,
		index: make(map[string]*Record), sourceCounts: make(map[string]int), priceSourceCounts: make(map[string]int)}
	for i := 0; i < 40; i++ {
		tokens := int64(i)
		at := int64(1793514600000) + int64(i-20)*int64(time.Hour.Milliseconds())
		model := fmt.Sprintf("model-%d", i%3)
		row, err := l.normalize(Entry{OperationID: fmt.Sprintf("op-%d", i), At: at, ModelID: &model, InputTokens: &tokens})
		if err != nil {
			f.Fatal(err)
		}
		l.insert(row)
	}
	f.Fuzz(func(t *testing.T, now, from, to int64, mode byte) {
		q := Query{Now: &now, Preset: []string{"today", "custom", "30d"}[mode%3], From: from, To: to,
			Limit: 1 + int(mode%12), TimeZone: "America/New_York"}
		if mode%2 == 0 {
			q.Filters = map[string]string{"modelId": "model-1"}
		}
		got, err := l.Query(q)
		zone, _ := ResolveTimeZone(q.TimeZone)
		rng, rangeErr := rangeOf(q.Preset, q.From, q.To, zone, now)
		if err != nil {
			if rangeErr == nil {
				_, rangeErr = bucketStarts(rng)
			}
			if rangeErr == nil {
				t.Fatalf("unexpected range refusal: %v", err)
			}
			return
		}
		var total, count, inRange int64
		want := make([]map[string]any, 0)
		for _, record := range l.Records() {
			at, parseErr := time.Parse(time.RFC3339Nano, record.At)
			if parseErr != nil || at.UnixMilli() < rng.fromMS || at.UnixMilli() >= rng.toMS {
				continue
			}
			inRange++
			if q.Filters != nil && *record.ModelID != q.Filters["modelId"] {
				continue
			}
			count++
			total += *record.InputTokens
			want = append(want, record.Public())
		}
		for i, row := range got.Records {
			if !reflect.DeepEqual(row, want[len(want)-1-i]) {
				t.Fatalf("detail row %v differs from full scan", row)
			}
		}
		var bucketCount, bucketTotal int64
		for _, bucket := range got.Buckets {
			bucketCount += int64(bucket.Requests)
			if bucket.InputTokens != nil {
				bucketTotal += *bucket.InputTokens
			}
		}
		if int64(got.Coverage.RecordsInRange) != inRange || int64(got.RecordsTotal) != count || int64(got.Summary.Requests) != count || bucketCount != count || bucketTotal != total || len(got.Records) != min(int(count), q.Limit) {
			t.Fatalf("query diverged from full scan: %+v", got)
		}
		if count > 0 && (got.Summary.InputTokens == nil || *got.Summary.InputTokens != total) {
			t.Fatalf("summary tokens %v, wanted %d", got.Summary.InputTokens, total)
		}
	})
}

func TestConversationTotalsKeepCurrenciesSeparate(t *testing.T) {
	var total ConversationTotal
	total.Add(ConversationTotal{TotalTokens: 1, EstimatedCost: 2, PriceSource: "budget_table:CNY"})
	total.Add(ConversationTotal{TotalTokens: 2, EstimatedCost: 4, PriceSource: "budget_table:CNY"})
	if total.PriceSource != "budget_table:CNY" || total.EstimatedCost != 6 {
		t.Fatal(total)
	}
	total.Add(ConversationTotal{TotalTokens: 3, EstimatedCost: 1, PriceSource: "budget_table:USD"})
	total.Add(ConversationTotal{EstimatedCost: 5, PriceSource: "budget_table:USD"})
	if total.TotalTokens != 6 || total.EstimatedCost != 0 || !total.MixedPrices {
		t.Fatal(total)
	}
}

func TestConversationTotalsAggregateAndInvalidate(t *testing.T) {
	str := func(value string) *string { return &value }
	num := func(value int64) *int64 { return &value }
	now := int64(1793514600000)
	l, err := New(Options{File: filepath.Join(t.TempDir(), "ledger.jsonl"), Now: func() int64 { return now }})
	if err != nil {
		t.Fatal(err)
	}
	cost := 2.5
	record := func(entry Entry) {
		t.Helper()
		if result := l.Record(entry); !result.OK {
			t.Fatalf("record refused: %+v", result)
		}
	}
	record(Entry{OperationID: "conv-a-1", At: now, Status: "completed",
		ConversationID: str("conv-a"), TotalTokens: num(100), EstimatedCost: &cost})
	// Missing TotalTokens falls back to input + output.
	record(Entry{OperationID: "conv-a-2", At: now + 1, Status: "completed",
		ConversationID: str("conv-a"), InputTokens: num(30), OutputTokens: num(12)})
	// Records without a ConversationID never enter conversation totals.
	record(Entry{OperationID: "no-conv", At: now + 2, Status: "completed", TotalTokens: num(500)})

	totals := l.ConversationTotals()
	if len(totals) != 1 {
		t.Fatalf("totals = %+v, want only conv-a", totals)
	}
	got := totals["conv-a"]
	if got.TotalTokens != 142 || got.RequestCount != 2 || got.EstimatedCost != 2.5 {
		t.Fatalf("conv-a totals = %+v", got)
	}

	// The cached answer stays stable within one generation.
	again := l.ConversationTotals()
	if !reflect.DeepEqual(got, again["conv-a"]) {
		t.Fatalf("cached totals drifted: %+v vs %+v", got, again["conv-a"])
	}

	// A new record bumps the generation and the totals follow.
	record(Entry{OperationID: "conv-b-1", At: now + 3, Status: "completed",
		ConversationID: str("conv-b"), TotalTokens: num(7)})
	totals = l.ConversationTotals()
	if len(totals) != 2 || totals["conv-b"].TotalTokens != 7 || totals["conv-a"].TotalTokens != 142 {
		t.Fatalf("totals after append = %+v", totals)
	}

	if !l.Clear(nil, "UTC").OK {
		t.Fatal("clear refused")
	}
	if remaining := l.ConversationTotals(); len(remaining) != 0 {
		t.Fatalf("totals after clear = %+v", remaining)
	}
}

func TestRaceLedgerConcurrentOps(t *testing.T) {
	now := int64(1793514600000)
	l, err := New(Options{File: filepath.Join(t.TempDir(), "ledger.jsonl"), Now: func() int64 { return now }})
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for worker := range 6 {
		group.Go(func() {
			for i := range 24 {
				id := fmt.Sprintf("worker-%d-%d", worker, i)
				switch worker % 3 {
				case 0:
					account := "private"
					l.Record(Entry{OperationID: id, Status: "started", Account: &account})
					l.Record(Entry{OperationID: id, Status: "completed", InputTokens: int64Ptr(1)})
				case 1:
					if _, err := l.Query(Query{Now: &now, TimeZone: "UTC"}); err != nil {
						t.Error(err)
					}
					l.VisitSince(now, func(r *Record) {
						if r.AtMillis() != now || !strings.HasPrefix(*r.Account, "id_") {
							t.Errorf("unexpected visited receipt: %+v", r)
						}
						*r.Account = "mutated copy"
					})
				case 2:
					if result := l.Clear(now-1, "UTC"); !result.OK {
						t.Errorf("clear: %+v", result)
					}
				}
			}
		})
	}
	group.Wait()
	generation := l.Generation()
	for _, record := range l.Records() {
		if record.Status != "completed" || *record.InputTokens != 1 || *record.Account == "mutated copy" {
			t.Fatalf("nonmonotonic or aliased receipt: %+v", record)
		}
	}
	if generation == 0 || !l.Clear(nil, "UTC").OK || l.Generation() <= generation {
		t.Fatal("generation did not track insert, merge, and clear")
	}
}
