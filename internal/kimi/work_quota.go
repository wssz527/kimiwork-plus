package kimi

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// WorkQuotaWindow is one subscription quota window reported by the official
// Kimi Desktop page (`kimiAgentAPI.getQuotaStatus`).
type WorkQuotaWindow struct {
	UsedRatio float64 `json:"usedRatio"`
	ResetAt   string  `json:"resetAt,omitempty"`
}

// WorkQuotaStatus holds the quota windows reported by the official Kimi Work
// client for the currently signed-in account.
type WorkQuotaStatus struct {
	Monthly   *WorkQuotaWindow `json:"monthly,omitempty"`
	MonthCode *WorkQuotaWindow `json:"monthCode,omitempty"`
	SevenDay  *WorkQuotaWindow `json:"sevenDay,omitempty"`
	FiveHour  *WorkQuotaWindow `json:"fiveHour,omitempty"`
	IsFree    bool             `json:"isFree,omitempty"`
}

func (s WorkQuotaStatus) Empty() bool {
	return s.Monthly == nil && s.MonthCode == nil && s.SevenDay == nil && s.FiveHour == nil
}

// accountQuotaSurface is an optional extension of accountSurface implemented by
// cdpActions so tests using stub accountSurface implementations stay unchanged.
type accountQuotaSurface interface {
	accountQuotaStatus(ctx context.Context, page accountPage) (WorkQuotaStatus, error)
}

// AccountQuotaStatus reads the official Kimi Work subscription quota from the
// running Work shell page via `kimiAgentAPI.getQuotaStatus()`.
func (c *Controller) AccountQuotaStatus(ctx context.Context) (WorkQuotaStatus, error) {
	c.accountSessionMu.Lock()
	defer c.accountSessionMu.Unlock()
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()

	surface, err := c.accountSurface()
	if err != nil {
		return WorkQuotaStatus{}, err
	}
	quotaSurface, ok := surface.(accountQuotaSurface)
	if !ok {
		return WorkQuotaStatus{}, errors.New(AccountErrUnsupported)
	}
	pages, err := surface.accountPages(ctx)
	if err != nil || len(pages) == 0 {
		return WorkQuotaStatus{}, errors.New(AccountErrUnavailable)
	}
	for _, page := range pages {
		if page.credentials {
			continue
		}
		status, err := quotaSurface.accountQuotaStatus(ctx, page)
		if err == nil && !status.Empty() {
			return status, nil
		}
	}
	return WorkQuotaStatus{}, errors.New(AccountErrUnavailable)
}

func parseWorkQuotaStatusMap(raw map[string]any) (WorkQuotaStatus, bool) {
	if raw == nil {
		return WorkQuotaStatus{}, false
	}
	var out WorkQuotaStatus
	if isFree, ok := raw["isFree"].(bool); ok {
		out.IsFree = isFree
	} else if isPaid, ok := raw["isPaid"].(bool); ok && !isPaid {
		out.IsFree = true
	}
	if w := parseWorkQuotaWindow(raw["monthly"]); w != nil {
		out.Monthly = w
	}
	if w := parseWorkQuotaWindow(raw["monthCode"]); w != nil {
		out.MonthCode = w
	}
	if w := parseWorkQuotaWindow(raw["sevenDay"]); w != nil {
		out.SevenDay = w
	}
	if w := parseWorkQuotaWindow(raw["fiveHour"]); w != nil {
		out.FiveHour = w
	}
	return out, !out.Empty()
}

func parseWorkQuotaWindow(value any) *WorkQuotaWindow {
	obj, ok := value.(map[string]any)
	if !ok || obj == nil {
		return nil
	}
	if enabled, present := obj["enabled"].(bool); present && !enabled {
		return nil
	}
	ratio, ok := parseQuotaRatio(obj["ratio"])
	if !ok {
		ratio, ok = parseQuotaRatio(obj["usedRatio"])
	}
	if !ok {
		ratio, ok = parseQuotaRatio(obj["used_ratio"])
	}
	if !ok || ratio < 0 || ratio > 1 {
		return nil
	}
	win := &WorkQuotaWindow{UsedRatio: ratio}
	for _, field := range []string{"resetAt", "resetTime", "reset_time"} {
		if ts := normalizeQuotaResetAt(obj[field]); ts != "" {
			win.ResetAt = ts
			break
		}
	}
	return win
}

func parseQuotaRatio(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func normalizeQuotaResetAt(value any) string {
	switch v := value.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return ""
		}
		if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
		if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil && f > 0 {
			return unixFloatToRFC3339(f)
		}
		return ""
	case float64:
		if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return ""
		}
		return unixFloatToRFC3339(v)
	case int64:
		if v <= 0 {
			return ""
		}
		return unixFloatToRFC3339(float64(v))
	case int:
		if v <= 0 {
			return ""
		}
		return unixFloatToRFC3339(float64(v))
	default:
		return ""
	}
}

func unixFloatToRFC3339(v float64) string {
	// Milliseconds vs seconds heuristic: values >= 1e12 are epoch milliseconds.
	if v >= 1e12 {
		return time.UnixMilli(int64(v)).UTC().Format(time.RFC3339)
	}
	return time.Unix(int64(v), 0).UTC().Format(time.RFC3339)
}
