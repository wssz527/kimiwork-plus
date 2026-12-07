package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkStoreReadWarm(b *testing.B) {
	dir := filepath.Join(b.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	connections, models := make([]any, 15), make([]any, 40)
	for i := range connections {
		connections[i] = Document{"id": fmt.Sprintf("conn-%d", i), "baseUrl": "https://example.test/v1", "description": strings.Repeat("connection label ", 18)}
	}
	for i := range models {
		models[i] = Document{"id": fmt.Sprintf("model-%d", i), "connectionId": fmt.Sprintf("conn-%d", i%len(connections)), "protocol": "chat-completions", "contextWindow": 128000, "description": strings.Repeat("catalog notes ", 25)}
	}
	if err := AtomicJSON(filepath.Join(dir, "gateway.json"), Document{"connections": connections, "models": models}); err != nil {
		b.Fatal(err)
	}
	if _, _, err := s.Read(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := s.Read(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReadInstructionsWarm(b *testing.B) {
	path := filepath.Join(b.TempDir(), "instructions.md")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 8192)), 0600); err != nil {
		b.Fatal(err)
	}
	if s, err := ReadInstructions(path); err != nil || len(s) != 8192 {
		b.Fatalf("read %d bytes: %v", len(s), err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ReadInstructions(path); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkProvidersAndPreset(b *testing.B) {
	b.Run("Providers", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = Providers()
		}
	})
	b.Run("Preset", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = Preset("openai")
		}
	})
}

func BenchmarkModelCatalogHint(b *testing.B) {
	ids := []string{"gpt-5.4", "claude-sonnet-4-6", "deepseek-v4-flash", "qwen3.8-flash", "minimax-m3", "mistral-large-4", "openai/gpt-5.4", "GLM-5.3", "qwen3:32b", "step-3.5-flash"}
	var rows []map[string]any
	for _, id := range ids {
		rows = append(rows, map[string]any{"id": id}, map[string]any{"id": id + "-2026"})
	}
	for i := len(rows); i < 50; i++ {
		rows = append(rows, map[string]any{"id": fmt.Sprintf("unknown-model-%d", i)})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, row := range rows {
			_ = modelCatalogHint(row)
		}
	}
}

func BenchmarkMakeTranslationPlan(b *testing.B) {
	var text strings.Builder
	var protected []string
	for i := 0; i < 10; i++ {
		word := fmt.Sprintf("KEY_%d", i)
		protected = append(protected, word)
		fmt.Fprint(&text, strings.Repeat("Mixed English and 中文 words in a long sentence. ", 10), "\n```go\nprintln(42)\n```\n", word, fmt.Sprintf(" https://example.test/%d.\n", i))
	}
	input := text.String()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = makeTranslationPlan(input, protected)
	}
}

func BenchmarkSearchCatalog(b *testing.B) {
	models := make([]any, 400)
	for i := range models {
		models[i] = Document{"id": fmt.Sprintf("claude-sonnet-4-%03d", i), "name": "Claude Sonnet 4", "tools": true, "reasoning": true, "contextWindow": 200000}
	}
	preset := Document{"id": "anthropic", "models": models}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SearchCatalog(preset, nil, "claude sonet 4")
	}
}
