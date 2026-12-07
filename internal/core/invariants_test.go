package core

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

type replaceWhileEncoding func() error

func (replace replaceWhileEncoding) MarshalJSON() ([]byte, error) {
	return []byte(`"future value"`), replace()
}

func TestRaceStoreConcurrentReadCommitExternalEdit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "gateway.json")
	write := func(label string) error {
		d := cloneDocument(emptyStoreDocument)
		d["futureField"] = Document{"label": label}
		return AtomicJSON(path, d)
	}
	if err := write("old"); err != nil {
		t.Fatal(err)
	}
	first, previous, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	Object(first["futureField"])["label"] = "bad"
	first["models"] = nil
	check, rev, err := s.Read()
	if err != nil || rev != previous || Object(check["futureField"])["label"] != "old" || Rows(check["models"]) == nil {
		t.Fatalf("shared snapshot: %v, %q, %v", check, rev, err)
	}
	oldStat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := write("new"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, oldStat.ModTime(), oldStat.ModTime()); err != nil {
		t.Fatal(err)
	}
	check, rev, err = s.Read()
	if err != nil || rev == previous || Object(check["futureField"])["label"] != "new" {
		t.Fatalf("stale snapshot after atomic replacement: %v, %q, %v", check, rev, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Read(); err == nil {
			t.Fatal("cache bypassed private-file permission check")
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check["futureField"] = replaceWhileEncoding(func() error { return write("intervening") })
	if _, _, err := s.Commit(check, rev); !errors.Is(err, ErrConflict) {
		t.Fatalf("external edit after revision check: %v", err)
	}
	if _, err := os.Lstat(path + ".journal"); !os.IsNotExist(err) {
		t.Fatalf("aborted commit left a journal: %v", err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for worker := 0; worker < 6; worker++ {
		group.Go(func() {
			for i := 0; i < 20; i++ {
				if worker == 0 {
					if err := write("external"); err != nil {
						t.Error(err)
					}
					continue
				}
				d, revision, err := s.Read()
				if err != nil {
					if err.Error() != "private_file_changed" {
						t.Error(err)
					}
					continue
				}
				if revision != Revision(d) {
					t.Error("document and revision came from different snapshots")
				}
				if worker == 1 {
					_, _, err := s.Update(revision, func(d Document) error { d["updated"] = i; return nil })
					if err != nil && !errors.Is(err, ErrConflict) && err.Error() != "private_file_changed" && err.Error() != "configuration_readback_failed" {
						t.Error(err)
					}
				}
			}
		})
	}
	group.Wait()
	if _, _, err := s.Commit(first, previous); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale commit: %v", err)
	}
	if _, err := os.Lstat(path + ".journal"); !os.IsNotExist(err) {
		t.Fatalf("journal remained after transaction: %v", err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
}

func TestPropertyConfigCascadeAndK3Conflict(t *testing.T) {
	random := rand.New(rand.NewPCG(2, 18))
	for trial := 0; trial < 60; trial++ {
		n := random.IntN(8) + 2
		connections, models := make([]any, n), make([]any, n)
		for i := range n {
			id := fmt.Sprintf("conn-%d", i)
			connections[i] = Document{"id": id, "baseURL": "https://example.test/v1", "name": id}
			models[i] = Document{"id": fmt.Sprintf("model-%d", i), "connectionId": id, "protocol": protocol.ProtocolResponses, "contextWindow": 16384}
		}
		drop := random.IntN(n)
		id, model := fmt.Sprintf("conn-%d", drop), fmt.Sprintf("model-%d", drop)
		d := Document{"connections": connections, "models": models, "subagents": Document{"mode": "force", "model": model}}
		if _, err := DeleteConnection(d, id, true); err != nil {
			t.Fatal(err)
		}
		if err := Validate(d); err != nil {
			t.Fatal(err)
		}
		if _, err := NormalizeSubagents(d["subagents"], Rows(d["models"])); err != nil {
			t.Fatalf("orphan after cascade: %v", err)
		}
		if err := MergeModelsPruningReferences(d, []any{}); err != nil {
			t.Fatal(err)
		}
		if err := Validate(d); err != nil {
			t.Fatal(err)
		}
		d["models"] = []any{
			Document{"id": model, "protocol": protocol.ProtocolResponses, "contextWindow": 8192},
			Document{"id": protocol.KimiCompatibleModelID(model), "protocol": protocol.ProtocolChat, "contextWindow": 8192},
		}
		if err := Validate(d); err == nil || err.Error() != "kimi_k3_model_id_conflict" {
			t.Fatalf("collision: %v", err)
		}
	}
}

func TestRaceCatalogOverrideAndDefaults(t *testing.T) {
	t.Cleanup(func() { SetProvidersOverride(nil, nil) })
	publish := func(output int) {
		SetProvidersOverride(nil, []ModelCatalogHint{{ID: "race-model", Patterns: []string{"race-model"}, ContextWindow: 64000, MaxOutputTokens: output, Tools: true,
			ReferencePricing: &ReferencePricing{Currency: "USD", Input: 1, Output: 2}}})
	}
	publish(1024)
	var group sync.WaitGroup
	group.Go(func() {
		for i := 0; i < 16; i++ {
			publish(1024 + i%2*1024)
		}
	})
	for range 4 {
		group.Go(func() {
			for range 15 {
				p := Preset("openai")
				if p["id"] != "openai" {
					t.Error("preset cache was modified")
				}
				p["id"] = "changed"
				doc := Providers()
				Object(Rows(doc["modelCatalogHints"])[0])["id"] = "changed"
				row := Document{"id": "race-model"}
				applyModelDefaults(row, true)
				if value := row["maxOutputTokens"]; value != 1024 && value != 2048 {
					t.Errorf("unexpected max output: %v", value)
				}
				if _, added := row["tools"]; added {
					t.Error("explicitly cleared tools were filled")
				}
				prices, err := PriceTable(Document{"models": []any{row}, "budget": map[string]any{"currency": "USD"}})
				if err != nil || prices == nil || prices.Currency() != "USD" || !prices.Has("race-model") {
					t.Error("price table used the wrong currency")
				}
			}
		})
	}
	group.Wait()
}

func FuzzParseWindowsProxyConfig(f *testing.F) {
	f.Add("http=host:8080;https=secure:443", "https://*.local;<local>", "https://name.local/")
	f.Add("malformed:proxy", "", "http://LOCALHOST./")
	f.Fuzz(func(t *testing.T, server, override, raw string) {
		if u, err := url.Parse(raw); err == nil {
			_, _ = parseWindowsProxyConfig(server, override, u)
		}
		for _, host := range []string{"localhost", "localhost.", "x.localhost", "127.0.0.1", "127.42.1.2", "[::1]"} {
			u := &url.URL{Scheme: "https", Host: host}
			proxy, err := parseWindowsProxyConfig(server, override, u)
			if proxy != nil || err != nil {
				t.Fatalf("loopback %q: %v, %v", host, proxy, err)
			}
		}
	})
}

func FuzzMakeTranslationPlan(f *testing.F) {
	f.Add("中文 😀 and code `literal` at https://example.test/a(b).\r\n", "literal\x00😀")
	f.Add(strings.Repeat("a", 5000), "a")
	f.Add(strings.Repeat("中😀问？", 700), "unused")
	f.Fuzz(func(t *testing.T, text, rawProtected string) {
		if len(text) > 160000 || len(rawProtected) > 160000 {
			return
		}
		plan := makeTranslationPlan(text, strings.Split(rawProtected, "\x00"))
		var result strings.Builder
		for _, piece := range plan.pieces {
			if piece.unit < 0 {
				result.WriteString(piece.keep)
			} else {
				unit := plan.units[piece.unit]
				if !utf8.ValidString(unit) || utfLen(unit) > 1200 {
					t.Fatal("translation unit violated encoding or length boundary")
				}
				result.WriteString(unit)
			}
		}
		if result.String() != text {
			t.Fatal("translation plan did not preserve text")
		}
		for _, input := range []Document{{"enabled provider": true}, {"": true}, {"apiKeyEnv": "home"}, {"apiKeyEnv": " PATH "}, {"apiKeyEnv": "kimi_code_key"}} {
			if _, err := TranslationSettings(input); err == nil {
				t.Errorf("accepted forbidden setting: %v", input)
			}
		}
	})
}
