package quota

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

// Documented read-only vendor balance & coding-plan quota endpoints.
// Built-in adapters always hit fixed official HTTPS hosts so editing the config
// file on disk can never redirect a vendor credential to a private address.
const (
	MiniMaxCodingCNPercentEndpoint     = "https://api.minimax.cn/backend/account/token_plan/remains_percent"
	MiniMaxCodingCNLegacyEndpoint      = "https://api.minimaxi.com/v1/api/openplatform/coding_plan/remains"
	MiniMaxCodingGlobalPercentEndpoint = "https://api.minimax.io/backend/account/token_plan/remains_percent"
	MiniMaxCodingGlobalLegacyEndpoint  = "https://api.minimax.io/v1/api/openplatform/coding_plan/remains"
	ZhipuCodingCNEndpoint              = "https://open.bigmodel.cn/api/monitor/usage/quota/limit"
	ZaiCodingGlobalEndpoint            = "https://api.z.ai/api/monitor/usage/quota/limit"
	SiliconFlowEndpoint                = "https://api.siliconflow.cn/v1/user/info"
	OpenRouterKeyEndpoint              = "https://openrouter.ai/api/v1/key"
	OpenRouterCreditsEndpoint          = "https://openrouter.ai/api/v1/credits"
)

// newAPIQuotaPerUSD is the standard One-API / New-API quota unit conversion
// factor (500,000 internal quota points = 1 USD).
const newAPIQuotaPerUSD = 500000.0

// NormalizeRelayOrigin extracts the bare origin (scheme://host[:port]) from a
// relay base URL and runs it through the same static safety gate as custom
// endpoints (public HTTPS or loopback only, no credentials/query/fragment).
func NormalizeRelayOrigin(raw string) CheckResult {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxURLChars || isControl(trimmed) {
		return CheckResult{Code: "invalid_endpoint"}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return CheckResult{Code: "invalid_endpoint"}
	}
	if parsed.User != nil || parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(trimmed, "#") {
		return CheckResult{Code: "invalid_endpoint"}
	}
	origin := parsed.Scheme + "://" + parsed.Host
	return CheckEndpoint(origin)
}

func parsePercentValue(raw any) *float64 {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "%"))
		return ToAmount(trimmed)
	default:
		return ToAmount(raw)
	}
}

func clampPercent(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return round6(value)
}

func resolveResetTime(endRaw, remainsRaw any, nowMS int64) *int64 {
	if ts := ToTimestamp(endRaw); ts != nil {
		return ts
	}
	if rem := ToAmount(remainsRaw); rem != nil && *rem > 0 && nowMS > 0 {
		// MiniMax returns remains_time in milliseconds (or seconds on older endpoints).
		delta := int64(*rem)
		if delta < 1000*60*60*24*30 && delta < 100000 {
			delta *= 1000
		}
		ts := nowMS + delta
		return &ts
	}
	return nil
}

// ParseMiniMaxCodingQuota parses both the modern MiniMax Token Plan / M Plan
// `remains_percent` payload (`current_interval_used_percent` / `current_weekly_used_percent`)
// and the legacy `coding_plan/remains` count payload (`current_interval_total_count`
// / `current_interval_usage_count`, where `usage_count` reports remaining count).
func ParseMiniMaxCodingQuota(document any, nowMS int64) (Parsed, string) {
	object, ok := document.(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	if baseResp, ok := object["base_resp"].(map[string]any); ok {
		if code := ToAmount(baseResp["status_code"]); code != nil && *code != 0 {
			c := int(*code)
			if c == 1004 || c == 2049 || c == 401 || c == 403 {
				return Parsed{}, "auth_rejected"
			}
			return Parsed{}, "upstream_error"
		}
	}
	remains, ok := object["model_remains"].([]any)
	if !ok {
		if data, okData := object["data"].(map[string]any); okData {
			remains, ok = data["model_remains"].([]any)
		}
	}
	if !ok || len(remains) == 0 {
		return Parsed{}, "invalid_response"
	}

	// Select the canonical shared pool row ("general" if present, otherwise first valid row).
	var primary map[string]any
	for _, item := range remains {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(stringOf(row["model_name"])), "general") {
			primary = row
			break
		}
		if primary == nil {
			primary = row
		}
	}
	if primary == nil {
		return Parsed{}, "invalid_response"
	}

	records := []Record{}
	parts := []Part{}

	// 5-hour / interval window.
	if usedPct := parsePercentValue(primary["current_interval_used_percent"]); usedPct != nil {
		used := clampPercent(*usedPct)
		limit := 100.0
		rem := round6(100.0 - used)
		records = append(records, Record{
			Kind:        "coding_plan",
			Unit:        str("%"),
			WindowLabel: str("5 小时窗口"),
			Limit:       &limit,
			Used:        &used,
			Remaining:   &rem,
			ResetAt:     resolveResetTime(primary["end_time"], primary["remains_time"], nowMS),
		})
	} else if total := ToAmount(primary["current_interval_total_count"]); total != nil && *total > 0 {
		if remainingCount := ToAmount(primary["current_interval_usage_count"]); remainingCount != nil && *remainingCount >= 0 {
			remCnt := math.Min(*total, *remainingCount)
			remPct := clampPercent(remCnt / *total * 100.0)
			usedPct := round6(100.0 - remPct)
			limit := 100.0
			records = append(records, Record{
				Kind:        "coding_plan",
				Unit:        str("%"),
				WindowLabel: str("5 小时窗口"),
				Limit:       &limit,
				Used:        &usedPct,
				Remaining:   &remPct,
				ResetAt:     resolveResetTime(primary["end_time"], primary["remains_time"], nowMS),
			})
			parts = append(parts,
				Part{Label: "5 小时剩余", Amount: round6(remCnt), Unit: str("次")},
				Part{Label: "5 小时总额", Amount: round6(*total), Unit: str("次")},
			)
		}
	}

	// Weekly window.
	if weeklyUsedPct := parsePercentValue(primary["current_weekly_used_percent"]); weeklyUsedPct != nil {
		used := clampPercent(*weeklyUsedPct)
		limit := 100.0
		rem := round6(100.0 - used)
		records = append(records, Record{
			Kind:        "coding_plan",
			Unit:        str("%"),
			WindowLabel: str("每周窗口"),
			Limit:       &limit,
			Used:        &used,
			Remaining:   &rem,
			ResetAt:     resolveResetTime(primary["weekly_end_time"], primary["weekly_remains_time"], nowMS),
		})
	} else if total := ToAmount(primary["current_weekly_total_count"]); total != nil && *total > 0 {
		if remainingCount := ToAmount(primary["current_weekly_usage_count"]); remainingCount != nil && *remainingCount >= 0 {
			remCnt := math.Min(*total, *remainingCount)
			remPct := clampPercent(remCnt / *total * 100.0)
			usedPct := round6(100.0 - remPct)
			limit := 100.0
			records = append(records, Record{
				Kind:        "coding_plan",
				Unit:        str("%"),
				WindowLabel: str("每周窗口"),
				Limit:       &limit,
				Used:        &usedPct,
				Remaining:   &remPct,
				ResetAt:     resolveResetTime(primary["weekly_end_time"], primary["weekly_remains_time"], nowMS),
			})
			parts = append(parts,
				Part{Label: "每周剩余", Amount: round6(remCnt), Unit: str("次")},
				Part{Label: "每周总额", Amount: round6(*total), Unit: str("次")},
			)
		}
	}

	if len(records) == 0 {
		return Parsed{}, "invalid_response"
	}
	return Parsed{Records: records, Parts: parts}, ""
}

// ParseZhipuCodingQuota parses the Zhipu BigModel / Z.AI GLM Coding Plan
// `/api/monitor/usage/quota/limit` response.
func ParseZhipuCodingQuota(document any) (Parsed, string) {
	object, ok := document.(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	if code := ToAmount(object["code"]); code != nil {
		c := int(*code)
		if c != 200 && c != 0 {
			if c == 401 || c == 403 || (c >= 1000 && c < 1100) {
				return Parsed{}, "auth_rejected"
			}
			return Parsed{}, "upstream_error"
		}
	}
	if success, ok := object["success"].(bool); ok && !success {
		return Parsed{}, "auth_rejected"
	}
	data, ok := object["data"].(map[string]any)
	if !ok {
		data = object
	}
	limits, ok := data["limits"].([]any)
	if !ok || len(limits) == 0 {
		return Parsed{}, "invalid_response"
	}
	records := []Record{}
	for _, raw := range limits {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		pct := parsePercentValue(item["percentage"])
		if pct == nil {
			usage := ToAmount(item["usage"])
			cur := ToAmount(item["currentValue"])
			if usage != nil && *usage > 0 && cur != nil && *cur >= 0 {
				v := (*cur / *usage) * 100.0
				pct = &v
			}
		}
		if pct == nil || *pct < 0 || *pct > 1000 {
			continue
		}
		used := clampPercent(*pct)
		limit := 100.0
		rem := round6(100.0 - used)
		label := zhipuWindowLabel(strings.TrimSpace(stringOf(item["type"])), ToAmount(item["unit"]))
		records = append(records, Record{
			Kind:        "coding_plan",
			Unit:        str("%"),
			WindowLabel: &label,
			Limit:       &limit,
			Used:        &used,
			Remaining:   &rem,
			ResetAt:     ToTimestamp(item["nextResetTime"]),
		})
	}
	if len(records) == 0 {
		return Parsed{}, "invalid_response"
	}
	return Parsed{Records: records, Parts: []Part{}}, ""
}

func zhipuWindowLabel(kind string, unit *float64) string {
	u := 0
	if unit != nil {
		u = int(*unit)
	}
	switch strings.ToUpper(kind) {
	case "TOKENS_LIMIT":
		switch u {
		case 3:
			return "5 小时窗口"
		case 6:
			return "每周窗口"
		default:
			return "Token 额度窗口"
		}
	case "TIME_LIMIT":
		if u == 5 {
			return "月度工具 / MCP 窗口"
		}
		return "时长额度窗口"
	default:
		return "套餐额度窗口"
	}
}

// ParseSiliconFlowBalance parses `GET https://api.siliconflow.cn/v1/user/info`.
func ParseSiliconFlowBalance(document any) (Parsed, string) {
	object, ok := document.(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	if status, ok := object["status"].(bool); ok && !status {
		return Parsed{}, "auth_rejected"
	}
	if code := ToAmount(object["code"]); code != nil && int(*code) != 20000 && int(*code) != 0 {
		return Parsed{}, "auth_rejected"
	}
	data, ok := object["data"].(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	total := ToAmount(data["totalBalance"])
	if total == nil {
		total = ToAmount(data["balance"])
	}
	if total == nil {
		return Parsed{}, "invalid_response"
	}
	parts := []Part{}
	charge := ToAmount(data["chargeBalance"])
	bonus := ToAmount(data["balance"])
	if charge != nil {
		parts = append(parts, Part{Label: "充值", Amount: *charge, Unit: str("CNY")})
	}
	if bonus != nil && (charge != nil || *bonus != *total) {
		parts = append(parts, Part{Label: "赠金", Amount: *bonus, Unit: str("CNY")})
	}
	return Parsed{
		Records: []Record{{Kind: "api_balance", Unit: str("CNY"), Remaining: total}},
		Parts:   parts,
	}, ""
}

// ParseOpenRouterKey parses `GET https://openrouter.ai/api/v1/key`. The second
// return value reports whether the key has an explicit spending limit configured.
func ParseOpenRouterKey(document any) (Parsed, bool, string) {
	object, ok := document.(map[string]any)
	if !ok {
		return Parsed{}, false, "invalid_response"
	}
	data, ok := object["data"].(map[string]any)
	if !ok {
		return Parsed{}, false, "invalid_response"
	}
	limit := ToAmount(data["limit"])
	rem := ToAmount(data["limit_remaining"])
	usage := ToAmount(data["usage"])
	if limit == nil && rem == nil && usage == nil {
		return Parsed{}, false, "invalid_response"
	}
	if rem == nil && limit != nil && usage != nil {
		v := round6(math.Max(0, *limit-*usage))
		rem = &v
	}
	parts := []Part{}
	if v := ToAmount(data["usage_daily"]); v != nil {
		parts = append(parts, Part{Label: "今日已用", Amount: *v, Unit: str("USD")})
	}
	if v := ToAmount(data["usage_weekly"]); v != nil {
		parts = append(parts, Part{Label: "本周已用", Amount: *v, Unit: str("USD")})
	}
	if v := ToAmount(data["usage_monthly"]); v != nil {
		parts = append(parts, Part{Label: "本月已用", Amount: *v, Unit: str("USD")})
	}
	if freeObj, ok := data["free_model_daily_requests"].(map[string]any); ok {
		if v := ToAmount(freeObj["remaining"]); v != nil {
			parts = append(parts, Part{Label: "今日免费请求剩余", Amount: *v, Unit: str("次")})
		}
	}
	var window *string
	if limit == nil && rem == nil {
		window = str("按量累计消费")
	}
	hasLimit := limit != nil || rem != nil
	return Parsed{
		Records: []Record{{Kind: "api_balance", Unit: str("USD"), WindowLabel: window, Limit: limit, Used: usage, Remaining: rem}},
		Parts:   parts,
	}, hasLimit, ""
}

// ParseOpenRouterCredits parses `GET https://openrouter.ai/api/v1/credits`.
func ParseOpenRouterCredits(document any) (Parsed, string) {
	object, ok := document.(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	data, ok := object["data"].(map[string]any)
	if !ok {
		data = object
	}
	total := ToAmount(data["total_credits"])
	used := ToAmount(data["total_usage"])
	if total == nil {
		return Parsed{}, "invalid_response"
	}
	var rem *float64
	if used != nil {
		v := round6(math.Max(0, *total-*used))
		rem = &v
	} else {
		v := *total
		rem = &v
	}
	return Parsed{
		Records: []Record{{Kind: "api_balance", Unit: str("USD"), WindowLabel: str("账户余额"), Limit: total, Used: used, Remaining: rem}},
		Parts:   []Part{},
	}, ""
}

// ParseNewAPITokenUsage parses One-API / New-API / Veloera / Done-Hub
// `GET <origin>/api/usage/token`.
func ParseNewAPITokenUsage(document any) (Parsed, string) {
	object, ok := document.(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	if flag, ok := object["code"].(bool); ok && !flag {
		return Parsed{}, "invalid_response"
	}
	if flag, ok := object["success"].(bool); ok && !flag {
		return Parsed{}, "invalid_response"
	}
	data, ok := object["data"].(map[string]any)
	if !ok {
		if stringOf(object["object"]) == "token_usage" {
			data = object
		} else {
			return Parsed{}, "invalid_response"
		}
	}
	grantedRaw := ToAmount(data["total_granted"])
	usedRaw := ToAmount(data["total_used"])
	availRaw := ToAmount(data["total_available"])
	unlimited, _ := data["unlimited_quota"].(bool)
	expiresAt := ToTimestamp(data["expires_at"])

	scale := func(p *float64) *float64 {
		if p == nil {
			return nil
		}
		v := round6(*p / newAPIQuotaPerUSD)
		return &v
	}
	limitUSD := scale(grantedRaw)
	usedUSD := scale(usedRaw)
	remUSD := scale(availRaw)

	if unlimited {
		if usedUSD == nil {
			zero := 0.0
			usedUSD = &zero
		}
		return Parsed{
			Records: []Record{{Kind: "api_balance", Unit: str("USD"), WindowLabel: str("无限额令牌"), Used: usedUSD, ResetAt: expiresAt}},
			Parts:   []Part{},
		}, ""
	}
	if remUSD == nil && limitUSD != nil && usedUSD != nil {
		v := round6(math.Max(0, *limitUSD-*usedUSD))
		remUSD = &v
	}
	if remUSD == nil && limitUSD == nil && usedUSD == nil {
		return Parsed{}, "invalid_response"
	}
	parts := []Part{}
	if usedUSD != nil {
		parts = append(parts, Part{Label: "已用", Amount: *usedUSD, Unit: str("USD")})
	}
	if limitUSD != nil {
		parts = append(parts, Part{Label: "总额", Amount: *limitUSD, Unit: str("USD")})
	}
	return Parsed{
		Records: []Record{{Kind: "api_balance", Unit: str("USD"), WindowLabel: str("令牌余额"), Limit: limitUSD, Used: usedUSD, Remaining: remUSD, ResetAt: expiresAt}},
		Parts:   parts,
	}, ""
}

// ParseOpenAIBilling parses OpenAI-compatible relay billing responses from
// `/v1/dashboard/billing/subscription` and `/v1/dashboard/billing/usage`.
func ParseOpenAIBilling(subDoc, usageDoc any) (Parsed, string) {
	sub, ok := subDoc.(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	limit := ToAmount(sub["hard_limit_usd"])
	if limit == nil {
		limit = ToAmount(sub["system_hard_limit_usd"])
	}
	if limit == nil {
		limit = ToAmount(sub["soft_limit_usd"])
	}
	if limit == nil {
		return Parsed{}, "invalid_response"
	}
	accessUntil := ToTimestamp(sub["access_until"])

	var usedUSD *float64
	if usageObj, ok := usageDoc.(map[string]any); ok {
		if totalCents := ToAmount(usageObj["total_usage"]); totalCents != nil && *totalCents >= 0 {
			v := round6(*totalCents / 100.0)
			usedUSD = &v
		}
	}

	// One-API / New-API often encode unlimited quota as 100,000,000 USD.
	if *limit >= 1e8 {
		if usedUSD == nil {
			zero := 0.0
			usedUSD = &zero
		}
		return Parsed{
			Records: []Record{{Kind: "api_balance", Unit: str("USD"), WindowLabel: str("无限额令牌"), Used: usedUSD, ResetAt: accessUntil}},
			Parts:   []Part{},
		}, ""
	}
	var remUSD *float64
	if usedUSD != nil {
		v := round6(math.Max(0, *limit-*usedUSD))
		remUSD = &v
	}
	parts := []Part{}
	if usedUSD != nil {
		parts = append(parts, Part{Label: "已用", Amount: *usedUSD, Unit: str("USD")})
	}
	parts = append(parts, Part{Label: "总额", Amount: *limit, Unit: str("USD")})
	return Parsed{
		Records: []Record{{Kind: "api_balance", Unit: str("USD"), WindowLabel: str("账单额度"), Limit: limit, Used: usedUSD, Remaining: remUSD, ResetAt: accessUntil}},
		Parts:   parts,
	}, ""
}

// ParseGenericCredits parses relay `/v1/credits` or `/api/v1/credits` replies.
func ParseGenericCredits(document any) (Parsed, string) {
	if parsed, code := ParseOpenRouterCredits(document); code == "" {
		return parsed, ""
	}
	object, ok := document.(map[string]any)
	if !ok {
		return Parsed{}, "invalid_response"
	}
	data, ok := object["data"].(map[string]any)
	if !ok {
		data = object
	}
	for _, key := range []string{"remaining", "available_balance", "balance", "credits"} {
		if val := ToAmount(data[key]); val != nil {
			return Parsed{
				Records: []Record{{Kind: "api_balance", Unit: str("USD"), WindowLabel: str("中转余额"), Remaining: val}},
				Parts:   []Part{},
			}, ""
		}
	}
	return Parsed{}, "invalid_response"
}

func (a *Accounts) fetchBearer(ctx context.Context, ref, endpoint, secret string) (any, string, *int) {
	return a.fetch(ctx, ref, &httpTarget{
		url:     endpoint,
		method:  "GET",
		headers: map[string]string{"Accept": "application/json", "Authorization": "Bearer " + secret},
	})
}

func (a *Accounts) fetchAndParseMulti(ctx context.Context, source Source, secret string) (Parsed, string, *int) {
	switch source.Adapter {
	case "minimax-coding-cn", "minimax-coding-global":
		primary := MiniMaxCodingCNPercentEndpoint
		fallback := MiniMaxCodingCNLegacyEndpoint
		if source.Adapter == "minimax-coding-global" {
			primary = MiniMaxCodingGlobalPercentEndpoint
			fallback = MiniMaxCodingGlobalLegacyEndpoint
		}
		doc, code, status := a.fetchBearer(ctx, source.CredentialRef, primary, secret)
		if code == "" {
			if parsed, parseCode := ParseMiniMaxCodingQuota(doc, a.now()); parseCode == "" {
				return parsed, "", nil
			} else if parseCode == "auth_rejected" {
				return Parsed{}, parseCode, status
			}
		}
		doc2, code2, status2 := a.fetchBearer(ctx, source.CredentialRef, fallback, secret)
		if code2 == "" {
			if parsed, parseCode := ParseMiniMaxCodingQuota(doc2, a.now()); parseCode == "" {
				return parsed, "", nil
			} else {
				return Parsed{}, parseCode, status2
			}
		}
		if code == "auth_rejected" || code2 == "auth_rejected" {
			return Parsed{}, "auth_rejected", status2
		}
		if code != "" {
			return Parsed{}, code, status
		}
		return Parsed{}, code2, status2

	case "openrouter":
		doc, code, status := a.fetchBearer(ctx, source.CredentialRef, OpenRouterKeyEndpoint, secret)
		if code != "" {
			// If /key failed for a management key, try /credits directly.
			if doc2, code2, _ := a.fetchBearer(ctx, source.CredentialRef, OpenRouterCreditsEndpoint, secret); code2 == "" {
				if parsed, parseCode := ParseOpenRouterCredits(doc2); parseCode == "" {
					return parsed, "", nil
				}
			}
			return Parsed{}, code, status
		}
		parsed, hasLimit, parseCode := ParseOpenRouterKey(doc)
		if parseCode != "" {
			return Parsed{}, parseCode, status
		}
		if !hasLimit {
			if doc2, code2, _ := a.fetchBearer(ctx, source.CredentialRef, OpenRouterCreditsEndpoint, secret); code2 == "" {
				if creditParsed, creditCode := ParseOpenRouterCredits(doc2); creditCode == "" {
					creditParsed.Parts = append(creditParsed.Parts, parsed.Parts...)
					return creditParsed, "", nil
				}
			}
		}
		return parsed, "", nil

	case "relay-auto":
		return a.fetchAndParseRelayAuto(ctx, source, secret)
	}
	return Parsed{}, "unsupported_source", nil
}

func (a *Accounts) fetchAndParseRelayAuto(ctx context.Context, source Source, secret string) (Parsed, string, *int) {
	check := NormalizeRelayOrigin(source.Endpoint)
	if !check.OK {
		return Parsed{}, check.Code, nil
	}
	origin := strings.TrimRight(check.Href, "/")
	sawAuthError := false
	var lastStatus *int

	recordErr := func(code string, status *int) {
		if code == "auth_rejected" {
			sawAuthError = true
		}
		if status != nil {
			lastStatus = status
		}
	}

	// 1. New-API / One-API token usage endpoint.
	if doc, code, status := a.fetchBearer(ctx, source.CredentialRef, origin+"/api/usage/token", secret); code == "" {
		if parsed, parseCode := ParseNewAPITokenUsage(doc); parseCode == "" {
			return parsed, "", nil
		}
	} else {
		recordErr(code, status)
	}

	// 2. OpenAI-compatible dashboard billing endpoints (try /v1/dashboard first, then /dashboard).
	now := time.UnixMilli(a.now()).UTC()
	startDate := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	endDate := now.Add(24 * time.Hour).Format("2006-01-02")
	usageQuery := fmt.Sprintf("?start_date=%s&end_date=%s", startDate, endDate)

	for _, prefix := range []string{"/v1/dashboard/billing", "/dashboard/billing"} {
		subDoc, code, status := a.fetchBearer(ctx, source.CredentialRef, origin+prefix+"/subscription", secret)
		if code != "" {
			recordErr(code, status)
			continue
		}
		usageDoc, _, _ := a.fetchBearer(ctx, source.CredentialRef, origin+prefix+"/usage"+usageQuery, secret)
		if parsed, parseCode := ParseOpenAIBilling(subDoc, usageDoc); parseCode == "" {
			return parsed, "", nil
		}
	}

	// 3. Generic /v1/credits or /api/v1/credits.
	for _, path := range []string{"/v1/credits", "/api/v1/credits"} {
		doc, code, status := a.fetchBearer(ctx, source.CredentialRef, origin+path, secret)
		if code != "" {
			recordErr(code, status)
			continue
		}
		if parsed, parseCode := ParseGenericCredits(doc); parseCode == "" {
			return parsed, "", nil
		}
	}

	if sawAuthError {
		return Parsed{}, "auth_rejected", lastStatus
	}
	return Parsed{}, "relay_balance_unsupported", lastStatus
}
