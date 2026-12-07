package ledger

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func benchmarkLedgerOptions(b *testing.B) Options {
	b.Helper()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(b.TempDir(), "usage.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	count := int64(10)
	for i := 0; i < 20000; i++ {
		at := now.Truncate(24 * time.Hour).Add(-time.Duration(19950-i) * 2 * time.Minute)
		model, account := fmt.Sprintf("model-%d", i%12), fmt.Sprintf("acct-%d", i%5)
		row := Record{OperationID: fmt.Sprintf("op-%d", i), Source: "gateway", At: at.Format("2006-01-02T15:04:05.000Z"), Status: "completed", DataSource: "gateway", ModelID: &model, Account: &account, InputTokens: &count, OutputTokens: &count, TotalTokens: &count, CacheReadTokens: &count, CacheWriteTokens: &count}
		if err := enc.Encode(row); err != nil {
			b.Fatal(err)
		}
	}
	if err := w.Flush(); err != nil {
		b.Fatal(err)
	}
	return Options{File: path, Now: now.UnixMilli}
}

func BenchmarkLedgerLoad20k(b *testing.B) {
	opts := benchmarkLedgerOptions(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := New(opts); err != nil {
			b.Fatal(err)
		}
	}
}

func benchmarkLedgerQuery(b *testing.B, preset string) {
	l, err := New(benchmarkLedgerOptions(b))
	if err != nil {
		b.Fatal(err)
	}
	q := Query{Preset: preset, TimeZone: "UTC"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := l.Query(q); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLedgerQueryToday20k(b *testing.B) { benchmarkLedgerQuery(b, "today") }
func BenchmarkLedgerQuery30d20k(b *testing.B)   { benchmarkLedgerQuery(b, "30d") }
