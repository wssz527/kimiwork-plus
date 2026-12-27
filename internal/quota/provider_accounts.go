package quota

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type ProviderAccount struct {
	ID, Name, Preset, Identity string
	Access                     func(context.Context) (key, org string, err error)
}

func (a *Accounts) SetProviderAccounts(accounts []ProviderAccount) {
	a.mu.Lock()
	defer a.mu.Unlock()
	old := map[string]uint64{}
	kept := make([]Source, 0, len(a.sources)+len(accounts))
	for _, source := range a.sources {
		if source.provider != nil {
			old[source.SourceID] = source.generation
		} else {
			kept = append(kept, source)
		}
	}
	for _, account := range accounts {
		if account.Access == nil {
			continue
		}
		digest := sha256.Sum256([]byte(account.ID + "\x00" + account.Identity + "\x00" + account.Preset))
		id := fmt.Sprintf("provider-%x", digest[:12])
		generation := old[id]
		delete(old, id)
		if generation == 0 {
			a.sourceGeneration++
			generation = a.sourceGeneration
		}
		name := account.Name
		if account.Preset == "opencode-zen" {
			name += " · Go"
		}
		kept = append(kept, Source{SourceID: id, ProviderID: account.Preset, SourceName: name, Adapter: account.Preset,
			CredentialRef: "provider:" + account.ID, Supported: true, Kind: "coding_plan", provider: &account, generation: generation})
	}
	for id := range old {
		delete(a.readings, id)
	}
	a.sources = kept
}

func (a *Accounts) readProvider(ctx context.Context, source Source, key, org string) (Parsed, string, *int) {
	ref := source.CredentialRef
	if source.Adapter == "opencode-go" || source.Adapter == "opencode-zen" {
		headers := map[string]string{"Accept": "application/json", "Authorization": "Bearer " + key}
		if org != "" {
			headers["x-opencode-org-id"] = org
		}
		raw, code, status := a.fetch(ctx, ref, &httpTarget{url: "https://opencode.ai/zen/go/v1/usage", method: http.MethodGet, headers: headers})
		if status != nil && *status == http.StatusForbidden {
			return Parsed{}, "opencode_plan_unavailable", status
		}
		if code != "" {
			return Parsed{}, code, status
		}
		body, _ := raw.(map[string]any)
		usage, _ := body["usage"].(map[string]any)
		var out Parsed
		for _, w := range []struct{ key, label string }{{"rolling", "5 小时"}, {"weekly", "7 天"}, {"monthly", "每月"}} {
			row, _ := usage[w.key].(map[string]any)
			used := ToAmount(row["percent"])
			if used == nil || *used < 0 || *used > 100 {
				continue
			}
			out.Records = append(out.Records, Record{Unit: str("%"), WindowLabel: str(w.label), Used: used, Limit: ToAmount(100), Remaining: ToAmount(100 - *used), ResetAt: ToTimestamp(row["resetsAt"])})
		}
		if len(out.Records) == 0 {
			return Parsed{}, "invalid_response", nil
		}
		return out, "", nil
	}
	if source.Adapter != "opendesign" {
		return Parsed{}, "unsupported_source", nil
	}
	const root = "https://amr-api.open-design.ai/api/v1/"
	raw, code, status := a.fetchBearer(ctx, ref, root+"workspaces/current", key)
	if code != "" {
		return Parsed{}, code, status
	}
	workspace, _ := raw.(map[string]any)
	id := stringOf(workspace["activeWorkspaceId"])
	if id == "" {
		id = stringOf(workspace["workspaceId"])
	}
	if id == "" || len(id) > 180 || strings.ContainsAny(id, "/\\?#%") || id == "." || id == ".." {
		return Parsed{}, "invalid_response", nil
	}
	raw, code, status = a.fetchBearer(ctx, ref, root+"workspaces/"+url.PathEscape(id)+"/billing/preflight", key)
	if code != "" {
		return Parsed{}, code, status
	}
	body, _ := raw.(map[string]any)
	plan, _ := body["codingPlan"].(map[string]any)
	windows, _ := plan["windows"].([]any)
	var out Parsed
	if plan["eligible"] != false {
		type window struct {
			span float64
			row  Record
		}
		var readings []window
		for _, v := range windows {
			w, _ := v.(map[string]any)
			used, limit, span := ToAmount(w["usedCredits"]), ToAmount(w["limitCredits"]), ToAmount(w["durationSeconds"])
			if used == nil || *used < 0 || limit == nil || *limit <= 0 || span == nil || *span <= 0 {
				continue
			}
			label := fmt.Sprintf("%g 小时", *span/3600)
			if math.Mod(*span, 86400) == 0 {
				label = fmt.Sprintf("%g 天", *span/86400)
			}
			readings = append(readings, window{*span, Record{Unit: str("credits"), WindowLabel: str(label), Limit: limit, Used: used, Remaining: ToAmount(math.Max(0, *limit-*used)), ResetAt: ToTimestamp(w["resetsAt"])}})
		}
		sort.SliceStable(readings, func(i, j int) bool { return readings[i].span < readings[j].span })
		for _, item := range readings[:min(len(readings), maxRecordsPerSource-1)] {
			out.Records = append(out.Records, item.row)
		}
	}
	balance := ToAmount(body["balanceUsd"])
	if balance == nil {
		if summary, why, _ := a.fetchBearer(ctx, ref, root+"billing/summary", key); why == "" {
			result, _ := summary.(map[string]any)
			balance = ToAmount(result["balanceUsd"])
		}
	}
	if balance != nil {
		out.Records = append(out.Records, Record{Kind: "api_balance", Unit: str("USD"), WindowLabel: str("钱包"), Remaining: balance})
	}
	if len(out.Records) == 0 {
		return Parsed{}, "invalid_response", nil
	}
	return out, "", nil
}
