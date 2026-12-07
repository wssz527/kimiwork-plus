package bridge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

func FuzzParseRFC3339MillisFast(f *testing.F) {
	for _, seed := range []string{"0000-02-29T00:00:00.000Z", "1900-02-29T00:00:00.000Z", "2000-02-29T23:59:59.999Z", "1970-01-01T00:00:00,001Z", "2026-12-08T00:00:00.000+01:00", "2026-12-08T00:00:00.000", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		got, ok := parseRFC3339MillisFast(input)
		want, err := time.Parse(ledgerTimeLayout, input)
		if ok != (err == nil) || ok && got != want.UnixMilli() {
			t.Fatalf("%q: got %d, %v; standard parser got %v, %v", input, got, ok, want, err)
		}
	})
}

func FuzzReadBoundedLineAndWireParse(f *testing.F) {
	f.Add([]byte(`{"type":"usage.record","agentId":"main","model":"k3","time":4,"usage":{"inputOther":9223372036854775807,"inputCacheRead":1,"output":-1}}` + "\n"))
	f.Add([]byte(`{"type":"usage.record","time":4,"usage":{"inputOther":9,"output":1}}` + "\n"))
	f.Add([]byte(strings.Repeat("x", 20000) + "\n\x00\xff\npartial"))
	f.Add([]byte("partial"))
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > 1<<20 {
			return
		}
		r := bufio.NewReaderSize(bytes.NewReader(input), 256)
		offset := 0
		for {
			line, length, complete, oversized, err := readBoundedLine(r, workUsageMaxLineBytes)
			end := bytes.IndexByte(input[offset:], '\n')
			if end < 0 {
				if complete || length != 0 || err != io.EOF {
					t.Fatalf("incomplete tail advanced the cursor: %d, %v, %v", length, complete, err)
				}
				return
			}
			want := end + 1
			if !complete || err != nil || length != want || oversized != (want > workUsageMaxLineBytes) {
				t.Fatalf("line at %d: consumed %d of %d, complete %v, oversized %v, error %v", offset, length, want, complete, oversized, err)
			}
			if !oversized {
				if !bytes.Equal(line, input[offset:offset+length]) {
					t.Fatal("line reader changed the input")
				}
				entry, ok, _ := buildWireLedgerEntry("home", "ws/conversation/agents/main/wire.jsonl", int64(offset), nil, line, 5, 0, workModelResolver{}, nil, nil)
				if ok {
					if entry.OperationID == "" {
						t.Fatal("empty operation ID")
					}
					for _, n := range []*int64{entry.InputTokens, entry.OutputTokens, entry.TotalTokens, entry.CacheReadTokens, entry.CacheWriteTokens} {
						if n != nil && *n < 0 {
							t.Fatalf("negative usage: %d", *n)
						}
					}
				}
			}
			offset += length
		}
	})
}

func FuzzDiagnosticSanitizers(f *testing.F) {
	for _, seed := range []string{"https://example.test/path", `/Users/test/secret`, `C:\test\secret`, "Bearer-abcdef", "sk-fixture", "012345678901234567890123", "x\n\r\x00y", "missing:byokSources.list,auth.get", "1.1.18-aca4db0", "recover-integration"} {
		f.Add(seed)
	}
	longToken := regexp.MustCompile(`[A-Za-z0-9]{24}`)
	f.Fuzz(func(t *testing.T, input string) {
		event := sanitizeDiagnosticEvent(diagnosticEvent{ID: input, Version: input, BuildID: input, Action: input, Phase: input, State: input, Reason: input, Stage: input, Import: &diagnosticImport{State: input, Reason: input}})
		for _, text := range []string{event.ID, event.Version, event.BuildID, event.Action, event.Phase, event.State, event.Reason, event.Stage, diagnosticBuildID(input), diagnosticVersion(input), diagnosticCodeList(input), diagnosticReason(input)} {
			lower := strings.ToLower(text)
			if strings.ContainsAny(text, "/\\\r\n\x00") || strings.Contains(lower, "bearer") || strings.Contains(lower, "sk-") || longToken.MatchString(text) {
				t.Fatalf("diagnostics kept unsafe value %q", text)
			}
		}
	})
}

func FuzzDirectPlanAndCatalogDigest(f *testing.F) {
	for _, seed := range []string{`{}`, `{"integrationMode":"direct","connections":[{"id":"a","baseURL":"https://example.test/v1"},{"id":"b","baseURL":"https://example.test/v1"}],"models":[{"id":"kimi-a","connectionId":"a","contextWindow":8000,"tools":true},{"id":"kimi-b","connectionId":"b","contextWindow":8000,"tools":true}]}`, `{"connections":[{"id":"p","baseURL":"http://[bad"}],"models":[{"id":"kimi-p","connectionId":"p"},null]}`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64<<10 {
			return
		}
		var d core.Document
		if json.Unmarshal(raw, &d) != nil || d == nil {
			return
		}
		plan := buildDirectPlan(d)
		if plan.eligible()+len(plan.skipped) > plan.total {
			t.Fatal("direct plan counted a model twice")
		}
		endpoints := make(map[string]bool)
		for _, provider := range plan.providers {
			key := provider.protocol + "\x00" + normalizeDirectEndpoint(provider.baseURL, provider.protocol)
			if endpoints[key] {
				t.Fatalf("duplicate direct endpoint %q", key)
			}
			endpoints[key] = true
		}
		original := catalogSurfaceDigest(d)
		if original != catalogSurfaceDigest(d) {
			t.Fatal("non-deterministic catalog hash")
		}
		d["budget"], d["subagents"], d["translation"] = false, true, "unrelated"
		for _, raw := range core.Rows(d["models"]) {
			if model := core.Object(raw); model != nil {
				model["pricing"], model["price"] = true, "unrelated"
			}
		}
		if original != catalogSurfaceDigest(d) {
			t.Fatal("unrelated settings moved the catalog generation")
		}
	})
}

func FuzzParseConversationRebind(f *testing.F) {
	f.Add([]byte(`{"conversationKeys":["test"],"targetModelAlias":"kimi-test"}`), "http://example.test", "https://foreign.test", "cross-site", "not-panel.test", false)
	f.Add([]byte(`{"migratePreviousAlias":true}`), "https://example.test", "", "same-origin", "127.0.0.1:5678", true)
	f.Fuzz(func(t *testing.T, raw []byte, external, origin, site, host string, authorized bool) {
		if len(raw)+len(external)+len(origin)+len(site)+len(host) > 64<<10 {
			return
		}
		var d core.Document
		if json.Unmarshal(raw, &d) == nil {
			request, err := parseConversationRebind(d)
			if err == nil && request.MigratePreviousAlias && len(request.ConversationKeys) != 0 {
				t.Fatal("explicit and automatic conversation selection were combined")
			}
		}
		const panelURL = "http://127.0.0.1:5678"
		opened := ""
		s := &Service{Endpoint: Endpoint{URL: panelURL, Key: "fixture"}, OpenURL: func(url string) error { opened = url; return nil }}
		body, _ := json.Marshal(core.Document{"url": external})
		r := httptest.NewRequest(http.MethodPost, panelURL+"/api/open-url", bytes.NewReader(body))
		r.Host = host
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("Content-Type", "application/json")
		if authorized {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		recorder := httptest.NewRecorder()
		s.ServeHTTP(recorder, r)
		if opened != "" && (!authorized || !strings.HasPrefix(opened, "https://") || origin != panelURL || host != "127.0.0.1:5678" || site != "" && site != "none" && site != "same-origin") {
			t.Fatalf("opened an unauthorized URL: %q", opened)
		}
	})
}

func FuzzETagAndIfNoneMatch(f *testing.F) {
	for _, seed := range []string{`"s-test"`, `W/"s-test"`, `W/"with,comma", "s-test"`, `*`, `*, "s-test"`, `"s-test" "other"`, `W/"s-test`, "\t, ,", `"s-test", "bad tag"`} {
		f.Add(seed)
	}
	pattern := regexp.MustCompile(`^[ \t]*(?:,[ \t]*)*(?:W/)?("[\x21\x23-\x7e\x{0080}-\x{00ff}]*")[ \t]*(,|$)`)
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 64<<10 {
			return
		}
		const tag = `"s-test"`
		// The grammar operates on field bytes. Encode obs-text bytes before the
		// Unicode-aware regexp so an invalid UTF-8 byte remains valid obs-text.
		var value strings.Builder
		for i := 0; i < len(input); i++ {
			value.WriteRune(rune(input[i]))
		}
		rest := value.String()
		want := strings.Trim(rest, " \t") == "*"
		if !want {
			for strings.Trim(rest, " \t,") != "" {
				match := pattern.FindStringSubmatch(rest)
				if match == nil {
					want = false
					break
				}
				want = want || match[1] == tag
				rest = rest[len(match[0]):]
			}
		}
		if got := matchesETag([]string{input}, tag); got != want {
			t.Fatalf("field %q: matched %v, grammar accepted %v", input, got, want)
		}
		if !matchesETag([]string{`"other"`, `W/"s-test"`}, tag) {
			t.Fatal("multiple field lines did not match weakly")
		}
	})
}
