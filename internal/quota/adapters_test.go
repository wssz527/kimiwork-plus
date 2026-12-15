package quota_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/quota"
)

func TestMiniMaxCodingQuotaParsesPercentAndLegacyFallback(t *testing.T) {
	// 1. Modern remains_percent payload.
	rec := &recorder{reply: func(c call) (int, string) {
		if c.URL == quota.MiniMaxCodingCNPercentEndpoint {
			return 200, `{"model_remains":[{"model_name":"general","current_interval_used_percent":"8%","current_interval_total_percent":"100%","end_time":1796731215319,"current_weekly_used_percent":"19%","current_weekly_total_percent":"100%","weekly_end_time":1797274352477}]}`
		}
		return 404, `{}`
	}}
	accounts := manager(t, quota.Options{
		Credentials: func(ref string) string { return "sk-cp-test-secret" },
		HTTPClient:  rec.client(),
	})
	if _, err := accounts.AddSource(map[string]any{
		"adapter":       "minimax-coding-cn",
		"sourceId":      "mm-cn",
		"credentialRef": "connection:mm-cn",
	}); err != nil {
		t.Fatal(err)
	}
	report := accounts.Refresh(context.Background(), nil, true)
	if len(report.Results) != 1 || report.Results[0].Status != "ok" {
		t.Fatalf("refresh report = %+v", report.Results)
	}
	state := accounts.State()
	if len(state.Cards) != 1 || len(state.Cards[0].Records) != 2 {
		t.Fatalf("expected 2 windows, got %+v", state.Cards)
	}
	r0, r1 := state.Cards[0].Records[0], state.Cards[0].Records[1]
	if r0.Remaining == nil || *r0.Remaining != 92 || r0.Used == nil || *r0.Used != 8 || *r0.Unit != "%" {
		t.Fatalf("5h window = %+v", r0)
	}
	if r1.Remaining == nil || *r1.Remaining != 81 || r1.Used == nil || *r1.Used != 19 {
		t.Fatalf("weekly window = %+v", r1)
	}

	// 2. Legacy count fallback when remains_percent returns 404.
	recLegacy := &recorder{reply: func(c call) (int, string) {
		if c.URL == quota.MiniMaxCodingGlobalPercentEndpoint {
			return 404, `{"message":"not found"}`
		}
		if c.URL == quota.MiniMaxCodingGlobalLegacyEndpoint {
			return 200, `{"base_resp":{"status_code":0},"model_remains":[{"model_name":"MiniMax-M4","current_interval_total_count":1000,"current_interval_usage_count":750,"end_time":1796731215319}]}`
		}
		return 404, `{}`
	}}
	acc2 := manager(t, quota.Options{
		Credentials: func(ref string) string { return "sk-cp-global-secret" },
		HTTPClient:  recLegacy.client(),
	})
	if _, err := acc2.AddSource(map[string]any{"adapter": "minimax-coding-global", "sourceId": "mm-gl"}); err != nil {
		t.Fatal(err)
	}
	rep2 := acc2.Refresh(context.Background(), nil, true)
	if len(rep2.Results) != 1 || rep2.Results[0].Status != "ok" {
		t.Fatalf("legacy fallback report = %+v", rep2.Results)
	}
	st2 := acc2.State()
	if len(st2.Cards[0].Records) != 1 || *st2.Cards[0].Records[0].Remaining != 75 || *st2.Cards[0].Records[0].Used != 25 {
		t.Fatalf("legacy fallback window = %+v", st2.Cards[0].Records)
	}
}

func TestZhipuSiliconFlowAndOpenRouterAdapters(t *testing.T) {
	rec := &recorder{reply: func(c call) (int, string) {
		switch c.URL {
		case quota.ZhipuCodingCNEndpoint:
			return 200, `{"code":200,"data":{"level":"pro","limits":[{"type":"TOKENS_LIMIT","unit":3,"percentage":16,"nextResetTime":1777819631597},{"type":"TOKENS_LIMIT","unit":6,"percentage":4,"nextResetTime":1778262784969}]}}`
		case quota.SiliconFlowEndpoint:
			return 200, `{"code":20000,"status":true,"data":{"balance":"0.88","chargeBalance":"88.00","totalBalance":"88.88"}}`
		case quota.OpenRouterKeyEndpoint:
			return 200, `{"data":{"limit":null,"limit_remaining":null,"usage":12.5,"usage_daily":1.2,"usage_monthly":12.5}}`
		case quota.OpenRouterCreditsEndpoint:
			return 200, `{"data":{"total_credits":50.0,"total_usage":12.5}}`
		default:
			return 404, `{}`
		}
	}}
	accounts := manager(t, quota.Options{
		Credentials: func(ref string) string { return "sk-test-token" },
		HTTPClient:  rec.client(),
	})
	for _, spec := range []map[string]any{
		{"adapter": "zhipu-coding-cn", "sourceId": "zp"},
		{"adapter": "siliconflow", "sourceId": "sf"},
		{"adapter": "openrouter", "sourceId": "or"},
	} {
		if _, err := accounts.AddSource(spec); err != nil {
			t.Fatalf("AddSource(%v): %v", spec, err)
		}
	}
	report := accounts.Refresh(context.Background(), nil, true)
	for _, res := range report.Results {
		if res.Status != "ok" {
			t.Fatalf("source %s failed: %+v", res.SourceID, res)
		}
	}
	byID := map[string]quota.Card{}
	for _, card := range accounts.State().Cards {
		byID[card.SourceID] = card
	}
	if len(byID["zp"].Records) != 2 || *byID["zp"].Records[0].Remaining != 84 || *byID["zp"].Records[1].Remaining != 96 {
		t.Fatalf("zhipu card = %+v", byID["zp"])
	}
	if *byID["sf"].Records[0].Remaining != 88.88 || *byID["sf"].Records[0].Unit != "CNY" || len(byID["sf"].Parts) != 2 {
		t.Fatalf("siliconflow card = %+v", byID["sf"])
	}
	if *byID["or"].Records[0].Remaining != 37.5 || *byID["or"].Records[0].Limit != 50 || *byID["or"].Records[0].Unit != "USD" {
		t.Fatalf("openrouter card = %+v", byID["or"])
	}
}

func TestRelayAutoAdapterSupportsNewAPIOpenAIBillingCreditsAndRejectsPrivateIPs(t *testing.T) {
	// Reject private/intranet targets at registration.
	accounts := manager(t, quota.Options{
		Credentials: func(ref string) string { return "sk-relay-key" },
	})
	if _, err := accounts.AddSource(map[string]any{
		"adapter":  "relay-auto",
		"sourceId": "bad-private",
		"endpoint": "https://10.0.0.5/v1",
	}); err == nil {
		t.Fatal("private IP relay must be rejected")
	}

	// 1. New-API /api/usage/token (500,000 quota points = 1 USD).
	rec1 := &recorder{reply: func(c call) (int, string) {
		if c.URL == "https://relay1.example.com/api/usage/token" {
			return 200, `{"code":true,"data":{"object":"token_usage","total_granted":10000000,"total_used":2500000,"total_available":7500000,"unlimited_quota":false}}`
		}
		return 404, `{}`
	}}
	acc1 := manager(t, quota.Options{
		Credentials: func(ref string) string { return "sk-relay-1" },
		HTTPClient:  rec1.client(),
	})
	conns1 := []quota.ConnectionView{{ID: "c1", Name: "中转站 A", BaseURL: "https://relay1.example.com/v1", HasCredential: true}}
	if _, err := acc1.PanelAction(context.Background(), quota.PanelPathSources, map[string]any{
		"action": "upsert",
		"source": map[string]any{
			"adapter":    "relay-auto",
			"sourceId":   "relay-c1",
			"sourceName": "中转站 A 余额",
			"auth":       map[string]any{"type": "bearer", "connectionId": "c1"},
		},
	}, conns1); err != nil {
		t.Fatalf("PanelAction upsert relay-auto: %v", err)
	}
	rep1 := acc1.Refresh(context.Background(), nil, true)
	if rep1.Results[0].Status != "ok" {
		t.Fatalf("new-api relay refresh = %+v", rep1.Results[0])
	}
	recRow := acc1.State().Cards[0].Records[0]
	if *recRow.Remaining != 15 || *recRow.Used != 5 || *recRow.Limit != 20 || *recRow.Unit != "USD" {
		t.Fatalf("new-api relay parsed = %+v", recRow)
	}

	// 2. OpenAI-compatible dashboard/billing fallback (cents -> USD).
	rec2 := &recorder{reply: func(c call) (int, string) {
		switch {
		case c.URL == "https://relay2.example.com/v1/dashboard/billing/subscription":
			return 200, `{"hard_limit_usd":100.0,"access_until":1797274352}`
		case c.Method == http.MethodGet && strings.HasPrefix(c.URL, "https://relay2.example.com/v1/dashboard/billing/usage"):
			return 200, `{"total_usage":2345.0}`
		default:
			return 404, `{}`
		}
	}}
	acc2 := manager(t, quota.Options{
		Credentials: func(ref string) string { return "sk-relay-2" },
		HTTPClient:  rec2.client(),
	})
	if _, err := acc2.AddSource(map[string]any{
		"adapter":  "relay-auto",
		"sourceId": "relay-c2",
		"endpoint": "https://relay2.example.com/v1",
	}); err != nil {
		t.Fatal(err)
	}
	rep2 := acc2.Refresh(context.Background(), nil, true)
	if rep2.Results[0].Status != "ok" {
		t.Fatalf("billing relay refresh = %+v", rep2.Results[0])
	}
	recRow2 := acc2.State().Cards[0].Records[0]
	if *recRow2.Remaining != 76.55 || *recRow2.Used != 23.45 || *recRow2.Limit != 100 {
		t.Fatalf("billing relay parsed = %+v", recRow2)
	}

	// 3. Unsupported relay returns clean relay_balance_unsupported without faking 0.
	rec3 := &recorder{reply: func(c call) (int, string) { return 404, `{"error":"not found"}` }}
	acc3 := manager(t, quota.Options{
		Credentials: func(ref string) string { return "sk-relay-3" },
		HTTPClient:  rec3.client(),
	})
	if _, err := acc3.AddSource(map[string]any{
		"adapter":  "relay-auto",
		"sourceId": "relay-c3",
		"endpoint": "https://relay3.example.com/v1",
	}); err != nil {
		t.Fatal(err)
	}
	rep3 := acc3.Refresh(context.Background(), nil, true)
	if rep3.Results[0].Status != "error" || rep3.Results[0].ErrorReason == nil || *rep3.Results[0].ErrorReason != "relay_balance_unsupported" {
		t.Fatalf("unsupported relay = %+v", rep3.Results[0])
	}
}
