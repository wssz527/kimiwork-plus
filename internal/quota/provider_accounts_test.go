package quota_test

import (
	"context"
	"errors"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/quota"
)

func TestProviderAccountReadings(t *testing.T) {
	denied := false
	r := &recorder{reply: func(c call) (int, string) {
		if c.Method != "GET" || c.Body != "" {
			t.Errorf("non-read request to %s", c.URL)
		}
		if c.URL == "https://opencode.ai/zen/go/v1/usage" {
			if c.Headers["Authorization"] != "Bearer code-access" || c.Headers["X-Opencode-Org-Id"] != "workspace" {
				t.Error("Go credentials")
			}
			if denied {
				return 403, `{}`
			}
			return 200, `{"usage":{"rolling":{"percent":0,"resetsAt":"2026-12-27T16:00:00Z"},"weekly":{"percent":20.5},"monthly":{"percent":100}}}`
		}
		if c.Headers["Authorization"] != "Bearer design-control" {
			t.Error("control credentials")
		}
		switch c.URL {
		case "https://amr-api.open-design.ai/api/v1/workspaces/current":
			return 200, `{"activeWorkspaceId":"active","workspaceId":"other"}`
		case "https://amr-api.open-design.ai/api/v1/workspaces/active/billing/preflight":
			return 200, `{"codingPlan":{"eligible":true,"windows":[{"durationSeconds":604800,"usedCredits":"22","limitCredits":"100"},{"durationSeconds":18000,"usedCredits":0,"limitCredits":10,"resetsAt":"2026-12-27T16:00:00Z"},{"durationSeconds":60,"limitCredits":100}]}}`
		case "https://amr-api.open-design.ai/api/v1/billing/summary":
			return 200, `{"balanceUsd":"0.00"}`
		default:
			t.Errorf("unexpected request to %s", c.URL)
			return 500, `{}`
		}
	}}
	a := manager(t, quota.Options{HTTPClient: r.client()})
	code := quota.ProviderAccount{ID: "primary", Name: "OpenCode", Preset: "opencode-go", Identity: "first", Access: func(context.Context) (string, string, error) { return "code-access", "workspace", nil }}
	design := quota.ProviderAccount{ID: "design", Name: "Open Design", Preset: "opendesign", Identity: "second", Access: func(context.Context) (string, string, error) { return "design-control", "", nil }}
	a.SetProviderAccounts([]quota.ProviderAccount{code, design})
	if len(a.State().Cards) != 2 || len(r.calls) != 0 {
		t.Fatal("unexpected background request")
	}
	a.Refresh(t.Context(), nil, true)
	records := a.State().Records
	if len(records) != 6 {
		t.Fatalf("got %d records", len(records))
	}
	for i, want := range []float64{100, 79.5, 0, 10, 78, 0} {
		if records[i].Remaining == nil || *records[i].Remaining != want {
			t.Fatalf("remaining in window %d", i)
		}
	}
	if records[0].ResetAt == nil || records[3].ResetAt == nil || *records[5].Unit != "USD" || *records[3].Unit != "credits" {
		t.Fatal("units and reset times")
	}
	denied = true
	a.SetProviderAccounts([]quota.ProviderAccount{code})
	a.Refresh(t.Context(), nil, true)
	if row := a.State().Records[0]; !row.Stale || *row.ErrorReason != "opencode_plan_unavailable" || *row.Remaining != 100 {
		t.Fatal("last good reading lost on failure")
	}
	code.Identity = "another"
	a.SetProviderAccounts([]quota.ProviderAccount{code})
	a.Refresh(t.Context(), nil, true)
	if row := a.State().Records[0]; row.Remaining != nil || *row.ErrorReason != "opencode_plan_unavailable" {
		t.Fatal("unavailable plan must have no reading")
	}
	code.Access = func(context.Context) (string, string, error) { return "", "", errors.New("expired") }
	a.SetProviderAccounts([]quota.ProviderAccount{code})
	a.Refresh(t.Context(), nil, true)
	if row := a.State().Records[0]; row.Remaining != nil || *row.ErrorReason != "provider_login_required" {
		t.Fatal("expired login")
	}
	a.SetProviderAccounts(nil)
	if len(a.State().Records) != 0 {
		t.Fatal("account removed")
	}
}
