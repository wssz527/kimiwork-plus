package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
	"github.com/wssz527/kimiwork-plus/internal/quota"
)

type v12MemKeys struct {
	mu   sync.RWMutex
	data map[string]string
}

func newV12MemKeys() *v12MemKeys { return &v12MemKeys{data: map[string]string{}} }
func (k *v12MemKeys) Get(name string) (string, error) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.data[name], nil
}
func (k *v12MemKeys) Set(name, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.data[name] = value
	return nil
}
func (k *v12MemKeys) Delete(name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.data, name)
	return nil
}

func newV12TestService(t *testing.T) (*Service, *Runtime, *v12MemKeys, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	store, err := core.Open(dir)
	if err != nil {
		t.Fatalf("core.Open: %v", err)
	}
	keys := newV12MemKeys()
	rt, err := NewRuntime(dir, store, keys)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	svc := &Service{
		Store:     store,
		Keys:      keys,
		StateDir:  dir,
		ExportDir: filepath.Join(dir, "downloads"),
		Endpoint:  Endpoint{URL: "http://127.0.0.1:18999", Key: "panel-test-key"},
		Gateway:   rt,
		OnConfig:  rt.Apply,
	}
	if err := os.MkdirAll(svc.ExportDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return svc, rt, keys, dir
}

func v12Request(t *testing.T, svc *Service, method, path string, body any) (int, core.Document) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, svc.Endpoint.URL+path, &buf)
	req.Host = strings.TrimPrefix(svc.Endpoint.URL, "http://")
	req.Header.Set("Authorization", "Bearer "+svc.Endpoint.Key)
	if method == http.MethodPost {
		req.Header.Set("Origin", svc.Endpoint.URL)
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	var out core.Document
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s non-json response (%d): %s", method, path, rec.Code, rec.Body.String())
	}
	return rec.Code, out
}

func TestV12DefaultOffStateAndGatewayCredentials(t *testing.T) {
	svc, rt, _, _ := newV12TestService(t)

	code, state := v12Request(t, svc, http.MethodGet, "/api/state", nil)
	if code != 200 {
		t.Fatalf("GET /api/state = %d", code)
	}
	proxy := core.Object(state["proxy"])
	if proxy["enabled"] != false || proxy["configured"] != false {
		t.Fatalf("proxy default should be OFF, got %#v", proxy)
	}
	res := core.Object(state["resilience"])
	if res["enabled"] != true || res["retryTransient"] != true || res["notifyErrors"] != true {
		t.Fatalf("resilience default should be ON, got %#v", res)
	}
	sb := core.Object(state["sidebarMenu"])
	if sb["enabled"] != false {
		t.Fatalf("sidebarMenu default should be OFF, got %#v", sb)
	}
	kt := core.Object(state["kernelTuning"])
	defaults := core.Object(kt["officialDefaults"])
	if defaults["imageMaxEdgePx"] != float64(kimi.OfficialImageMaxEdgePx) ||
		defaults["subagentTimeoutMs"] != float64(kimi.OfficialSubagentTimeoutMs) ||
		defaults["compactionRatio"] != kimi.OfficialCompactionRatio {
		t.Fatalf("unexpected officialDefaults: %#v", defaults)
	}

	// Gateway credentials endpoint returns live token only to authenticated requests.
	code, creds := v12Request(t, svc, http.MethodPost, "/api/gateway/credentials", core.Document{})
	if code != 200 || core.String(creds["apiKey"]) != rt.Token() || core.String(creds["baseUrl"]) != svc.Endpoint.URL+"/v1" {
		t.Fatalf("unexpected gateway credentials (%d): %#v", code, creds)
	}

	// Unauthenticated request rejected.
	req := httptest.NewRequest(http.MethodPost, svc.Endpoint.URL+"/api/gateway/credentials", strings.NewReader("{}"))
	req.Host = strings.TrimPrefix(svc.Endpoint.URL, "http://")
	req.Header.Set("Origin", svc.Endpoint.URL)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("expected 401 without auth, got %d", rec.Code)
	}
}

func TestV12ProxyResilienceSidebarMenuAndRollbackSafety(t *testing.T) {
	svc, _, keys, _ := newV12TestService(t)

	_, state := v12Request(t, svc, http.MethodGet, "/api/state", nil)
	rev := core.String(state["revision"])

	// Save authenticated proxy URL -> secret stored in KeyStore, masked in gateway.json & /api/state.
	code, res := v12Request(t, svc, http.MethodPost, "/api/proxy", core.Document{
		"revision": rev,
		"enabled":  true,
		"url":      "http://alice:supersecret@127.0.0.1:7890",
	})
	if code != 200 {
		t.Fatalf("POST /api/proxy = %d: %#v", code, res)
	}
	newState := core.Object(res["state"])
	proxyState := core.Object(newState["proxy"])
	if proxyState["enabled"] != true || proxyState["hasAuth"] != true || strings.Contains(core.String(proxyState["url"]), "supersecret") {
		t.Fatalf("proxy state leaked secret or wrong flags: %#v", proxyState)
	}
	doc, rev, err := svc.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	rawDoc, _ := json.Marshal(doc)
	if strings.Contains(string(rawDoc), "supersecret") {
		t.Fatalf("gateway.json must never contain plaintext proxy password: %s", string(rawDoc))
	}
	if got := resolveProxyURL(doc, keys); got != "http://alice:supersecret@127.0.0.1:7890" {
		t.Fatalf("resolveProxyURL = %q", got)
	}

	// Toggle proxy disabled without passing url -> preserves encrypted auth proxy ref!
	code, res = v12Request(t, svc, http.MethodPost, "/api/proxy", core.Document{
		"revision": rev,
		"enabled":  false,
	})
	if code != 200 {
		t.Fatalf("toggle proxy off = %d: %#v", code, res)
	}
	doc, rev, _ = svc.Store.Read()
	if got := resolveProxyURL(doc, keys); got != "http://alice:supersecret@127.0.0.1:7890" {
		t.Fatalf("toggling proxy off lost urlRef, got %q", got)
	}

	// Clear proxy URL -> removes top-level proxy key completely for clean v1.1.24 rollback.
	code, res = v12Request(t, svc, http.MethodPost, "/api/proxy", core.Document{
		"revision": rev,
		"enabled":  false,
		"clearUrl": true,
	})
	if code != 200 {
		t.Fatalf("clear proxy = %d: %#v", code, res)
	}
	doc, rev, _ = svc.Store.Read()
	if _, exists := doc[core.ProxySettingsKey]; exists {
		t.Fatalf("clearing disabled proxy should omit top-level key, got %#v", doc[core.ProxySettingsKey])
	}

	// Resilience defaults ON (omitted from doc), persists explicit OFF, and omits key again when restored to default.
	code, _ = v12Request(t, svc, http.MethodPost, "/api/resilience", core.Document{
		"revision": rev, "enabled": false, "retryTransient": false, "notifyErrors": false,
	})
	if code != 200 {
		t.Fatalf("POST /api/resilience off = %d", code)
	}
	doc, rev, _ = svc.Store.Read()
	if core.ReadResilienceSettings(doc).Enabled {
		t.Fatalf("expected resilience disabled after explicit toggle off")
	}
	code, _ = v12Request(t, svc, http.MethodPost, "/api/resilience", core.Document{
		"revision": rev, "enabled": true, "retryTransient": true, "notifyErrors": true,
	})
	if code != 200 {
		t.Fatalf("POST /api/resilience on = %d", code)
	}
	doc, rev, _ = svc.Store.Read()
	if _, exists := doc[core.ResilienceSettingsKey]; exists {
		t.Fatalf("restoring resilience to default should omit top-level key, got %#v", doc[core.ResilienceSettingsKey])
	}
	code, _ = v12Request(t, svc, http.MethodPost, "/api/sidebar-menu", core.Document{
		"revision": rev, "enabled": true,
	})
	if code != 200 {
		t.Fatalf("POST /api/sidebar-menu = %d", code)
	}
	doc, rev, _ = svc.Store.Read()
	if !core.ReadSidebarMenuSettings(doc).Enabled || !core.ReadResilienceSettings(doc).RetryTransient {
		t.Fatalf("expected resilience and sidebarMenu enabled in doc")
	}

	// Turn sidebarMenu off -> deletes key cleanly.
	code, _ = v12Request(t, svc, http.MethodPost, "/api/sidebar-menu", core.Document{
		"revision": rev, "enabled": false,
	})
	if code != 200 {
		t.Fatalf("disable sidebar-menu = %d", code)
	}
	doc, _, _ = svc.Store.Read()
	if _, exists := doc[core.SidebarMenuSettingsKey]; exists {
		t.Fatalf("disabled sidebarMenu should omit top-level key")
	}
}

func TestV12BackupExportPreviewImportAndWrongPassphrase(t *testing.T) {
	svc, _, keys, _ := newV12TestService(t)
	_, state := v12Request(t, svc, http.MethodGet, "/api/state", nil)
	rev := core.String(state["revision"])

	// Seed a connection, model, and authenticated proxy.
	code, res := v12Request(t, svc, http.MethodPost, "/api/workspace", core.Document{
		"revision": rev,
		"connections": []any{
			core.Document{
				"id": "conn-demo", "name": "Demo Provider", "baseURL": "https://api.example.com/v1",
				"apiKeyEnv": "DEMO_KEY", "apiKey": "sk-demo-secret-value-1234", "protocols": []any{"responses"}, "proxyPolicy": "proxy",
			},
		},
		"models": []any{
			core.Document{
				"id": "demo-model", "connectionId": "conn-demo",
				"upstreamModel": "demo-model", "protocol": "responses", "contextWindow": 262144,
				"tools": true, "reasoning": true,
			},
		},
	})
	if code != 200 {
		t.Fatalf("seed workspace = %d: %#v", code, res)
	}
	_, rev, _ = svc.Store.Read()
	code, _ = v12Request(t, svc, http.MethodPost, "/api/proxy", core.Document{
		"revision": rev, "enabled": true, "url": "socks5://bob:pw99@127.0.0.1:1080",
	})
	if code != 200 {
		t.Fatalf("seed proxy = %d", code)
	}

	// Export encrypted .kwp with saveToFile.
	code, exported := v12Request(t, svc, http.MethodPost, "/api/backup/export", core.Document{
		"passphrase": "my-strong-passphrase",
		"saveToFile": true,
	})
	if code != 200 {
		t.Fatalf("export backup = %d: %#v", code, exported)
	}
	b64 := core.String(exported["dataBase64"])
	savedPath := core.String(exported["savedPath"])
	if b64 == "" || !strings.HasSuffix(savedPath, ".kwp") {
		t.Fatalf("unexpected export response: %#v", exported)
	}
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("saved .kwp file missing: %v", err)
	}
	rawBytes, _ := base64.StdEncoding.DecodeString(b64)
	if strings.Contains(string(rawBytes), "sk-demo-secret-value-1234") || strings.Contains(string(rawBytes), "pw99") {
		t.Fatal("backup envelope must never contain plaintext secrets")
	}

	// Import into a brand new target service!
	dstSvc, _, dstKeys, _ := newV12TestService(t)

	// Wrong passphrase rejected with 400 backup_wrong_passphrase.
	code, errResp := v12Request(t, dstSvc, http.MethodPost, "/api/backup/import", core.Document{
		"passphrase": "wrong-passphrase",
		"dataBase64": b64,
		"preview":    true,
	})
	if code != 400 || core.String(core.Object(errResp["error"])["code"]) != "backup_wrong_passphrase" {
		t.Fatalf("expected 400 backup_wrong_passphrase, got %d %#v", code, errResp)
	}

	// Preview succeeds without mutating dstSvc.
	code, prev := v12Request(t, dstSvc, http.MethodPost, "/api/backup/import", core.Document{
		"passphrase": "my-strong-passphrase",
		"dataBase64": b64,
		"preview":    true,
	})
	if code != 200 || prev["preview"] != true {
		t.Fatalf("preview failed (%d): %#v", code, prev)
	}
	dstDoc, _, _ := dstSvc.Store.Read()
	if len(core.Rows(dstDoc["connections"])) != 0 {
		t.Fatal("preview must not mutate store")
	}

	// Actual replace import restores connections, models, API key, and encrypted proxy!
	code, imp := v12Request(t, dstSvc, http.MethodPost, "/api/backup/import", core.Document{
		"passphrase": "my-strong-passphrase",
		"dataBase64": b64,
		"mode":       "replace",
	})
	if code != 200 {
		t.Fatalf("import failed (%d): %#v", code, imp)
	}
	dstDoc, _, _ = dstSvc.Store.Read()
	conn := findConnection(dstDoc, "conn-demo")
	if conn == nil {
		t.Fatal("imported connection missing")
	}
	gotKey, err := credentialFor(conn, dstKeys)
	if err != nil || gotKey != "sk-demo-secret-value-1234" {
		t.Fatalf("imported connection key mismatch: %q err=%v", gotKey, err)
	}
	if gotProxy := resolveProxyURL(dstDoc, dstKeys); gotProxy != "socks5://bob:pw99@127.0.0.1:1080" {
		t.Fatalf("imported proxy mismatch: %q", gotProxy)
	}
	_ = keys
}

func TestV12KernelTuningResetAllAndDefaultNoTouch(t *testing.T) {
	svc, _, _, dir := newV12TestService(t)
	kimiHome := filepath.Join(dir, "kimi-home")
	if err := os.MkdirAll(kimiHome, 0o700); err != nil {
		t.Fatal(err)
	}
	policies, err := newNativePolicies(dir, kimiHome)
	if err != nil {
		t.Fatal(err)
	}
	// Default Configure with no kernelTuning must NOT create config.toml.
	d, _, _ := svc.Store.Read()
	if err := policies.Configure(d); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(kimiHome, "runtime", "kimi-code", "home", "config.toml")
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("default inherit must not create config.toml, stat err = %v", err)
	}

	// Simulate an initialized official Kimi config.toml before applying tuning.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("default_model = \"kimi-k2\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Save custom image max_edge_px and subagent timeout.
	res, err := svc.saveNativeKernelTuning(policies, core.Document{
		"policy": core.Document{
			"imageMode":         "custom",
			"imageMaxEdgePx":    3072,
			"subagentMode":      "custom",
			"subagentTimeoutMs": 1800000,
		},
	})
	if err != nil {
		t.Fatalf("saveNativeKernelTuning: %v", err)
	}
	kt := core.Object(res.(core.Document)["kernelTuning"])
	if kt["status"] != kimi.NativeStateFileApplied {
		t.Fatalf("expected applied status, got %#v", kt)
	}
	rawToml, err := os.ReadFile(cfgPath)
	if err != nil || !strings.Contains(string(rawToml), "max_edge_px = 3072") || !strings.Contains(string(rawToml), "[subagent]") || !strings.Contains(string(rawToml), "timeout_ms = 1800000") {
		t.Fatalf("unexpected config.toml content: %s (err=%v)", string(rawToml), err)
	}

	// Reset all restores inherit and deletes config key.
	_, err = svc.saveNativeKernelTuning(policies, core.Document{"resetAll": true})
	if err != nil {
		t.Fatalf("resetAll: %v", err)
	}
	d, _, _ = svc.Store.Read()
	if _, exists := d["kernelTuning"]; exists {
		t.Fatalf("expected kernelTuning deleted after resetAll")
	}
}

func TestV12AccountQuotasCacheAndHonestStatuses(t *testing.T) {
	dir := t.TempDir()
	keys := newV12MemKeys()
	vault := newAccountVault(dir, keys)

	sessWithKey, _ := json.Marshal(kimi.AccountSession{
		SchemaVersion: kimi.AccountSessionSchema,
		KimiCode:      map[string]any{"apiKey": "sk-kimi-account-1-secret"},
	})
	sessWithoutKey, _ := json.Marshal(kimi.AccountSession{
		SchemaVersion: kimi.AccountSessionSchema,
	})
	acc1, err := vault.capture(accountCapture{UserID: "u1", Name: "主号", Session: sessWithKey})
	if err != nil {
		t.Fatal(err)
	}
	acc2, err := vault.capture(accountCapture{UserID: "u2", Name: "备号", Session: sessWithoutKey})
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	cache := newAccountQuotaCache()
	cache.fetch = func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int) {
		calls.Add(1)
		if apiKey != "sk-kimi-account-1-secret" {
			t.Errorf("unexpected apiKey passed to fetch")
		}
		return quota.CodeUsagePayload{
			Windows: []quota.CodeUsageWindow{
				{Key: "limit_5h", Label: "5 小时窗口", UsedRatio: 0.25, UsedPercent: 25, RemainingPercent: 75},
			},
		}, "", nil
	}

	n := &Native{
		accounts:      &accountManager{vault: vault},
		accountQuotas: cache,
	}
	out, err := n.readAccountQuotas(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	rows := out["accounts"].([]accountQuotaEntry)
	if len(rows) != 2 {
		t.Fatalf("expected 2 quota rows, got %d", len(rows))
	}
	byID := map[string]accountQuotaEntry{}
	for _, r := range rows {
		byID[r.AccountID] = r
	}
	if byID[acc1.ID].Status != "ok" || len(byID[acc1.ID].Windows) != 1 || byID[acc1.ID].Windows[0].RemainingPercent != 75 {
		t.Fatalf("unexpected acc1 quota: %#v", byID[acc1.ID])
	}
	if byID[acc2.ID].Status != "not_configured" {
		t.Fatalf("expected acc2 not_configured, got %#v", byID[acc2.ID])
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream call, got %d", calls.Load())
	}

	// Second non-forced read hits 5-minute cache -> zero extra upstream calls.
	out2, err := n.readAccountQuotas(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected cached hit with 1 total call, got %d", calls.Load())
	}
	for _, r := range out2["accounts"].([]accountQuotaEntry) {
		if !r.Cached {
			t.Fatalf("expected cached=true on second read: %#v", r)
		}
	}
}

func TestV12AccountQuotaFreeAccountMembershipFallback(t *testing.T) {
	dir := t.TempDir()
	keys := newV12MemKeys()
	vault := newAccountVault(dir, keys)

	freeSess, _ := json.Marshal(kimi.AccountSession{
		SchemaVersion: kimi.AccountSessionSchema,
		UserID:        "user-free-1083",
		Name:          "登月者1083",
		KimiCode:      map[string]any{"apiKey": "sk-free-empty-code"},
		KimiWeb:       map[string]any{"accessToken": "web-tok-free"},
	})
	freeAcc, err := vault.capture(accountCapture{UserID: "user-free-1083", Name: "登月者1083", Session: freeSess})
	if err != nil {
		t.Fatal(err)
	}
	offlineSess, _ := json.Marshal(kimi.AccountSession{
		SchemaVersion: kimi.AccountSessionSchema,
		UserID:        "user-free-offline",
		Name:          "离线免费号",
		KimiCode:      map[string]any{"apiKey": "sk-free-offline"},
	})
	offlineFree, err := vault.capture(accountCapture{UserID: "user-free-offline", Name: "离线免费号", Session: offlineSess})
	if err != nil {
		t.Fatal(err)
	}

	cache := newAccountQuotaCache()
	cache.fetch = func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int) {
		// Free accounts receive empty usages from /coding/v1/usages -> invalid_response.
		return quota.CodeUsagePayload{}, "invalid_response", nil
	}
	cache.fetchMembership = func(ctx context.Context, tokens []string) ([]quota.CodeUsageWindow, string, *int) {
		if len(tokens) > 0 && tokens[0] == "web-tok-free" {
			return []quota.CodeUsageWindow{
				{Key: "limit_month_total", Label: "免费额度", UsedRatio: 0.2, UsedPercent: 20, RemainingPercent: 80},
			}, "", nil
		}
		return nil, "credential_missing", nil
	}

	n := &Native{
		accounts:      &accountManager{vault: vault},
		accountQuotas: cache,
	}
	out, err := n.readAccountQuotas(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]accountQuotaEntry{}
	for _, r := range out["accounts"].([]accountQuotaEntry) {
		byID[r.AccountID] = r
	}
	gotFree := byID[freeAcc.ID]
	if gotFree.Status != "ok" || len(gotFree.Windows) != 1 || gotFree.Windows[0].Label != "免费额度" || gotFree.Windows[0].RemainingPercent != 80 {
		t.Fatalf("expected free account to recover via membership quota, got %#v", gotFree)
	}
	gotOffline := byID[offlineFree.ID]
	if gotOffline.ErrorReason != "free_account_quota_pending" {
		t.Fatalf("expected friendly free_account_quota_pending instead of invalid_response, got %#v", gotOffline)
	}
}

func makeFakeJWTWithExp(exp int64) string {
	// header {"alg":"none"} = eyJhbGciOiJub25lIn0
	payload, _ := json.Marshal(map[string]any{"exp": exp})
	enc := base64.RawURLEncoding.EncodeToString(payload)
	return "eyJhbGciOiJub25lIn0." + enc + ".sig"
}

func TestV12AccountQuotaPersistedMonthlySnapshotAndStaleAccessToken(t *testing.T) {
	dir := t.TempDir()
	vault := newAccountVault(dir, newV12MemKeys())
	now := time.Date(2026, 12, 17, 11, 3, 0, 0, time.UTC)
	expiredAccess := makeFakeJWTWithExp(now.Add(-60 * time.Minute).Unix())
	validRefresh := makeFakeJWTWithExp(now.Add(60 * 24 * time.Hour).Unix())

	paidSess, _ := json.Marshal(kimi.AccountSession{
		SchemaVersion: kimi.AccountSessionSchema,
		UserID:        "user-paid-stale",
		Name:          "付费旧令牌号",
		KimiCode:      map[string]any{"apiKey": "sk-kimi-paid-valid"},
		KimiWeb:       map[string]any{"accessToken": expiredAccess, "refreshToken": validRefresh},
	})
	paidAcc, err := vault.capture(accountCapture{UserID: "user-paid-stale", Name: "付费旧令牌号", Session: paidSess})
	if err != nil {
		t.Fatal(err)
	}
	freeSess, _ := json.Marshal(kimi.AccountSession{
		SchemaVersion: kimi.AccountSessionSchema,
		UserID:        "user-free-stale",
		Name:          "免费旧令牌号",
		KimiWeb:       map[string]any{"accessToken": expiredAccess, "refreshToken": validRefresh},
	})
	freeAcc, err := vault.capture(accountCapture{UserID: "user-free-stale", Name: "免费旧令牌号", Session: freeSess})
	if err != nil {
		t.Fatal(err)
	}

	unauth := http.StatusUnauthorized
	resetFuture := now.Add(20 * 24 * time.Hour).UTC().Format(time.RFC3339)

	// Phase 1: Paid account gets fresh disk token -> live monthly observed and persisted to disk.
	cache1 := newAccountQuotaCacheWithStore(dir)
	cache1.now = func() time.Time { return now }
	cache1.diskTokensForAccount = func(id string) []string {
		if id == paidAcc.ID {
			return []string{"fresh-disk-access-tok"}
		}
		return nil
	}
	cache1.fetch = func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int) {
		return quota.CodeUsagePayload{
			Windows: []quota.CodeUsageWindow{{Key: "limit_5h", Label: "5 小时窗口", UsedPercent: 0, RemainingPercent: 100}},
		}, "", nil
	}
	cache1.fetchMembership = func(ctx context.Context, tokens []string) ([]quota.CodeUsageWindow, string, *int) {
		if len(tokens) > 0 && tokens[0] == "fresh-disk-access-tok" {
			return []quota.CodeUsageWindow{
				{Key: "limit_month_total", Label: "月总额度", UsedPercent: 28, RemainingPercent: 72, ResetAt: &resetFuture},
				{Key: "limit_month_code", Label: "月度（Kimi Code 部分）", UsedPercent: 10, RemainingPercent: 90, ResetAt: &resetFuture},
			}, "", nil
		}
		return nil, "unauthorized", &unauth
	}

	n1 := &Native{accounts: &accountManager{vault: vault}, accountQuotas: cache1}
	out1, err := n1.readAccountQuotas(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	byID1 := map[string]accountQuotaEntry{}
	for _, r := range out1["accounts"].([]accountQuotaEntry) {
		byID1[r.AccountID] = r
	}
	if !containsQuotaWindowKey(byID1[paidAcc.ID].Windows, "limit_month_total") || byID1[paidAcc.ID].MonthlyCached {
		t.Fatalf("expected live monthly via disk token for paid account, got %#v", byID1[paidAcc.ID])
	}
	if byID1[freeAcc.ID].Status != "pending" || byID1[freeAcc.ID].ErrorReason != "access_token_stale" {
		t.Fatalf("expected pending/access_token_stale (NOT expired) when refreshToken is alive, got %#v", byID1[freeAcc.ID])
	}

	// Phase 2: Simulate restart offline (new cache loading persisted snapshot, no disk token).
	cache2 := newAccountQuotaCacheWithStore(dir)
	cache2.now = func() time.Time { return now.Add(30 * time.Minute) }
	cache2.fetch = cache1.fetch
	cache2.fetchMembership = func(ctx context.Context, tokens []string) ([]quota.CodeUsageWindow, string, *int) {
		return nil, "unauthorized", &unauth
	}
	n2 := &Native{accounts: &accountManager{vault: vault}, accountQuotas: cache2}
	out2, err := n2.readAccountQuotas(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	byID2 := map[string]accountQuotaEntry{}
	for _, r := range out2["accounts"].([]accountQuotaEntry) {
		byID2[r.AccountID] = r
	}
	gotPaidCached := byID2[paidAcc.ID]
	if !containsQuotaWindowKey(gotPaidCached.Windows, "limit_month_total") || !gotPaidCached.MonthlyCached || gotPaidCached.MonthlyObservedAt == "" {
		t.Fatalf("expected persisted monthly snapshot to survive offline restart, got %#v", gotPaidCached)
	}
}

func TestV12AlertStoreRateLimitAndRingBuffer(t *testing.T) {
	store := newAlertStore()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	var notified atomic.Int32
	done := make(chan struct{}, 4)
	store.notifyFn = func(title, body string) {
		notified.Add(1)
		done <- struct{}{}
	}

	alert := protocol.GatewayAlert{Code: "upstream_unauthorized", ConnectionID: "c1", Model: "m1", Title: "Key 失效", Message: "API Key 失效"}
	// Notification disabled -> stored in ring, zero OS notifications.
	store.Record(alert, false)
	if len(store.Recent()) != 1 || notified.Load() != 0 {
		t.Fatalf("expected 1 alert and 0 notifications")
	}
	// Notification enabled -> fires once, second within 10s cooldown is rate-limited.
	store.Record(alert, true)
	<-done
	store.Record(alert, true)
	if notified.Load() != 1 {
		t.Fatalf("expected rate-limited 1 notification, got %d", notified.Load())
	}
	// Advance past cooldown -> fires again.
	now = now.Add(alertNotifyCooldown + time.Second)
	store.Record(alert, true)
	<-done
	if notified.Load() != 2 {
		t.Fatalf("expected 2 notifications after cooldown, got %d", notified.Load())
	}
}
