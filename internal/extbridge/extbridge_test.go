package extbridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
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

func TestEndToEndMITMModelsChatAndSelfTest(t *testing.T) {
	for _, profile := range []Profile{KimiCodeProfile(), KimiWorkProfile()} {
		t.Run(profile.AppID, func(t *testing.T) {
			testEndToEndMITMForProfile(t, profile)
		})
	}
}

func testEndToEndMITMForProfile(t *testing.T, profile Profile) {
	t.Helper()
	upstreamModelsCalled := 0
	upstreamChatCalled := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/coding/v1/models":
			upstreamModelsCalled++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","default_model_id":"k2d8","data":[{"id":"k2d8","display_name":"Kimi K2.8"}]}`))
		case "/coding/v1/chat/completions":
			upstreamChatCalled++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"up-1","choices":[{"message":{"role":"assistant","content":"official-ok"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	var localModelSeen string
	dir := t.TempDir()
	port := pickFreePort(t)
	mgr := NewManager(Options{
		Profile:         profile,
		StateDir:        dir,
		TargetOrigin:    upstream.URL,
		SharedLeasePath: filepath.Join(dir, "lease.json"),
		VerifyTrust:     func(context.Context, string, []byte, string) (bool, error) { return true, nil },
		InspectSysProxy: func(context.Context, int) SystemProxyStatus { return SystemProxyStatus{Supported: true} },
		ListModels: func(context.Context) []GatewayModel {
			return []GatewayModel{
				{
					ID:               "anthropic/claude-sonnet",
					DisplayName:      "Claude Sonnet",
					ProviderLabel:    "Anthropic",
					ContextWindow:    200000,
					SupportedEfforts: []string{"low", "high"},
					DefaultEffort:    "high",
				},
			}
		},
		ChatHandler: func(w http.ResponseWriter, r *http.Request, modelID string) {
			localModelSeen = modelID
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":"local-1","model":%q,"choices":[{"message":{"role":"assistant","content":"local-ok"}}]}`, modelID)
		},
	})
	defer mgr.Close()

	cfg := profile.DefaultConfig()
	cfg.Enabled = true
	cfg.Port = port
	cfg.TargetModelID = "anthropic/claude-sonnet"
	cfg.OverrideQuickActions = true
	if err := mgr.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if mgr.ListenPort() != port {
		t.Fatalf("ListenPort = %d, want %d", mgr.ListenPort(), port)
	}

	// 1. Verify /health and every PAC path (canonical + legacy).
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	var health map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&health)
	_ = resp.Body.Close()
	if health["appId"] != profile.AppID || health["pacPath"] != profile.CanonicalPACPath || health["modelPrefix"] != profile.ModelPrefix {
		t.Fatalf("unexpected /health payload: %+v", health)
	}

	for _, pacPath := range profile.AllPACPaths() {
		pacResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, pacPath))
		if err != nil {
			t.Fatalf("GET %s: %v", pacPath, err)
		}
		pacBytes, _ := io.ReadAll(pacResp.Body)
		_ = pacResp.Body.Close()
		if pacResp.StatusCode != http.StatusOK || !strings.Contains(string(pacBytes), fmt.Sprintf("127.0.0.1:%d", port)) {
			t.Fatalf("unexpected PAC body for %s (%d): %s", pacPath, pacResp.StatusCode, string(pacBytes))
		}
	}

	// 2. Verify SelfTest passes end-to-end.
	stRes := mgr.SelfTest(context.Background())
	if !stRes.OK || !stRes.TLSHandshakeOK || !stRes.ModelsEndpointOK || stRes.InjectedModelCount != 1 {
		t.Fatalf("SelfTest failed: %+v", stRes)
	}

	// Helper to send HTTPS request through CONNECT proxy to agent-gw.kimi.com.
	pool, err := mgr.ca.certPool()
	if err != nil {
		t.Fatalf("certPool: %v", err)
	}
	doViaProxy := func(req *http.Request) (*http.Response, []byte) {
		t.Helper()
		raw, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatalf("dial proxy: %v", err)
		}
		defer raw.Close()
		_, _ = io.WriteString(raw, "CONNECT agent-gw.kimi.com:443 HTTP/1.1\r\nHost: agent-gw.kimi.com:443\r\n\r\n")
		br := bufio.NewReader(raw)
		cResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil || cResp.StatusCode != 200 {
			t.Fatalf("CONNECT failed: resp=%v err=%v", cResp, err)
		}
		tlsConn := tls.Client(&bufferedConn{Conn: raw, r: br}, &tls.Config{
			ServerName: TargetHost,
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.Handshake(); err != nil {
			t.Fatalf("TLS handshake: %v", err)
		}
		req.Host = TargetHost
		req.Header.Set("Connection", "close")
		if err := req.Write(tlsConn); err != nil {
			t.Fatalf("write inner req: %v", err)
		}
		innerResp, err := http.ReadResponse(bufio.NewReader(tlsConn), req)
		if err != nil {
			t.Fatalf("read inner resp: %v", err)
		}
		defer innerResp.Body.Close()
		body, _ := io.ReadAll(innerResp.Body)
		return innerResp, body
	}

	// 3. Extension GET /coding/v1/models injects prefixed model alongside official model.
	prefixedID := profile.ModelPrefix + "anthropic/claude-sonnet"
	mReq, _ := http.NewRequest(http.MethodGet, "https://agent-gw.kimi.com/coding/v1/models", nil)
	mReq.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
	mResp, mBody := doViaProxy(mReq)
	if mResp.StatusCode != 200 || !strings.Contains(string(mBody), `"`+prefixedID+`"`) || !strings.Contains(string(mBody), `"k2d8"`) {
		t.Fatalf("models merge failed: status=%d body=%s", mResp.StatusCode, string(mBody))
	}
	if upstreamModelsCalled != 1 {
		t.Fatalf("expected 1 upstream /models call, got %d", upstreamModelsCalled)
	}

	// 4. Extension POST /coding/v1/chat/completions with profile prefix routes to local ChatHandler.
	cReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions",
		bytes.NewBufferString(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, prefixedID)))
	cReq.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
	cReq.Header.Set("Content-Type", "application/json")
	cResp, cBody := doViaProxy(cReq)
	if cResp.StatusCode != 200 || localModelSeen != "anthropic/claude-sonnet" || !strings.Contains(string(cBody), "local-ok") {
		t.Fatalf("prefixed chat routing failed: status=%d model=%q body=%s", cResp.StatusCode, localModelSeen, string(cBody))
	}

	// 5. Quick-action selection request intercepts to TargetModelID.
	localModelSeen = ""
	qaBody := `{"model":"k2d8","messages":[{"role":"system","content":"Explain the selected page text to help an unfamiliar reader."},{"role":"user","content":"⟦hello⟧"}]}`
	qaReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions", bytes.NewBufferString(qaBody))
	qaReq.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
	qaReq.Header.Set("Content-Type", "application/json")
	qaResp, qaOut := doViaProxy(qaReq)
	if qaResp.StatusCode != 200 || localModelSeen != "anthropic/claude-sonnet" || !strings.Contains(string(qaOut), "local-ok") {
		t.Fatalf("quick-action routing failed: status=%d model=%q body=%s", qaResp.StatusCode, localModelSeen, string(qaOut))
	}

	// 6. Non-extension request passes straight through to upstream.
	pReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions",
		bytes.NewBufferString(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, prefixedID)))
	pReq.Header.Set("Content-Type", "application/json")
	pResp, pBody := doViaProxy(pReq)
	if pResp.StatusCode != 200 || upstreamChatCalled != 1 || !strings.Contains(string(pBody), "official-ok") {
		t.Fatalf("non-extension passthrough failed: status=%d upstreamCalls=%d body=%s", pResp.StatusCode, upstreamChatCalled, string(pBody))
	}
}
