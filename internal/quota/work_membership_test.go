package quota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseWorkSubscriptionStatsPaidWithCodeShare(t *testing.T) {
	doc := map[string]any{
		"subscriptionBalance": map[string]any{
			"unit":              "UNIT_CREDIT",
			"type":              "SUBSCRIPTION",
			"amountUsedRatio":   0.42,
			"kimiCodeUsedRatio": 0.14,
			"expireTime":        "2026-12-31T16:00:00Z",
		},
		"ratelimit5h": map[string]any{
			"enabled":   true,
			"ratio":     0.05,
			"resetTime": "2026-12-17T13:00:00Z",
		},
		"ratelimit7d": map[string]any{
			"enabled": false,
			"ratio":   0.9,
		},
	}
	windows := ParseWorkSubscriptionStatsReply(doc)
	if len(windows) != 3 {
		t.Fatalf("expected 3 windows (month_total, month_code, 5h), got %+v", windows)
	}
	if windows[0].Key != "limit_month_total" || windows[0].UsedPercent != 42 || windows[0].Label != "月总额度" {
		t.Fatalf("unexpected month total: %+v", windows[0])
	}
	if windows[1].Key != "limit_month_code" || windows[1].UsedPercent != 14 {
		t.Fatalf("unexpected month code: %+v", windows[1])
	}
	if windows[2].Key != "limit_5h" || windows[2].UsedPercent != 5 {
		t.Fatalf("unexpected 5h window: %+v", windows[2])
	}
}

func TestFetchWorkMembershipQuotaFreeAccountFallbackToGetSubscription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer valid-tok" {
			http.Error(w, `{"code":"unauthenticated"}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/stats":
			_, _ = w.Write([]byte(`{"overdrawn":false}`))
		case "/sub":
			_, _ = w.Write([]byte(`{
				"subscribed": false,
				"balances": [
					{"unit":"UNIT_CREDIT","type":"GIFT","amount":"1000","amountLeft":"750","expireTime":"2026-12-25T00:00:00Z"}
				]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevStats, prevSub := workMembershipStatsURL, workMembershipSubURL
	workMembershipStatsURL = srv.URL + "/stats"
	workMembershipSubURL = srv.URL + "/sub"
	defer func() {
		workMembershipStatsURL = prevStats
		workMembershipSubURL = prevSub
	}()

	windows, code, _ := FetchWorkMembershipQuota(context.Background(), srv.Client(), []string{"expired-tok", "valid-tok"})
	if code != "" {
		t.Fatalf("expected success after token fallback, got code=%q", code)
	}
	if len(windows) != 1 || windows[0].Key != "limit_month_total" || windows[0].Label != "免费额度" || windows[0].UsedPercent != 25 || windows[0].RemainingPercent != 75 {
		t.Fatalf("unexpected free account windows: %+v", windows)
	}
}

func TestFetchWorkMembershipQuotaFreeAccountWithSubscriptionBalanceLabeledFree(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stats":
			// Kimi 3.2.33 returns subscriptionBalance even for free accounts, often omitting zero amountUsedRatio.
			_, _ = w.Write([]byte(`{
				"subscriptionBalance": {
					"unit": "UNIT_CREDIT",
					"type": "SUBSCRIPTION",
					"expireTime": "2027-01-17T01:39:00Z"
				}
			}`))
		case "/sub":
			_, _ = w.Write([]byte(`{
				"subscribed": false,
				"subscription": {"goods": {"membershipLevel": "MEMBERSHIP_LEVEL_FREE"}}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevStats, prevSub := workMembershipStatsURL, workMembershipSubURL
	workMembershipStatsURL = srv.URL + "/stats"
	workMembershipSubURL = srv.URL + "/sub"
	defer func() {
		workMembershipStatsURL = prevStats
		workMembershipSubURL = prevSub
	}()

	windows, code, _ := FetchWorkMembershipQuota(context.Background(), srv.Client(), []string{"free-tok"})
	if code != "" {
		t.Fatalf("expected success, got code=%q", code)
	}
	if len(windows) != 1 || windows[0].Key != "limit_month_total" || windows[0].Label != "免费额度" || windows[0].UsedPercent != 0 || windows[0].RemainingPercent != 100 {
		t.Fatalf("free account subscriptionBalance must be labeled 免费额度 with 100%% remaining, got %+v", windows)
	}
}

func TestFetchWorkMembershipQuotaPaidAccountRetainsMonthlyLabel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stats":
			_, _ = w.Write([]byte(`{
				"subscriptionBalance": {
					"unit": "UNIT_CREDIT",
					"type": "SUBSCRIPTION",
					"amountUsedRatio": 0.35,
					"kimiCodeUsedRatio": 0.12,
					"expireTime": "2027-01-17T01:39:00Z"
				}
			}`))
		case "/sub":
			_, _ = w.Write([]byte(`{
				"subscribed": true,
				"subscription": {"goods": {"membershipLevel": "MEMBERSHIP_LEVEL_ALLEGRETTO"}}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevStats, prevSub := workMembershipStatsURL, workMembershipSubURL
	workMembershipStatsURL = srv.URL + "/stats"
	workMembershipSubURL = srv.URL + "/sub"
	defer func() {
		workMembershipStatsURL = prevStats
		workMembershipSubURL = prevSub
	}()

	windows, code, _ := FetchWorkMembershipQuota(context.Background(), srv.Client(), []string{"paid-tok"})
	if code != "" {
		t.Fatalf("expected success, got code=%q", code)
	}
	if len(windows) != 2 || windows[0].Label != "月总额度" || windows[1].Key != "limit_month_code" {
		t.Fatalf("paid account must retain 月总额度 + month_code, got %+v", windows)
	}
}
