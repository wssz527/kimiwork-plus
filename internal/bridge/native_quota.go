package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/quota"
)

type quotaSettings struct {
	BaseURL      string `json:"baseUrl"`
	ConnectionID string `json:"connectionId,omitempty"`
}

type nativeQuota struct {
	mu               sync.Mutex
	actionMu         sync.Mutex
	service          *Service
	code             *quota.CodeUsage
	magpie           *quota.Magpie
	settings         quotaSettings
	settingsReason   string
	magpieConfigured bool
	magpieKey        string
	magpieTransport  http.RoundTripper
}

type visibleQuotaKeys struct{ KeyStore }

func (k visibleQuotaKeys) Set(name, value string) error {
	return setVisibleCredential(k.KeyStore, name, value)
}

func newNativeQuota(s *Service, workKey, localKey func() string) *nativeQuota {
	q := &nativeQuota{service: s, settings: quotaSettings{BaseURL: quota.MagpieDefaultBaseURL}}
	var keys quota.KeyStore
	if s.Keys != nil {
		keys = visibleQuotaKeys{s.Keys}
	}
	var providerKey func() string
	var providerLabel func() string
	if s != nil && s.Store != nil && s.Keys != nil {
		providerKey = q.providerCodeKey
		providerLabel = q.providerCodeLabel
	}
	q.code = quota.NewCodeUsage(quota.CodeUsageOptions{
		Keys:          keys,
		StateDir:      filepath.Join(s.StateDir, "quota"),
		ProviderKey:   providerKey,
		ProviderLabel: providerLabel,
		WorkKey:       workKey,
		LocalKey:      localKey,
	})
	raw, err := core.ReadPrivateFile(q.settingsPath(), 8192)
	if err == nil {
		var settings quotaSettings
		if json.Unmarshal(raw, &settings) != nil {
			q.settingsReason = "quota_settings_invalid"
		} else if _, err := quota.NormalizeMagpieBase(settings.BaseURL); err != nil {
			q.settingsReason = "quota_settings_invalid"
		} else {
			q.settings = settings
			q.magpieConfigured = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		q.settingsReason = "quota_settings_unavailable"
	}
	q.magpie, err = quota.NewMagpie(quota.MagpieOptions{BaseURL: q.settings.BaseURL})
	if err != nil {
		q.settingsReason = core.ErrorCode(err)
		q.magpieConfigured = false
		q.magpie, _ = quota.NewMagpie(quota.MagpieOptions{})
	}
	return q
}

func (q *nativeQuota) settingsPath() string {
	return filepath.Join(q.service.StateDir, "quota-settings.json")
}

func (q *nativeQuota) providerCodeKey() string {
	_, key := q.providerCodeConnection()
	return key
}

func (q *nativeQuota) providerCodeLabel() string {
	label, _ := q.providerCodeConnection()
	return label
}

func (q *nativeQuota) providerCodeConnection() (string, string) {
	if q == nil || q.service == nil || q.service.Store == nil || q.service.Keys == nil {
		return "", ""
	}
	d, _, err := q.service.Store.Read()
	if err != nil {
		return "", ""
	}
	for _, raw := range core.Rows(d["connections"]) {
		row := core.Object(raw)
		if !isKimiCodeConnection(row) {
			continue
		}
		if key, err := credentialFor(row, q.service.Keys); err == nil && strings.TrimSpace(key) != "" {
			label := strings.TrimSpace(core.String(row["name"]))
			if label == "" {
				label = strings.TrimSpace(core.String(row["id"]))
			}
			return label, key
		}
	}
	return "", ""
}

func (q *nativeQuota) configureWorkHooks(
	cdpFetch func(context.Context) (kimi.WorkQuotaStatus, error),
	webTokens func() []string,
	label func() string,
	onObserved func([]quota.CodeUsageWindow),
	cachedFallback func() []quota.CodeUsageWindow,
) {
	if q == nil || q.code == nil {
		return
	}
	client := &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var workQuota func(context.Context) []quota.CodeUsageWindow
	if cdpFetch != nil || webTokens != nil {
		workQuota = func(ctx context.Context) []quota.CodeUsageWindow {
			var windows []quota.CodeUsageWindow
			if webTokens != nil {
				if tokens := webTokens(); len(tokens) > 0 {
					if ws, code, _ := quota.FetchWorkMembershipQuota(ctx, client, tokens); code == "" && len(ws) > 0 {
						windows = ws
					}
				}
			}
			// Fall back to or supplement from live Kimi Work CDP page (essential when
			// disk accessToken has rotated or free-tier creditLeftRatio is only in live state).
			needCDP := len(windows) == 0 || !containsQuotaWindowKey(windows, "limit_month_total")
			if needCDP && cdpFetch != nil {
				if status, err := cdpFetch(ctx); err == nil && !status.Empty() {
					cdpWindows := convertWorkQuotaWindows(status)
					windows = mergeBridgeQuotaWindows(windows, cdpWindows)
				}
			}
			if len(windows) > 0 && onObserved != nil && containsQuotaWindowKey(windows, "limit_month_total") {
				onObserved(windows)
			}
			if !containsQuotaWindowKey(windows, "limit_month_total") && cachedFallback != nil {
				if snap := cachedFallback(); len(snap) > 0 {
					windows = mergeBridgeQuotaWindows(windows, snap)
				}
			}
			return windows
		}
	}
	q.code.SetWorkHooks(workQuota, label)
	_, _ = q.code.Action(context.Background(), quota.CodeActionDetect, nil)
}

func containsQuotaWindowKey(windows []quota.CodeUsageWindow, key string) bool {
	for _, w := range windows {
		if w.Key == key {
			return true
		}
	}
	return false
}

func mergeBridgeQuotaWindows(primary, supplement []quota.CodeUsageWindow) []quota.CodeUsageWindow {
	if len(supplement) == 0 {
		return primary
	}
	seen := make(map[string]bool, len(primary))
	for _, w := range primary {
		seen[w.Key] = true
	}
	var head []quota.CodeUsageWindow
	var tail []quota.CodeUsageWindow
	for _, w := range supplement {
		if w.Key == "" || seen[w.Key] {
			continue
		}
		seen[w.Key] = true
		if w.Key == "limit_month_total" || w.Key == "limit_month_code" {
			head = append(head, w)
		} else {
			tail = append(tail, w)
		}
	}
	out := make([]quota.CodeUsageWindow, 0, len(head)+len(primary)+len(tail))
	out = append(out, head...)
	out = append(out, primary...)
	out = append(out, tail...)
	return out
}

func convertWorkQuotaWindows(status kimi.WorkQuotaStatus) []quota.CodeUsageWindow {
	out := make([]quota.CodeUsageWindow, 0, 4)
	appendWindow := func(key, label string, src *kimi.WorkQuotaWindow) {
		if src == nil || src.UsedRatio < 0 || src.UsedRatio > 1 {
			return
		}
		used := math.Round(src.UsedRatio*100*1e6) / 1e6
		rem := math.Round((100-used)*1e6) / 1e6
		if rem < 0 {
			rem = 0
		}
		win := quota.CodeUsageWindow{
			Key:              key,
			Label:            label,
			UsedRatio:        src.UsedRatio,
			UsedPercent:      used,
			RemainingPercent: rem,
		}
		if src.ResetAt != "" {
			reset := src.ResetAt
			win.ResetAt = &reset
		}
		out = append(out, win)
	}
	monthLabel := "月总额度"
	if status.IsFree {
		monthLabel = "免费额度"
	}
	appendWindow("limit_month_total", monthLabel, status.Monthly)
	appendWindow("limit_month_code", "月度（Kimi Code 部分）", status.MonthCode)
	appendWindow("limit_7d", "每周窗口", status.SevenDay)
	appendWindow("limit_5h", "5 小时窗口", status.FiveHour)
	return out
}

func isKimiCodeConnection(row core.Document) bool {
	if row == nil {
		return false
	}
	for _, field := range []string{"providerPresetId", "presetId", "providerId", "provider"} {
		v := strings.ToLower(strings.TrimSpace(core.String(row[field])))
		if v == "kimi-code-cn" || v == "kimi-code-global" || v == "kimi-code" {
			return true
		}
	}
	rawURL := strings.TrimSpace(core.String(row["baseURL"]))
	if rawURL == "" {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	return host == "api.kimi.com" && (path == "/coding" || strings.HasPrefix(path, "/coding/"))
}

func (q *nativeQuota) State() core.Document {
	q.mu.Lock()
	defer q.mu.Unlock()
	return core.Document{"codeUsage": q.code.State(), "magpie": q.magpieStateLocked()}
}

func (q *nativeQuota) magpieStateLocked() core.Document {
	var state quota.MagpieState
	if q.magpie != nil {
		state = q.magpie.State()
	}
	out := core.Document{"schemaVersion": state.SchemaVersion, "baseUrl": state.BaseURL, "status": state.Status,
		"stale": state.Stale, "errorReason": state.ErrorReason, "keyConfigured": state.KeyConfigured,
		"snapshot": state.Snapshot, "lastAttemptAt": state.LastAttemptAt, "notes": state.Notes}
	out["connectionId"] = q.settings.ConnectionID
	out["configured"] = q.magpieConfigured
	if q.settingsReason != "" {
		out["settingsReason"] = q.settingsReason
	}
	return out
}

func (q *nativeQuota) magpieOptions(settings quotaSettings) (quota.MagpieOptions, error) {
	options := quota.MagpieOptions{BaseURL: settings.BaseURL}
	if settings.ConnectionID == "" {
		return options, nil
	}
	d, _, err := q.service.Store.Read()
	if err != nil {
		return options, err
	}
	row := findConnection(d, settings.ConnectionID)
	if row == nil {
		return options, errors.New("connection_unavailable")
	}
	parsed, err := url.Parse(core.String(row["baseURL"]))
	if err != nil || (strings.TrimRight(parsed.Path, "/") != "" && strings.TrimRight(parsed.Path, "/") != "/v1") {
		return options, errors.New("invalid_magpie_connection")
	}
	options.BaseURL = parsed.Scheme + "://" + parsed.Host
	if _, err := quota.NormalizeMagpieBase(options.BaseURL); err != nil {
		return options, err
	}
	options.HTTPClient, err = proxyClientForConnection(d, q.service.Keys, row, options.BaseURL, "")
	if err != nil {
		return options, err
	}
	options.HTTPClient.Timeout = 5 * time.Second
	options.APIKey, err = credentialFor(row, q.service.Keys)
	return options, err
}

func (q *nativeQuota) Action(ctx context.Context, path string, in core.Document) (any, error) {
	if path == "/api/quota/code" {
		return q.code.Action(ctx, core.String(in["action"]), in)
	}
	q.actionMu.Lock()
	defer q.actionMu.Unlock()
	action := core.String(in["action"])
	if action == "address" {
		settings := quotaSettings{BaseURL: core.String(in["baseUrl"]), ConnectionID: core.String(in["connectionId"])}
		if settings.BaseURL == "" {
			settings.BaseURL = quota.MagpieDefaultBaseURL
		}
		options, err := q.magpieOptions(settings)
		if err != nil {
			return nil, err
		}
		reader, err := quota.NewMagpie(options)
		if err != nil {
			return nil, err
		}
		settings.BaseURL = strings.TrimSuffix(reader.Endpoint(), quota.MagpieQuotasPath)
		if err := core.AtomicJSON(q.settingsPath(), settings); err != nil {
			return nil, errors.New("quota_settings_write_failed")
		}
		q.mu.Lock()
		defer q.mu.Unlock()
		q.settings, q.magpie, q.magpieKey, q.settingsReason = settings, reader, options.APIKey, ""
		q.magpieTransport = nil
		if options.HTTPClient != nil {
			q.magpieTransport = options.HTTPClient.Transport
		}
		q.magpieConfigured = true
		return core.Document{"state": q.magpieStateLocked()}, nil
	}
	q.mu.Lock()
	reader, configured, settings, key := q.magpie, q.magpieConfigured, q.settings, q.magpieKey
	if action == "refresh" && !configured {
		state := q.magpieStateLocked()
		q.mu.Unlock()
		return core.Document{"state": state}, nil
	}
	q.mu.Unlock()
	if action == "refresh" {
		options, err := q.magpieOptions(settings)
		if err != nil {
			q.mu.Lock()
			q.settingsReason = core.ErrorCode(err)
			q.mu.Unlock()
			return nil, err
		}
		var transport http.RoundTripper
		if options.HTTPClient != nil {
			transport = options.HTTPClient.Transport
		}
		if reader == nil || options.APIKey != key || transport != q.magpieTransport || strings.TrimSuffix(reader.Endpoint(), quota.MagpieQuotasPath) != options.BaseURL {
			reader, err = quota.NewMagpie(options)
			if err != nil {
				return nil, err
			}
		}
		q.mu.Lock()
		q.magpie, q.magpieKey, q.settingsReason, q.magpieTransport = reader, options.APIKey, "", transport
		q.mu.Unlock()
	}
	if reader == nil {
		return nil, errors.New("quota_settings_unavailable")
	}
	result, err := reader.Action(ctx, action, in)
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = core.Document{}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	result["state"] = q.magpieStateLocked()
	return result, nil
}
