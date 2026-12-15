package bridge

import (
	"context"
	"encoding/json"
	"errors"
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

func TestProxyMaskRoundTripAndUnavailableKey(t *testing.T) {
	s, _, keys, dir := newV12TestService(t)
	_, rev, _ := s.Store.Read()
	secret := "http://test-user:" + "example-value@localhost:3128"
	if _, err := s.saveProxy(core.Document{"url": secret, "enabled": true, "revision": rev}); err != nil {
		t.Fatal(err)
	}
	d, rev, _ := s.Store.Read()
	ref := core.ReadProxySettings(d).URLRef
	masked := s.proxyState(d)["url"]
	if _, err := s.saveProxy(core.Document{"url": masked, "revision": rev}); err != nil {
		t.Fatal(err)
	}
	d, rev, _ = s.Store.Read()
	if ref == "" || core.ReadProxySettings(d).URLRef != ref || resolveProxyURL(d, keys) != secret {
		t.Fatal("saving unchanged masked URL replaced the credential")
	}
	_ = keys.Delete(ref)
	if _, err := proxyClientForConnection(d, keys, nil, "https://example.org", "proxy"); core.ErrorCode(err) != "proxy_unavailable" {
		t.Fatalf("proxy bypass on missing credentials: %v", err)
	}
	if _, err := proxyClientForConnection(d, keys, nil, "http://localhost.:8989", "proxy"); err != nil {
		t.Fatal(err)
	}
	core.Object(d["proxy"])["url"] = secret
	if _, _, err := s.Store.Commit(d, rev); err == nil {
		t.Fatal("accepted unmasked credentials")
	}
	data, err := os.ReadFile(filepath.Join(dir, "gateway.json"))
	if err != nil || strings.Contains(string(data), "example-value") || strings.Contains(string(data), "test-user") {
		t.Fatal("secret in durable config or unreadable config")
	}
}

func TestProxyPolicyPreservesLegacyConnectionAndTranslation(t *testing.T) {
	s, _, _, _ := newV12TestService(t)
	_, rev, _ := s.Store.Read()
	d, rev, err := s.Store.Update(rev, func(d core.Document) error {
		d["connections"] = []any{core.Document{"id": "legacy", "name": "Legacy", "baseURL": "https://legacy.invalid", "protocols": []any{"chat", "responses"}, "apiKeyRef": "saved-ref"}}
		d["translation"] = core.Document{"enabled": true, "provider": "bing", "view": "original"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{"proxy", "direct", "system"} {
		if _, err := s.saveProxy(core.Document{"connectionId": "legacy", "proxyPolicy": policy, "revision": rev}); err != nil {
			t.Fatal(err)
		}
		next, r, err := s.Store.Read()
		if err != nil {
			t.Fatal(err)
		}
		row := findConnection(next, "legacy")
		if core.ConnectionProxyPolicy(row) != policy {
			t.Fatalf("wrong policy: %s", policy)
		}
		delete(row, "proxyPolicy")
		if core.Revision(next) != core.Revision(d) {
			t.Fatal("changed existing configuration while changing proxy")
		}
		rev = r
	}
}

func TestQuotaTransportAndProxyRouting(t *testing.T) {
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "balance.invalid" {
			t.Errorf("wrong target: %q", r.URL.Host)
		}
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()
	s, rt, _, _ := newV12TestService(t)
	_, rev, _ := s.Store.Read()
	_, _, err := s.Store.Update(rev, func(d core.Document) error {
		d["connections"] = []any{core.Document{"id": "provider", "name": "Provider", "baseURL": "https://provider.invalid", "proxyPolicy": "proxy", "protocols": []any{"chat"}}}
		return core.MergeProxySettings(d, core.ProxySettings{Enabled: true, URL: proxy.URL})
	})
	if err != nil {
		t.Fatal(err)
	}
	transport, err := rt.quotaTransport("connection:provider", "http://balance.invalid")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport, Timeout: time.Second}
	resp, err := client.Get("http://balance.invalid")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if hits.Load() != 1 {
		t.Fatal("balance request bypassed proxy")
	}
}

func TestQuotaConcurrentRotationAndCancellation(t *testing.T) {
	vault := newAccountVault(t.TempDir(), newV12MemKeys())
	capture := func(key string) {
		raw, _ := json.Marshal(kimi.AccountSession{KimiCode: map[string]any{"apiKey": key}})
		if _, err := vault.capture(accountCapture{UserID: "test", Session: raw}); err != nil {
			t.Fatal(err)
		}
	}
	capture("first")
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var calls atomic.Int32
	cache := newAccountQuotaCache()
	cache.fetch = func(ctx context.Context, key string) (quota.CodeUsagePayload, string, *int) {
		calls.Add(1)
		if key == "first" {
			once.Do(func() { close(started) })
			select {
			case <-ctx.Done():
				return quota.CodeUsagePayload{}, "timeout", nil
			case <-release:
			}
		}
		return quota.CodeUsagePayload{Windows: []quota.CodeUsageWindow{{Key: key}}}, "", nil
	}
	n := &Native{accounts: &accountManager{vault: vault}, accountQuotas: cache}
	read := func(ctx context.Context) []accountQuotaEntry {
		out, err := n.readAccountQuotas(ctx, false)
		if err != nil {
			t.Error(err)
			return nil
		}
		return out["accounts"].([]accountQuotaEntry)
	}
	old := make(chan []accountQuotaEntry, 1)
	go func() { old <- read(t.Context()) }()
	<-started
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if rows := read(ctx); len(rows) != 1 || rows[0].ErrorReason != "cancelled" || calls.Load() != 1 {
		t.Fatal("duplicate fetch or cancelled waiter not released")
	}
	capture("second")
	if rows := read(t.Context()); len(rows) != 1 || rows[0].Windows[0].Key != "second" {
		t.Fatal("wrong account generation")
	}
	close(release)
	if rows := <-old; len(rows) != 0 {
		t.Fatal("returned results for a retired credential")
	}
	if rows := read(t.Context()); len(rows) != 1 || !rows[0].Cached || rows[0].Windows[0].Key != "second" || calls.Load() != 2 {
		t.Fatal("old response poisoned the cache")
	}
}

func TestNotificationsBoundedAcrossModels(t *testing.T) {
	store := newAlertStore()
	store.notifyFn = func(string, string) {}
	for i := 0; i < 200; i++ {
		store.Record(protocol.GatewayAlert{Model: string(rune('A' + i)), Message: "test"}, true)
	}
	if len(store.lastNotified) > maxNotificationsPerWindow || len(store.Recent()) != maxRecentAlerts {
		t.Fatal("unbounded notification burst")
	}
}

func TestBackupTavilyImportUnderMutationLock(t *testing.T) {
	s, _, _, dir := newV12TestService(t)
	p, err := newIsolatedTestPolicies(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := &Native{service: s, policies: p}
	if err = n.initEnhancements(); err != nil {
		t.Fatal(err)
	}
	defer n.web.Close()
	s.BackupExportExtra = n.exportWebProvider
	s.BackupImportExtra = n.importWebProviderLocked
	if _, err = n.webAction(core.Document{"action": "save", "provider": "tavily", "apiKey": "synthetic-tavily-key"}); err != nil {
		t.Fatal(err)
	}
	const pass = "isolated-backup-2049"
	b, err := s.exportBackup(context.Background(), core.Document{"passphrase": pass})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = n.webAction(core.Document{"action": "save", "provider": "official"}); err != nil {
		t.Fatal(err)
	}
	if n.exportWebProvider()[backupCredTavilyKey] != "" {
		t.Fatal("disabled provider would be re-enabled")
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.importBackup(context.Background(), core.Document{"passphrase": pass, "dataBase64": b["dataBase64"], "mode": "replace"})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("import stalled under the mutation lock")
	}
	if n.web.Provider() != "tavily" {
		t.Fatal("active provider was not restored")
	}
	s.BackupImportExtra = func(map[string]string) error { return errors.New("credentials_unavailable") }
	if _, err := s.importBackup(context.Background(), core.Document{"passphrase": pass, "dataBase64": b["dataBase64"], "mode": "replace"}); err == nil {
		t.Fatal("provider failure reported success")
	}
}

func TestProxyFailureRestoresPriorCredential(t *testing.T) {
	s, _, keys, _ := newV12TestService(t)
	_, rev, _ := s.Store.Read()
	oldURL := "http://user:old@localhost:8080"
	if _, err := s.saveProxy(core.Document{"revision": rev, "url": oldURL, "enabled": true}); err != nil {
		t.Fatal(err)
	}
	_, rev, _ = s.Store.Read()
	s.OnConfig = func(d core.Document) error {
		if core.Revision(d) != rev {
			return errors.New("apply_failed")
		}
		return nil
	}
	if _, err := s.saveProxy(core.Document{"revision": rev, "url": "http://user:next@localhost:8081"}); err == nil {
		t.Fatal("lost apply error")
	}
	d, actual, err := s.Store.Read()
	if err != nil || actual != rev || resolveProxyURL(d, keys) != oldURL || len(keys.data) != 1 {
		t.Fatal("failed apply changed durable proxy or left staged credentials")
	}
}

func TestGatewayCredentialIsolation(t *testing.T) {
	s, rt, _, _ := newV12TestService(t)
	for _, tc := range []struct {
		method, path, origin, key string
		allowed                   bool
	}{
		{"GET", "/api/state", s.Endpoint.URL, s.Endpoint.Key, true},
		{"GET", "/api/gateway/credentials", s.Endpoint.URL, s.Endpoint.Key, false},
		{"POST", "/api/gateway/credentials", s.Endpoint.URL, rt.Token(), false},
		{"POST", "/api/gateway/credentials", "https://foreign.invalid", s.Endpoint.Key, false},
		{"POST", "/api/gateway/credentials", "", s.Endpoint.Key, false},
	} {
		req := httptest.NewRequest(tc.method, s.Endpoint.URL+tc.path, strings.NewReader("{}"))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Authorization", "Bearer "+tc.key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if (w.Code == 200) != tc.allowed || strings.Contains(w.Body.String(), rt.Token()) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: %d, unexpected access or cache policy", tc.method, tc.path, w.Code)
		}
	}
	code, _ := v12Request(t, s, "POST", "/api/backup/import", core.Document{"data": strings.Repeat("x", 8<<20)})
	if code != 413 {
		t.Fatalf("large backup: got %d", code)
	}
}
