package quota

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// WorkMembershipStatsEndpoint is the official Kimi Desktop Connect-RPC endpoint
	// returning monthly subscription balance (total + Kimi Code share), gift balances,
	// and 5h/7d rate-limit windows.
	WorkMembershipStatsEndpoint = "https://www.kimi.com/apiv2/kimi.gateway.membership.v2.MembershipService/GetSubscriptionStats"
	// WorkMembershipSubEndpoint returns account balances (including free-tier CREDIT
	// balances when subscription_balance is absent).
	WorkMembershipSubEndpoint = "https://www.kimi.com/apiv2/kimi.gateway.membership.v2.MembershipService/GetSubscription"
)

var (
	workMembershipStatsURL = WorkMembershipStatsEndpoint
	workMembershipSubURL   = WorkMembershipSubEndpoint
)

// FetchWorkMembershipQuota performs strictly read-only official Kimi membership
// quota queries using the account's Kimi Web bearer token(s). It never rotates
// refresh tokens, never follows cross-origin redirects, and never fabricates 0%.
func FetchWorkMembershipQuota(ctx context.Context, client *http.Client, tokens []string) ([]CodeUsageWindow, string, *int) {
	if client == nil {
		client = &http.Client{
			Timeout:       8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	cleanTokens := make([]string, 0, len(tokens))
	seen := make(map[string]bool, len(tokens))
	for _, raw := range tokens {
		tok := strings.TrimSpace(raw)
		if tok == "" || seen[tok] {
			continue
		}
		seen[tok] = true
		cleanTokens = append(cleanTokens, tok)
	}
	if len(cleanTokens) == 0 {
		return nil, "credential_missing", nil
	}

	var lastCode string
	var lastStatus *int
	for _, tok := range cleanTokens {
		statsDoc, code, status := postKimiConnectJSON(ctx, client, workMembershipStatsURL, tok, `{"muteNotice":true}`)
		if code != "" {
			lastCode, lastStatus = code, status
			if status != nil && (*status == http.StatusUnauthorized || *status == http.StatusForbidden) {
				continue
			}
			return nil, code, status
		}
		windows := ParseWorkSubscriptionStatsReply(statsDoc)
		subDoc, subCode, _ := postKimiConnectJSON(ctx, client, workMembershipSubURL, tok, `{}`)
		if !hasQuotaWindowKey(windows, "limit_month_total") && subCode == "" && subDoc != nil {
			subWindows := ParseWorkSubscriptionReply(subDoc)
			if len(subWindows) > 0 {
				windows = mergeWorkQuotaWindows(windows, subWindows)
			}
		}
		if isFree, known := classifyMembershipFree(subDoc, tok); known && isFree {
			for i := range windows {
				if windows[i].Key == "limit_month_total" {
					windows[i].Label = "免费额度"
				}
			}
		}
		if len(windows) > 0 {
			return windows, "", nil
		}
		return nil, "empty_membership_quota", nil
	}
	if lastCode == "" {
		lastCode = "credential_missing"
	}
	return nil, lastCode, lastStatus
}

func postKimiConnectJSON(ctx context.Context, client *http.Client, endpoint, token, body string) (map[string]any, string, *int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBufferString(body))
	if err != nil {
		return nil, "request_failed", nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "https://www.kimi.com")
	req.Header.Set("Referer", "https://www.kimi.com/")

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "timeout", nil
		}
		return nil, "network_error", nil
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil, "unauthorized", &status
	}
	if status == http.StatusTooManyRequests {
		return nil, "rate_limited", &status
	}
	if status < 200 || status >= 300 {
		return nil, "http_error", &status
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, "network_error", &status
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return nil, "invalid_response", &status
	}
	return doc, "", &status
}

// ParseWorkSubscriptionStatsReply extracts monthly total (+ Kimi Code share),
// gift/free credit balance, and enabled 5h/7d windows from MembershipService/GetSubscriptionStats.
func ParseWorkSubscriptionStatsReply(root map[string]any) []CodeUsageWindow {
	if root == nil {
		return nil
	}
	out := make([]CodeUsageWindow, 0, 4)

	subBal := mapField(root, "subscriptionBalance", "subscription_balance")
	if subBal != nil {
		if totalWin, ok := parseMembershipBalanceWindow("limit_month_total", "月总额度", subBal); ok {
			out = append(out, totalWin)
			if codeWin, ok := parseMembershipCodeShareWindow(subBal, totalWin.ResetAt); ok {
				out = append(out, codeWin)
			}
		}
	} else {
		// Free accounts often expose credit balance in gift_balances.
		gifts := sliceField(root, "giftBalances", "gift_balances")
		if bal := pickCreditBalance(gifts); bal != nil {
			if freeWin, ok := parseMembershipBalanceWindow("limit_month_total", "免费额度", bal); ok {
				out = append(out, freeWin)
			}
		}
	}

	if rl7d := mapField(root, "ratelimit7d", "ratelimit_7d"); rl7d != nil {
		if w, ok := parseMembershipRateLimitWindow("limit_7d", "每周窗口", rl7d); ok {
			out = append(out, w)
		}
	} else if rl7d := mapField(root, "ratelimitCode7d", "ratelimit_code_7d"); rl7d != nil {
		if w, ok := parseMembershipRateLimitWindow("limit_7d", "每周窗口", rl7d); ok {
			out = append(out, w)
		}
	}
	if rl5h := mapField(root, "ratelimit5h", "ratelimit_5h"); rl5h != nil {
		if w, ok := parseMembershipRateLimitWindow("limit_5h", "5 小时窗口", rl5h); ok {
			out = append(out, w)
		}
	} else if rl5h := mapField(root, "ratelimitCode5h", "ratelimit_code_5h"); rl5h != nil {
		if w, ok := parseMembershipRateLimitWindow("limit_5h", "5 小时窗口", rl5h); ok {
			out = append(out, w)
		}
	}
	return out
}

func classifyMembershipFree(subDoc map[string]any, token string) (isFree bool, known bool) {
	if subDoc != nil {
		if subscribed, ok := subDoc["subscribed"].(bool); ok && subscribed {
			return false, true
		}
		if sub := mapField(subDoc, "subscription"); sub != nil {
			var level any
			if goods := mapField(sub, "goods"); goods != nil {
				if v, ok := goods["membershipLevel"]; ok && v != nil {
					level = v
				} else if v, ok := goods["membership_level"]; ok && v != nil {
					level = v
				}
			}
			if level == nil {
				if v, ok := sub["level"]; ok && v != nil {
					level = v
				}
			}
			if level != nil {
				if isPaidMembershipLevel(level) {
					return false, true
				}
				return true, true
			}
		}
		if subscribed, ok := subDoc["subscribed"].(bool); ok && !subscribed {
			return true, true
		}
		if len(sliceField(subDoc, "balances")) > 0 {
			return true, true
		}
	}
	return jwtMembershipIsFree(token)
}

func isPaidMembershipLevel(raw any) bool {
	if n := ToAmount(raw); n != nil {
		return *n > 0
	}
	s := strings.ToUpper(strings.TrimSpace(stringValue(raw)))
	switch s {
	case "", "0", "FREE", "MEMBERSHIP_LEVEL_FREE", "UNSPECIFIED", "MEMBERSHIP_LEVEL_UNSPECIFIED":
		return false
	default:
		return true
	}
}

func jwtMembershipIsFree(token string) (bool, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return false, false
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false, false
	}
	var claims map[string]any
	if json.Unmarshal(payloadBytes, &claims) != nil || claims == nil {
		return false, false
	}
	if cm := mapField(claims, "code_membership", "codeMembership"); cm != nil {
		if lvl := ToAmount(cm["level"]); lvl != nil && *lvl > 0 {
			return false, true
		}
	}
	if m := mapField(claims, "membership"); m != nil {
		if lvl := ToAmount(m["level"]); lvl != nil {
			return *lvl <= 0, true
		}
	}
	return false, false
}

// ParseWorkSubscriptionReply extracts the primary credit balance window from
// MembershipService/GetSubscription (covering free-tier accounts whose balance
// appears in `balances` rather than `subscription_balance`).
func ParseWorkSubscriptionReply(root map[string]any) []CodeUsageWindow {
	if root == nil {
		return nil
	}
	balances := sliceField(root, "balances")
	bal := pickCreditBalance(balances)
	if bal == nil {
		return nil
	}
	subscribed, _ := root["subscribed"].(bool)
	label := "免费额度"
	if subscribed {
		label = "月总额度"
	} else if balType := strings.ToUpper(strings.TrimSpace(stringValue(bal["type"]))); balType == "SUBSCRIPTION" || balType == "TYPE_SUBSCRIPTION" {
		label = "月总额度"
	}
	totalWin, ok := parseMembershipBalanceWindow("limit_month_total", label, bal)
	if !ok {
		return nil
	}
	out := []CodeUsageWindow{totalWin}
	if codeWin, ok := parseMembershipCodeShareWindow(bal, totalWin.ResetAt); ok {
		out = append(out, codeWin)
	}
	return out
}

func pickCreditBalance(items []any) map[string]any {
	var fallback map[string]any
	for _, raw := range items {
		m, ok := raw.(map[string]any)
		if !ok || m == nil {
			continue
		}
		if _, ok := extractBalanceUsedRatio(m); !ok {
			continue
		}
		unit := strings.ToUpper(strings.TrimSpace(stringValue(m["unit"])))
		isCredit := unit == "UNIT_CREDIT" || unit == "CREDIT"
		if !isCredit {
			if n := ToAmount(m["unit"]); n != nil && *n == 2 {
				isCredit = true
			}
		}
		balType := strings.ToUpper(strings.TrimSpace(stringValue(m["type"])))
		if isCredit && (balType == "SUBSCRIPTION" || balType == "TYPE_SUBSCRIPTION" || balType == "GIFT" || balType == "TYPE_GIFT" || balType == "") {
			return m
		}
		if isCredit && fallback == nil {
			fallback = m
		}
		if fallback == nil && balType != "BOOSTER" && balType != "BUSINESS_BOOSTER" && balType != "BOOSTER_GRANT" {
			fallback = m
		}
	}
	return fallback
}

func parseMembershipBalanceWindow(key, label string, bal map[string]any) (CodeUsageWindow, bool) {
	ratio, ok := extractBalanceUsedRatio(bal)
	if !ok {
		return CodeUsageWindow{}, false
	}
	win := buildQuotaWindow(key, label, ratio, extractMembershipResetAt(bal))
	return win, true
}

func parseMembershipCodeShareWindow(bal map[string]any, fallbackReset *string) (CodeUsageWindow, bool) {
	ratio := firstValidRatio(bal["kimiCodeUsedRatio"], bal["kimi_code_used_ratio"])
	if ratio == nil {
		return CodeUsageWindow{}, false
	}
	reset := extractMembershipResetAt(bal)
	if reset == nil {
		reset = fallbackReset
	}
	return buildQuotaWindow("limit_month_code", "月度（Kimi Code 部分）", *ratio, reset), true
}

func parseMembershipRateLimitWindow(key, label string, rl map[string]any) (CodeUsageWindow, bool) {
	if enabled, present := rl["enabled"].(bool); present && !enabled {
		return CodeUsageWindow{}, false
	}
	ratio := firstValidRatio(rl["ratio"], rl["usedRatio"], rl["used_ratio"])
	if ratio == nil {
		return CodeUsageWindow{}, false
	}
	return buildQuotaWindow(key, label, *ratio, extractMembershipResetAt(rl)), true
}

func extractBalanceUsedRatio(bal map[string]any) (float64, bool) {
	if r := firstValidRatio(bal["amountUsedRatio"], bal["amount_used_ratio"], bal["usedRatio"], bal["used_ratio"], bal["ratio"]); r != nil {
		return *r, true
	}
	amt := ToAmount(bal["amount"])
	left := ToAmount(bal["amountLeft"])
	if left == nil {
		left = ToAmount(bal["amount_left"])
	}
	if amt != nil && *amt > 0 && left != nil && *left >= 0 {
		used := (*amt - *left) / *amt
		if used < 0 {
			used = 0
		}
		if used > 1 {
			used = 1
		}
		return used, true
	}
	// Protobuf3 omits scalar 0 fields in JSON; Kimi 3.2.33 treats a populated
	// balance object with omitted amountUsedRatio as 0% used (100% remaining).
	if hasBalanceIdentityMetadata(bal) {
		return 0, true
	}
	return 0, false
}

func hasBalanceIdentityMetadata(bal map[string]any) bool {
	if bal == nil {
		return false
	}
	for _, key := range []string{"expireTime", "expire_time", "resetTime", "reset_time", "uuidv8", "unit", "feature", "type"} {
		if v, ok := bal[key]; ok && v != nil {
			if s, isStr := v.(string); !isStr || strings.TrimSpace(s) != "" {
				return true
			}
		}
	}
	return false
}

func firstValidRatio(values ...any) *float64 {
	for _, v := range values {
		if r := ToAmount(v); r != nil && *r >= 0 && *r <= 1 {
			return r
		}
	}
	return nil
}

func extractMembershipResetAt(obj map[string]any) *string {
	for _, field := range []string{"resetTime", "reset_time", "resetAt", "expireTime", "expire_time"} {
		raw, exists := obj[field]
		if !exists || raw == nil {
			continue
		}
		if ts := ToTimestamp(raw); ts != nil {
			return optISO(ts)
		}
		if m, ok := raw.(map[string]any); ok {
			if sec := ToAmount(m["seconds"]); sec != nil && *sec > 0 {
				ms := int64(*sec * 1000)
				return optISO(&ms)
			}
		}
	}
	if up := mapField(obj, "upcomingExpiration", "upcoming_expiration"); up != nil {
		if ts := ToTimestamp(up["timestamp"]); ts != nil {
			return optISO(ts)
		}
	}
	return nil
}

func buildQuotaWindow(key, label string, ratio float64, resetAt *string) CodeUsageWindow {
	used := round6(ratio * 100)
	rem := round6(100 - used)
	if rem < 0 {
		rem = 0
	}
	return CodeUsageWindow{
		Key:              key,
		Label:            label,
		UsedRatio:        ratio,
		UsedPercent:      used,
		RemainingPercent: rem,
		ResetAt:          resetAt,
	}
}

func hasQuotaWindowKey(windows []CodeUsageWindow, key string) bool {
	for _, w := range windows {
		if w.Key == key {
			return true
		}
	}
	return false
}

func mapField(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if v, ok := m[k].(map[string]any); ok && v != nil {
			return v
		}
	}
	return nil
}

func sliceField(m map[string]any, keys ...string) []any {
	for _, k := range keys {
		if v, ok := m[k].([]any); ok && len(v) > 0 {
			return v
		}
	}
	return nil
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}
