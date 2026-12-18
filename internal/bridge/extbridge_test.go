package bridge

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/extbridge"
)

func pickBridgeFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pickBridgeFreePort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestExtBridgeAPILifecycleAndRealGatewayForwarding(t *testing.T) {
	// Mock real Kimi Code upstream that protocol.Gateway forwards to.
	mockCodeUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-code-1",
			"object":  "chat.completion",
			"created": 1700000000,
			"model":   req["model"],
			"choices": []any{map[string]any{
				"index":         0,
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "routed-via-kimi-code-gateway"},
			}},
			"usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 8, "total_tokens": 20},
		})
	}))
	defer mockCodeUpstream.Close()

	svc, rt, _, dir := newV12TestService(t)
	var trusted atomic.Bool
	var pacActive atomic.Bool
	mgr := extbridge.NewManager(extbridge.Options{
		Profile:  kimiWorkExtBridgeProfile(),
		StateDir: dir,
		ChatHandler: func(w http.ResponseWriter, r *http.Request, _ string) {
			r.Header.Set("Authorization", "Bearer "+rt.Token())
			svc.Gateway.ServeHTTP(w, r)
		},
		ListModels: func(context.Context) []extbridge.GatewayModel {
			d, _, err := svc.Store.Read()
			if err != nil {
				return nil
			}
			return svc.extBridgeModels(d)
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
		DetectChain: func(context.Context, int) extbridge.SystemProxyChain {
			return extbridge.SystemProxyChain{Active: true, HTTPProxy: "127.0.0.1:7890", HTTPSProxy: "127.0.0.1:7890"}
		},
		InspectSysProxy: func(_ context.Context, p int) extbridge.SystemProxyStatus {
			st := extbridge.SystemProxyStatus{Supported: true, ChainedProxy: "127.0.0.1:7890", Services: []string{"Ethernet"}}
			if pacActive.Load() {
				st.Active = true
				st.ConfiguredURL = fmt.Sprintf("http://127.0.0.1:%d/extbridge.pac", p)
			}
			return st
		},
		ApplySysProxy: func(context.Context, string, string) error {
			pacActive.Store(true)
			return nil
		},
		RestoreSysProxy: func(context.Context, string, int) error {
			pacActive.Store(false)
			return nil
		},
		InstallAndApply: func(context.Context, string, string, string) (bool, error) {
			trusted.Store(true)
			pacActive.Store(true)
			return false, nil
		},
		RestoreAndUninstall: func(context.Context, string, string, string, int) error {
			pacActive.Store(false)
			trusted.Store(false)
			return nil
		},
	})
	svc.ExtBridge = mgr
	defer mgr.Close()

	// 1. Default state is OFF.
	code, state := v12Request(t, svc, http.MethodGet, "/api/state", nil)
	if code != 200 {
		t.Fatalf("GET /api/state = %d", code)
	}
	eb := core.Object(state["extBridge"])
	if eb["enabled"] != false || eb["port"] != float64(core.DefaultExtBridgePort) {
		t.Fatalf("unexpected default extBridge state: %#v", eb)
	}
	rev := core.String(state["revision"])

	// 2. Seed a Kimi Code connection + model so recommendedModelId picks it.
	code, res := v12Request(t, svc, http.MethodPost, "/api/workspace", core.Document{
		"revision": rev,
		"connections": []any{
			core.Document{
				"id":               "conn-kimi-code",
				"name":             "Kimi Code (国内)",
				"providerPresetId": "kimi-code-cn",
				"baseURL":          mockCodeUpstream.URL,
				"apiKeyEnv":        "KIMI_CODE_KEY",
				"apiKey":           "sk-kimi-code-test-secret",
				"protocols":        []any{"chat"},
			},
		},
		"models": []any{
			core.Document{
				"id":               "kimi-for-coding",
				"name":             "Kimi for Coding",
				"connectionId":     "conn-kimi-code",
				"upstreamModelId":  "kimi-for-coding",
				"protocol":         "chat",
				"contextWindow":    float64(262144),
				"tools":            true,
				"reasoning":        true,
				"reasoningEfforts": []any{"low", "medium", "high"},
				"defaultEffort":    "medium",
			},
		},
	})
	if code != 200 {
		t.Fatalf("seed workspace = %d: %#v", code, res)
	}
	state = core.Object(res["state"])
	rev = core.String(state["revision"])
	eb = core.Object(state["extBridge"])
	if eb["recommendedModelId"] != "kimi-for-coding" {
		t.Fatalf("expected recommendedModelId=kimi-for-coding, got %#v", eb["recommendedModelId"])
	}

	// 3. Occupy a port to verify port-in-use returns 409 and does NOT save enabled=true.
	busyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	busyPort := busyLn.Addr().(*net.TCPAddr).Port
	code, errResp := v12Request(t, svc, http.MethodPost, "/api/ext-bridge", core.Document{
		"revision": rev,
		"enabled":  true,
		"port":     busyPort,
	})
	_ = busyLn.Close()
	if code != 409 {
		t.Fatalf("expected 409 on busy port, got %d: %#v", code, errResp)
	}
	doc, rev, _ := svc.Store.Read()
	if core.ReadExtBridgeSettings(doc).Enabled {
		t.Fatalf("failed port bind must not persist enabled=true")
	}

	// 4. Enable on free port -> defaults to inject-only (overrideOfficial=false, overrideQuickActions=false).
	port := pickBridgeFreePort(t)
	code, res = v12Request(t, svc, http.MethodPost, "/api/ext-bridge", core.Document{
		"revision": rev,
		"enabled":  true,
		"port":     port,
	})
	if code != 200 {
		t.Fatalf("enable ext-bridge = %d: %#v", code, res)
	}
	state = core.Object(res["state"])
	rev = core.String(state["revision"])
	eb = core.Object(state["extBridge"])
	rtObj := core.Object(eb["runtime"])
	if eb["enabled"] != true || eb["overrideOfficial"] != false || eb["overrideQuickActions"] != false || eb["targetModelId"] != "" || rtObj["running"] != true {
		t.Fatalf("unexpected enabled inject-only extBridge state: %#v", eb)
	}

	// 4b. Enabling overrideQuickActions auto-selects recommended kimi-for-coding model.
	code, res = v12Request(t, svc, http.MethodPost, "/api/ext-bridge", core.Document{
		"revision":             rev,
		"overrideQuickActions": true,
	})
	if code != 200 {
		t.Fatalf("enable overrideQuickActions = %d: %#v", code, res)
	}
	state = core.Object(res["state"])
	rev = core.String(state["revision"])
	eb = core.Object(state["extBridge"])
	activeTarget := core.Object(eb["activeTargetModel"])
	if eb["overrideQuickActions"] != true || eb["overrideOfficial"] != false || eb["targetModelId"] != "kimi-for-coding" || activeTarget["displayName"] != "Kimi for Coding" || activeTarget["available"] != true {
		t.Fatalf("unexpected quick-action override extBridge state: %#v", eb)
	}

	// 5. Unauthenticated GET /extbridge.pac works on Service and chains upstream system proxy.
	pacReq := httptest.NewRequest(http.MethodGet, svc.Endpoint.URL+"/extbridge.pac", nil)
	pacReq.Host = strings.TrimPrefix(svc.Endpoint.URL, "http://")
	pacRec := httptest.NewRecorder()
	svc.ServeHTTP(pacRec, pacReq)
	if pacRec.Code != 200 || !strings.Contains(pacRec.Body.String(), fmt.Sprintf("127.0.0.1:%d", port)) || !strings.Contains(pacRec.Body.String(), "127.0.0.1:7890") {
		t.Fatalf("unexpected /extbridge.pac (%d): %s", pacRec.Code, pacRec.Body.String())
	}

	// 5b. One-click takeover installs cert + applies OS PAC in one step, and sysproxy restore/apply endpoints work.
	code, tkRes := v12Request(t, svc, http.MethodPost, "/api/ext-bridge/takeover", core.Document{
		"revision":        rev,
		"enabled":         true,
		"autoSystemProxy": true,
	})
	if code != 200 || tkRes["ok"] != true {
		t.Fatalf("takeover enable = %d: %#v", code, tkRes)
	}
	state = core.Object(tkRes["state"])
	rev = core.String(state["revision"])
	// Saving extBridge must NOT trigger bogus connections.apply.state=failed / restartRequired=true.
	connsState := core.Object(state["connections"])
	if connsState["restartRequired"] != false || core.Object(connsState["apply"])["state"] != "applied" {
		t.Fatalf("extBridge save must keep connections applied without triggering restart-panel: %#v", connsState)
	}
	tkObj := core.Object(tkRes["takeover"])
	if tkObj["certTrusted"] != true || core.Object(tkObj["systemProxy"])["active"] != true {
		t.Fatalf("expected certTrusted + systemProxy active after takeover: %#v", tkObj)
	}
	code, spRes := v12Request(t, svc, http.MethodPost, "/api/ext-bridge/sysproxy/restore", core.Document{})
	if code != 200 || core.Object(spRes["systemProxy"])["active"] != false {
		t.Fatalf("sysproxy/restore = %d: %#v", code, spRes)
	}
	code, spRes = v12Request(t, svc, http.MethodPost, "/api/ext-bridge/sysproxy/apply", core.Document{})
	if code != 200 || core.Object(spRes["systemProxy"])["active"] != true {
		t.Fatalf("sysproxy/apply = %d: %#v", code, spRes)
	}

	// 6. Install CA via API -> SelfTest passes.
	code, certRes := v12Request(t, svc, http.MethodPost, "/api/ext-bridge/cert/install", core.Document{})
	if code != 200 || certRes["ok"] != true {
		t.Fatalf("cert/install = %d: %#v", code, certRes)
	}
	code, testRes := v12Request(t, svc, http.MethodPost, "/api/ext-bridge/test", core.Document{})
	if code != 200 || testRes["ok"] != true {
		t.Fatalf("ext-bridge/test = %d: %#v", code, testRes)
	}

	// 7. End-to-end HTTPS CONNECT -> extBridge -> REAL protocol.Gateway -> mock Kimi Code upstream!
	// Tests BOTH injected kwp/kimi-for-coding AND quick-translate replacement (while overrideOfficial stays false).
	caPath := core.String(core.Object(certRes["cert"])["certPath"])
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatalf("read ca.crt: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatalf("failed to parse CA PEM")
	}
	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	extClient := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		},
		Timeout: 10 * time.Second,
	}
	for _, bodyStr := range []string{
		`{"model":"kwp/kimi-for-coding","messages":[{"role":"user","content":"hello from extension dropdown"}]}`,
		`{"model":"k2d8","messages":[{"role":"system","content":"Translate only the selected term into the requested target language, even when its language differs from the page."},{"role":"user","content":"Translate the selected term into Chinese: ⟦hello⟧"}]}`,
	} {
		chatReq, _ := http.NewRequest(http.MethodPost, "https://agent-gw.kimi.com/coding/v1/chat/completions", bytes.NewBufferString(bodyStr))
		chatReq.Header.Set("Content-Type", "application/json")
		chatReq.Header.Set("Origin", "chrome-extension://bnlffdbcfnanfbknnlaflhlhkocccckg")
		chatReq.Header.Set("X-Kimi-Chat-Id", "browser-ext-session-1")
		chatResp, err := extClient.Do(chatReq)
		if err != nil {
			t.Fatalf("extension chat through real Runtime gateway: %v", err)
		}
		chatBytes, _ := io.ReadAll(chatResp.Body)
		chatResp.Body.Close()
		if chatResp.StatusCode != 200 || !strings.Contains(string(chatBytes), "routed-via-kimi-code-gateway") {
			t.Fatalf("real gateway forwarding failed (%d): %s", chatResp.StatusCode, string(chatBytes))
		}
	}

	// 8. Uninstall CA via API -> SelfTest reports untrusted.
	code, certRes = v12Request(t, svc, http.MethodPost, "/api/ext-bridge/cert/uninstall", core.Document{})
	if code != 200 || certRes["ok"] != true {
		t.Fatalf("cert/uninstall = %d: %#v", code, certRes)
	}
	code, testRes = v12Request(t, svc, http.MethodPost, "/api/ext-bridge/test", core.Document{})
	if code != 200 || testRes["ok"] != false {
		t.Fatalf("expected SelfTest failure after uninstall, got (%d): %#v", code, testRes)
	}

	// 9. Disable & restore defaults -> top-level extBridge key omitted cleanly for v1.1.24 rollback.
	code, res = v12Request(t, svc, http.MethodPost, "/api/ext-bridge", core.Document{
		"revision":             rev,
		"enabled":              false,
		"port":                 core.DefaultExtBridgePort,
		"targetModelId":        "",
		"overrideQuickActions": false,
		"overrideOfficial":     false,
		"injectModels":         true,
		"autoSystemProxy":      true,
	})
	if code != 200 {
		t.Fatalf("restore defaults = %d: %#v", code, res)
	}
	doc, _, _ = svc.Store.Read()
	if _, exists := doc[core.ExtBridgeSettingsKey]; exists {
		t.Fatalf("restoring extBridge defaults must omit key from gateway.json, got %#v", doc[core.ExtBridgeSettingsKey])
	}
}

func TestExtBridgeTakeoverAtomicallySavesModelPreferencesAndTracksSync(t *testing.T) {
	svc, _, _, dir := newV12TestService(t)
	var trusted atomic.Bool
	var pacActive atomic.Bool
	port := pickBridgeFreePort(t)
	mgr := extbridge.NewManager(extbridge.Options{
		Profile:  kimiWorkExtBridgeProfile(),
		StateDir: dir,
		ListModels: func(context.Context) []extbridge.GatewayModel {
			d, _, err := svc.Store.Read()
			if err != nil {
				return nil
			}
			return svc.extBridgeModels(d)
		},
		OnModelsSynced: func() { svc.InvalidateState("config") },
		VerifyTrust:    func(context.Context, string, []byte, string) (bool, error) { return trusted.Load(), nil },
		InspectSysProxy: func(context.Context, int) extbridge.SystemProxyStatus {
			return extbridge.SystemProxyStatus{Supported: true, Active: pacActive.Load()}
		},
		ApplySysProxy:   func(context.Context, string, string) error { pacActive.Store(true); return nil },
		RestoreSysProxy: func(context.Context, string, int) error { pacActive.Store(false); return nil },
		InstallAndApply: func(context.Context, string, string, string) (bool, error) {
			trusted.Store(true)
			pacActive.Store(true)
			return false, nil
		},
	})
	svc.ExtBridge = mgr
	defer mgr.Close()

	_, st := v12Request(t, svc, http.MethodGet, "/api/state", nil)
	rev := core.String(st["revision"])
	code, res := v12Request(t, svc, http.MethodPost, "/api/workspace", core.Document{
		"revision": rev,
		"connections": []any{
			core.Document{
				"id":        "conn-a",
				"name":      "Provider A",
				"baseURL":   "https://a.example/v1",
				"apiKeyEnv": "PROVIDER_A_KEY",
				"apiKey":    "sk-test-provider-a",
				"protocols": []any{"chat"},
			},
		},
		"models": []any{
			core.Document{"id": "kimi-model-a", "name": "Model A", "connectionId": "conn-a", "upstreamModelId": "model-a", "protocol": "chat", "contextWindow": float64(128000)},
			core.Document{"id": "kimi-model-b", "name": "Model B", "connectionId": "conn-a", "upstreamModelId": "model-b", "protocol": "chat", "contextWindow": float64(128000)},
		},
	})
	if code != 200 {
		t.Fatalf("seed workspace = %d: %#v", code, res)
	}
	rev = core.String(core.Object(res["state"])["revision"])

	code, tkRes := v12Request(t, svc, http.MethodPost, "/api/ext-bridge/takeover", core.Document{
		"revision":             rev,
		"enabled":              true,
		"port":                 port,
		"modelSyncMode":        core.ExtBridgeModelSyncSelected,
		"selectedModelIds":     []any{"kimi-model-b"},
		"hideOfficialModels":   true,
		"defaultModelId":       "kimi-model-b",
		"targetModelId":        "kimi-model-a",
		"overrideQuickActions": true,
	})
	if code != 200 || tkRes["ok"] != true {
		t.Fatalf("takeover with setup choices = %d: %#v", code, tkRes)
	}
	st = core.Object(tkRes["state"])
	rev = core.String(st["revision"])
	eb := core.Object(st["extBridge"])
	if eb["modelSyncMode"] != core.ExtBridgeModelSyncSelected ||
		eb["hideOfficialModels"] != true ||
		eb["defaultModelId"] != "kimi-model-b" ||
		eb["targetModelId"] != "kimi-model-a" ||
		eb["injectedModelCount"] != float64(1) {
		t.Fatalf("unexpected extBridge state after setup takeover: %#v", eb)
	}
	activeDef := core.Object(eb["activeDefaultModel"])
	if activeDef["id"] != "kimi-model-b" || activeDef["available"] != true || activeDef["inScope"] != true {
		t.Fatalf("unexpected activeDefaultModel: %#v", activeDef)
	}
	revBeforeModelEdit := intFromAny(core.Object(eb["runtime"])["modelsConfigRev"])

	// Mutating gateway models via /api/models advances modelsConfigRev for extension sync tracking.
	code, mRes := v12Request(t, svc, http.MethodPost, "/api/models", core.Document{
		"revision": rev,
		"models": []any{
			core.Document{"id": "kimi-model-a", "name": "Model A", "connectionId": "conn-a", "upstreamModelId": "model-a", "protocol": "chat", "contextWindow": float64(128000)},
			core.Document{"id": "kimi-model-b", "name": "Model B", "connectionId": "conn-a", "upstreamModelId": "model-b", "protocol": "chat", "contextWindow": float64(128000)},
			core.Document{"id": "kimi-model-c", "name": "Model C", "connectionId": "conn-a", "upstreamModelId": "model-c", "protocol": "chat", "contextWindow": float64(128000)},
		},
	})
	if code != 200 {
		t.Fatalf("update models = %d: %#v", code, mRes)
	}
	revAfterModelEdit := intFromAny(core.Object(core.Object(core.Object(mRes["state"])["extBridge"])["runtime"])["modelsConfigRev"])
	if revAfterModelEdit <= revBeforeModelEdit {
		t.Fatalf("expected /api/models to bump modelsConfigRev (%d -> %d)", revBeforeModelEdit, revAfterModelEdit)
	}
}

func TestExtBridgeModelsPrefersUpstreamModelIDOverGatewayRoutingID(t *testing.T) {
	svc := &Service{}
	doc := core.Document{
		"connections": []any{
			core.Document{"id": "minimax-cn", "name": "MiniMax（国内）", "providerPresetId": "minimax-coding-cn"},
		},
		"models": []any{
			core.Document{
				"id":              "minimax-cn/kimi-DeepSeek-Flash",
				"name":            "",
				"upstreamModelId": "DeepSeek-Flash",
				"connectionId":    "minimax-cn",
			},
		},
	}
	models := svc.extBridgeModels(doc)
	if len(models) != 1 || models[0].DisplayName != "DeepSeek-Flash" {
		t.Fatalf("expected blank display name to fall back to upstreamModelId DeepSeek-Flash, got %+v", models)
	}
}

func TestExtBridgeNormalizesLegacyOverrideOfficialAndInjectModels(t *testing.T) {
	svc, _, _, dir := newV12TestService(t)
	port := pickBridgeFreePort(t)
	mgr := extbridge.NewManager(extbridge.Options{
		Profile:  kimiWorkExtBridgeProfile(),
		StateDir: dir,
		ListModels: func(context.Context) []extbridge.GatewayModel {
			d, _, err := svc.Store.Read()
			if err != nil {
				return nil
			}
			return svc.extBridgeModels(d)
		},
		VerifyTrust:     func(context.Context, string, []byte, string) (bool, error) { return true, nil },
		InspectSysProxy: func(context.Context, int) extbridge.SystemProxyStatus { return extbridge.SystemProxyStatus{Supported: true} },
	})
	defer mgr.Close()
	svc.ExtBridge = mgr

	// Seed a legacy v1.2.0-preview.4 gateway.json with overrideOfficial=true & injectModels=false.
	doc, rev, err := svc.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	legacyDoc := cloneDocument(doc)
	legacyDoc["connections"] = []any{
		core.Document{"id": "conn-a", "name": "Kimi Code", "providerPresetId": "kimi-code", "baseURL": "https://api.kimi.com/coding/v1"},
	}
	legacyDoc["models"] = []any{
		core.Document{"id": "kimi-for-coding", "name": "Kimi for Coding", "connectionId": "conn-a", "upstreamModelId": "kimi-for-coding", "protocol": "chat", "contextWindow": float64(256000)},
	}
	if err := core.MergeExtBridgeSettings(legacyDoc, core.ExtBridgeSettings{
		Enabled:              true,
		Port:                 port,
		TargetModelID:        "kimi-for-coding",
		OverrideOfficial:     true,
		OverrideQuickActions: false,
		InjectModels:         false,
		AutoSystemProxy:      true,
	}); err != nil {
		t.Fatal(err)
	}
	committed, rev, err := svc.Store.Commit(legacyDoc, rev)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncExtBridge(committed); err != nil {
		t.Fatal(err)
	}

	// Read-path state must truthfully reflect normalized effective settings.
	eb := svc.extBridgeState(committed)
	if eb["overrideOfficial"] != false || eb["overrideQuickActions"] != true || eb["injectModels"] != true || eb["injectedModelCount"] != 1 {
		t.Fatalf("expected legacy overrideOfficial/injectModels normalized in state, got %#v", eb)
	}

	// Saving an unrelated Tab 2 option (hideOfficialModels) must clean legacy flags on disk.
	code, res := v12Request(t, svc, http.MethodPost, "/api/ext-bridge", core.Document{
		"revision":           rev,
		"hideOfficialModels": true,
	})
	if code != 200 {
		t.Fatalf("save hideOfficialModels = %d: %#v", code, res)
	}
	afterDoc, _, err := svc.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	afterCfg := core.ReadExtBridgeSettings(afterDoc)
	if afterCfg.OverrideOfficial || !afterCfg.OverrideQuickActions || !afterCfg.InjectModels || !afterCfg.HideOfficialModels {
		t.Fatalf("expected disk config cleaned after Tab 2 save, got %+v", afterCfg)
	}
}
