package extbridge

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

func pickFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pickFreePort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestCANameConstraintsStrictlyTargetHost(t *testing.T) {
	dir := t.TempDir()
	store := newCAStore(dir)
	caCert, caKey, _, err := store.ensureCA()
	if err != nil {
		t.Fatalf("ensureCA: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(store.keyPath())
		if err != nil {
			t.Fatalf("stat ca.key: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected ca.key mode 0600, got %o", perm)
		}
	}
	leafTLS, _, err := store.targetLeaf()
	if err != nil {
		t.Fatalf("targetLeaf: %v", err)
	}
	pool, err := store.certPool()
	if err != nil {
		t.Fatalf("certPool: %v", err)
	}
	if _, err := leafTLS.Leaf.Verify(x509.VerifyOptions{
		DNSName: TargetHost,
		Roots:   pool,
	}); err != nil {
		t.Fatalf("expected valid leaf for %s, got %v", TargetHost, err)
	}

	// Sign a rogue leaf for example.com using the same CA: x509 NameConstraints
	// must reject it cryptographically.
	rogueKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate rogue key: %v", err)
	}
	now := time.Now().UTC()
	rogueTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(99),
		Subject:      pkix.Name{CommonName: "example.com"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"example.com"},
	}
	rogueDER, err := x509.CreateCertificate(rand.Reader, rogueTmpl, caCert, &rogueKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create rogue cert: %v", err)
	}
	rogueCert, err := x509.ParseCertificate(rogueDER)
	if err != nil {
		t.Fatalf("parse rogue cert: %v", err)
	}
	if _, err := rogueCert.Verify(x509.VerifyOptions{
		DNSName: "example.com",
		Roots:   pool,
	}); err == nil {
		t.Fatalf("expected NameConstraints to reject example.com leaf cert")
	}
}

func TestExtBridgeEndToEndRoutingAndIsolation(t *testing.T) {
	var upstreamModelsStatus atomic.Int32
	upstreamModelsStatus.Store(http.StatusOK)
	var upstreamChatHits atomic.Int32
	var upstreamAuthHits atomic.Int32

	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/coding/v1/auth/session":
			upstreamAuthHits.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "kimi_sess", Value: "ok-cookie", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"authenticated":true,"cookieSeen":"`+r.Header.Get("Cookie")+`"}`)
		case "/coding/v1/models":
			if st := int(upstreamModelsStatus.Load()); st != http.StatusOK {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(st)
				_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "models_sess", Value: "fresh", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"object":"list",
				"default_model_id":"k2p5",
				"cache_ttl_seconds":300,
				"data":[{"id":"k2p5","display_name":"Kimi Official","max_context_tokens":262144}]
			}`)
		case "/coding/v1/chat/completions":
			upstreamChatHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"source":"upstream-official"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	// Plain HTTP backend to test blind CONNECT tunneling for non-target hosts.
	otherHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "blind-tunnel-ok")
	}))
	defer otherHost.Close()

	const gwToken = "test-gateway-secret-token"
	var gwSeenModel atomic.Value
	var gwSeenSession atomic.Value
	gateway := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "wrong path", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+gwToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// Must never forward browser Origin or Sec-Fetch-* into Gateway!
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "browser_request_refused", http.StatusForbidden)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		gwSeenModel.Store(req["model"])
		gwSeenSession.Store(r.Header.Get("X-Session-Id"))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "data: {\"source\":\"local-gateway\",\"model\":%q}\n\ndata: [DONE]\n\n", req["model"])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	})

	var trusted atomic.Bool
	trusted.Store(true)

	stateDir := t.TempDir()
	port := pickFreePort(t)
	mgr := NewManager(Options{
		StateDir:     stateDir,
		Gateway:      func() http.Handler { return gateway },
		GatewayKey:   func() string { return gwToken },
		TargetOrigin: upstream.URL,
		UpstreamTransport: func() *http.Transport {
			return upstream.Client().Transport.(*http.Transport)
		},
		ListModels: func() []GatewayModel {
			return []GatewayModel{
				{
					ID:               "deepseek-v4",
					DisplayName:      "DeepSeek V4",
					ProviderLabel:    "Magpie",
					ContextWindow:    131072,
					SupportedEfforts: []string{"low", "high"},
					DefaultEffort:    "high",
				},
				{
					ID:               "kimi-for-coding",
					DisplayName:      "Kimi Code",
					ProviderLabel:    "Kimi Code",
					ContextWindow:    262144,
					SupportedEfforts: []string{"low", "medium", "high"},
					DefaultEffort:    "medium",
					IsKimiCode:       true,
				},
			}
		},
		VerifyTrust: func(context.Context, string, []byte, string) (bool, error) {
			return trusted.Load(), nil
		},
		InstallTrust: func(context.Context, string) error {
			trusted.Store(true)
			return nil
		},
		UninstallTrust: func(context.Context, string, string) error {
			trusted.Store(false)
			return nil
		},
	})
	defer mgr.Close()

	cfg := core.ExtBridgeSettings{
		Enabled:          true,
		Port:             port,
		TargetModelID:    "kimi-for-coding",
		OverrideOfficial: true,
		InjectModels:     true,
	}
	if err := mgr.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("parse proxyURL: %v", err)
	}
	caPool, err := mgr.ca.certPool()
	if err != nil {
		t.Fatalf("certPool: %v", err)
	}
	extClient := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{RootCAs: caPool, MinVersion: tls.VersionTLS12},
		},
		Timeout: 10 * time.Second,
	}

	// 1. Plain HTTP PAC endpoint.
	pacResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/extbridge.pac", port))
	if err != nil {
		t.Fatalf("GET /extbridge.pac: %v", err)
	}
	pacBody, _ := io.ReadAll(pacResp.Body)
	pacResp.Body.Close()
	if pacResp.StatusCode != http.StatusOK || !strings.Contains(string(pacBody), fmt.Sprintf("PROXY 127.0.0.1:%d; DIRECT", port)) {
		t.Fatalf("unexpected PAC response (%d): %s", pacResp.StatusCode, string(pacBody))
	}

	// 2. Auth endpoint passes through untouched with Cookie and Set-Cookie preserved.
	authReq, _ := http.NewRequest(http.MethodGet, "https://agent-gw.kimi.com/coding/v1/auth/session", nil)
	authReq.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
	authReq.Header.Set("Cookie", "sid=abc")
	authResp, err := extClient.Do(authReq)
	if err != nil {
		t.Fatalf("GET auth/session: %v", err)
	}
	authBytes, _ := io.ReadAll(authResp.Body)
	authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK || !strings.Contains(string(authBytes), `"cookieSeen":"sid=abc"`) {
		t.Fatalf("auth passthrough mismatch: %d %s", authResp.StatusCode, string(authBytes))
	}
	if !strings.Contains(authResp.Header.Get("Set-Cookie"), "kimi_sess=ok-cookie") {
		t.Fatalf("auth Set-Cookie lost: %v", authResp.Header.Values("Set-Cookie"))
	}
	if upstreamAuthHits.Load() != 1 {
		t.Fatalf("expected 1 upstream auth hit, got %d", upstreamAuthHits.Load())
	}

	// 3. GET /coding/v1/models merges kwp/ models with TargetModelID first + preserves Set-Cookie.
	modelsReq, _ := http.NewRequest(http.MethodGet, "https://agent-gw.kimi.com/coding/v1/models", nil)
	modelsReq.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
	modelsResp, err := extClient.Do(modelsReq)
	if err != nil {
		t.Fatalf("GET models: %v", err)
	}
	var modelsDoc struct {
		DefaultModelID  string `json:"default_model_id"`
		CacheTTLSeconds int    `json:"cache_ttl_seconds"`
		Data            []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(modelsResp.Body).Decode(&modelsDoc); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	modelsResp.Body.Close()
	if modelsDoc.DefaultModelID != "kwp/kimi-for-coding" || modelsDoc.CacheTTLSeconds != 30 {
		t.Fatalf("unexpected models header: %+v", modelsDoc)
	}
	if len(modelsDoc.Data) != 3 || modelsDoc.Data[0].ID != "kwp/kimi-for-coding" || modelsDoc.Data[1].ID != "kwp/deepseek-v4" || modelsDoc.Data[2].ID != "k2p5" {
		t.Fatalf("unexpected merged model order: %+v", modelsDoc.Data)
	}
	if !strings.Contains(modelsResp.Header.Get("Set-Cookie"), "models_sess=fresh") {
		t.Fatalf("models Set-Cookie lost: %v", modelsResp.Header.Values("Set-Cookie"))
	}

	// 4. Upstream 401 on /models must pass through verbatim (never fake login).
	upstreamModelsStatus.Store(http.StatusUnauthorized)
	unauthReq, _ := http.NewRequest(http.MethodGet, "https://agent-gw.kimi.com/coding/v1/models", nil)
	unauthReq.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
	unauthResp, err := extClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("GET models 401: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 passthrough, got %d", unauthResp.StatusCode)
	}
	upstreamModelsStatus.Store(http.StatusOK)

	// 5. Explicit kwp/ model routes to local Gateway with stripped prefix, CORS, and X-Session-Id.
	chatReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions",
		bytes.NewBufferString(`{"model":"kwp/deepseek-v4","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	chatReq.Header.Set("Content-Type", "application/json")
	chatReq.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
	chatReq.Header.Set("Sec-Fetch-Site", "cross-site")
	chatReq.Header.Set("X-Kimi-Chat-Id", "ext-chat-42")
	chatResp, err := extClient.Do(chatReq)
	if err != nil {
		t.Fatalf("POST kwp/ chat: %v", err)
	}
	chatBody, _ := io.ReadAll(chatResp.Body)
	chatResp.Body.Close()
	if chatResp.StatusCode != http.StatusOK || !strings.Contains(string(chatBody), `"model":"deepseek-v4"`) {
		t.Fatalf("unexpected kwp/ chat response (%d): %s", chatResp.StatusCode, string(chatBody))
	}
	if chatResp.Header.Get("Access-Control-Allow-Origin") != "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg" {
		t.Fatalf("missing CORS header: %q", chatResp.Header.Get("Access-Control-Allow-Origin"))
	}
	if gwSeenModel.Load() != "deepseek-v4" || gwSeenSession.Load() != "ext-chat-42" {
		t.Fatalf("gateway saw model=%v session=%v", gwSeenModel.Load(), gwSeenSession.Load())
	}
	if upstreamChatHits.Load() != 0 {
		t.Fatalf("kwp/ chat must not hit upstream, got %d", upstreamChatHits.Load())
	}

	// 6. Official model with OverrideOfficial=true rewrites to TargetModelID (kimi-for-coding).
	offReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions",
		bytes.NewBufferString(`{"model":"k2p5","messages":[{"role":"user","content":"hi"}]}`))
	offReq.Header.Set("Content-Type", "application/json")
	offReq.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
	offResp, err := extClient.Do(offReq)
	if err != nil {
		t.Fatalf("POST override chat: %v", err)
	}
	offBody, _ := io.ReadAll(offResp.Body)
	offResp.Body.Close()
	if offResp.StatusCode != http.StatusOK || !strings.Contains(string(offBody), `"model":"kimi-for-coding"`) {
		t.Fatalf("expected override to kimi-for-coding, got (%d): %s", offResp.StatusCode, string(offBody))
	}
	if upstreamChatHits.Load() != 0 {
		t.Fatalf("override chat must not hit upstream")
	}

	// 7. Non-extension (Kimi.app desktop) traffic passes through untouched even when OverrideOfficial=true.
	deskReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions",
		bytes.NewBufferString(`{"model":"k2p5","messages":[{"role":"user","content":"hi"}]}`))
	deskReq.Header.Set("Content-Type", "application/json")
	deskReq.Header.Set("User-Agent", "Mozilla/5.0 Electron/34.0.0")
	deskResp, err := extClient.Do(deskReq)
	if err != nil {
		t.Fatalf("POST desktop chat: %v", err)
	}
	deskBody, _ := io.ReadAll(deskResp.Body)
	deskResp.Body.Close()
	if deskResp.StatusCode != http.StatusOK || !strings.Contains(string(deskBody), `"source":"upstream-official"`) {
		t.Fatalf("desktop traffic must pass through untouched, got (%d): %s", deskResp.StatusCode, string(deskBody))
	}
	if upstreamChatHits.Load() != 1 {
		t.Fatalf("expected 1 upstream chat hit for desktop, got %d", upstreamChatHits.Load())
	}

	// 8. Live reconfigure on same port with OverrideOfficial=false allows official extension requests through.
	cfg.OverrideOfficial = false
	if err := mgr.Configure(cfg); err != nil {
		t.Fatalf("live Configure: %v", err)
	}
	offReq2, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions",
		bytes.NewBufferString(`{"model":"k2p5","messages":[{"role":"user","content":"hi"}]}`))
	offReq2.Header.Set("Content-Type", "application/json")
	offReq2.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
	offResp2, err := extClient.Do(offReq2)
	if err != nil {
		t.Fatalf("POST official passthrough: %v", err)
	}
	offBody2, _ := io.ReadAll(offResp2.Body)
	offResp2.Body.Close()
	if offResp2.StatusCode != http.StatusOK || !strings.Contains(string(offBody2), `"source":"upstream-official"`) {
		t.Fatalf("expected upstream passthrough when OverrideOfficial=false, got (%d): %s", offResp2.StatusCode, string(offBody2))
	}

	// 9. Unavailable target model fails loudly with 409 instead of silently burning Work quota.
	cfg.OverrideOfficial = true
	cfg.TargetModelID = "deleted-model"
	if err := mgr.Configure(cfg); err != nil {
		t.Fatalf("Configure deleted target: %v", err)
	}
	failReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions",
		bytes.NewBufferString(`{"model":"k2p5","messages":[{"role":"user","content":"hi"}]}`))
	failReq.Header.Set("Content-Type", "application/json")
	failReq.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
	failResp, err := extClient.Do(failReq)
	if err != nil {
		t.Fatalf("POST deleted target: %v", err)
	}
	failBody, _ := io.ReadAll(failResp.Body)
	failResp.Body.Close()
	if failResp.StatusCode != http.StatusConflict || !strings.Contains(string(failBody), "ext_bridge_model_unavailable") {
		t.Fatalf("expected 409 ext_bridge_model_unavailable, got (%d): %s", failResp.StatusCode, string(failBody))
	}

	// 10. Blind CONNECT tunnel works for non-target host, and self-loop CONNECT returns 502.
	otherURL, _ := url.Parse(otherHost.URL)
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", otherURL.Host, otherURL.Host)
	buf := make([]byte, 128)
	n, _ := conn.Read(buf)
	if !strings.Contains(string(buf[:n]), "200 Connection Established") {
		conn.Close()
		t.Fatalf("expected 200 Connection Established for blind tunnel, got %q", string(buf[:n]))
	}
	_, _ = fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", otherURL.Host)
	blindOut, _ := io.ReadAll(conn)
	conn.Close()
	if !strings.Contains(string(blindOut), "blind-tunnel-ok") {
		t.Fatalf("blind tunnel body mismatch: %q", string(blindOut))
	}

	loopConn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial loop proxy: %v", err)
	}
	_, _ = fmt.Fprintf(loopConn, "CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n", port, port)
	n, _ = loopConn.Read(buf)
	loopConn.Close()
	if !strings.Contains(string(buf[:n]), "502 Bad Gateway") {
		t.Fatalf("expected 502 loop protection, got %q", string(buf[:n]))
	}

	// 11. SelfTest & CA uninstall/install status.
	st := mgr.SelfTest(context.Background())
	if !st.OK || !st.TLSHandshakeOK || !st.ModelsEndpointOK || st.InjectedModelCount != 2 {
		t.Fatalf("expected SelfTest OK with 2 injected models, got %+v", st)
	}
	info, err := mgr.UninstallCA(context.Background())
	if err != nil || info.Trusted {
		t.Fatalf("UninstallCA: err=%v info=%+v", err, info)
	}
	stUntrusted := mgr.SelfTest(context.Background())
	if stUntrusted.OK || stUntrusted.Error != "cert_not_trusted" || !stUntrusted.TLSHandshakeOK {
		t.Fatalf("expected untrusted SelfTest with TLSHandshakeOK=true, got %+v", stUntrusted)
	}
	info, err = mgr.InstallCA(context.Background())
	if err != nil || !info.Trusted {
		t.Fatalf("InstallCA: err=%v info=%+v", err, info)
	}

	// 12. Disable stops proxy cleanly.
	cfg.Enabled = false
	if err := mgr.Configure(cfg); err != nil {
		t.Fatalf("disable Configure: %v", err)
	}
	status := mgr.Status(context.Background())
	if status.Running || status.InterceptedRequests != 2 {
		t.Fatalf("unexpected final status: %+v", status)
	}
}
