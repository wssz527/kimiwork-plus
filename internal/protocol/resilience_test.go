package protocol

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// startTestConnectProxy accepts HTTP CONNECT requests and tunnels them to
// backendAddr regardless of the requested host:port, recording every target
// requested so tests can prove traffic traversed the proxy without touching the
// public internet.
func startTestConnectProxy(t *testing.T, backendAddr string) (proxyURL string, hits *atomic.Int32, lastTarget *atomic.Value) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hits = &atomic.Int32{}
	lastTarget = &atomic.Value{}
	var wg sync.WaitGroup
	var connMu sync.Mutex
	activeConns := make(map[net.Conn]struct{})
	trackConn := func(c net.Conn) {
		connMu.Lock()
		activeConns[c] = struct{}{}
		connMu.Unlock()
	}
	untrackConn := func(c net.Conn) {
		connMu.Lock()
		delete(activeConns, c)
		connMu.Unlock()
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if r.Method != http.MethodConnect {
				lastTarget.Store(r.URL.String())
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			lastTarget.Store(r.Host)
			upstreamConn, err := net.DialTimeout("tcp", backendAddr, 2*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				_ = upstreamConn.Close()
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			clientConn, _, err := hijacker.Hijack()
			if err != nil {
				_ = upstreamConn.Close()
				return
			}
			trackConn(clientConn)
			trackConn(upstreamConn)
			_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			wg.Add(2)
			go func() {
				defer wg.Done()
				defer func() {
					_ = upstreamConn.Close()
					untrackConn(upstreamConn)
				}()
				_, _ = io.Copy(upstreamConn, clientConn)
				if tc, ok := upstreamConn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
			go func() {
				defer wg.Done()
				defer func() {
					_ = clientConn.Close()
					untrackConn(clientConn)
				}()
				_, _ = io.Copy(clientConn, upstreamConn)
				if tc, ok := clientConn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
		connMu.Lock()
		for c := range activeConns {
			_ = c.Close()
		}
		connMu.Unlock()
		wg.Wait()
	})
	return "http://" + ln.Addr().String(), hits, lastTarget
}

// startTestSOCKS5Proxy speaks RFC 1928 (and optional RFC 1929 username/password
// auth) and tunnels CONNECT requests to backendAddr.
func startTestSOCKS5Proxy(t *testing.T, backendAddr, wantUser, wantPass string) (addr string, hits *atomic.Int32, lastTarget *atomic.Value) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hits = &atomic.Int32{}
	lastTarget = &atomic.Value{}
	var wg sync.WaitGroup
	var connMu sync.Mutex
	activeConns := make(map[net.Conn]struct{})
	trackConn := func(c net.Conn) {
		connMu.Lock()
		activeConns[c] = struct{}{}
		connMu.Unlock()
	}
	untrackConn := func(c net.Conn) {
		connMu.Lock()
		delete(activeConns, c)
		connMu.Unlock()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			trackConn(conn)
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() {
					_ = c.Close()
					untrackConn(c)
				}()
				br := bufio.NewReader(c)
				head := make([]byte, 2)
				if _, err := io.ReadFull(br, head); err != nil || head[0] != 0x05 {
					return
				}
				methods := make([]byte, int(head[1]))
				if _, err := io.ReadFull(br, methods); err != nil {
					return
				}
				if wantUser != "" {
					hasUserPass := false
					for _, m := range methods {
						if m == 0x02 {
							hasUserPass = true
						}
					}
					if !hasUserPass {
						_, _ = c.Write([]byte{0x05, 0xff})
						return
					}
					_, _ = c.Write([]byte{0x05, 0x02})
					var verLen [2]byte
					if _, err := io.ReadFull(br, verLen[:]); err != nil || verLen[0] != 0x01 {
						return
					}
					u := make([]byte, int(verLen[1]))
					if _, err := io.ReadFull(br, u); err != nil {
						return
					}
					pLen, err := br.ReadByte()
					if err != nil {
						return
					}
					p := make([]byte, int(pLen))
					if _, err := io.ReadFull(br, p); err != nil {
						return
					}
					if string(u) != wantUser || string(p) != wantPass {
						_, _ = c.Write([]byte{0x01, 0x01})
						return
					}
					_, _ = c.Write([]byte{0x01, 0x00})
				} else {
					_, _ = c.Write([]byte{0x05, 0x00})
				}

				var reqHead [4]byte
				if _, err := io.ReadFull(br, reqHead[:]); err != nil || reqHead[0] != 0x05 || reqHead[1] != 0x01 {
					return
				}
				var host string
				switch reqHead[3] {
				case 0x01:
					var ip [4]byte
					if _, err := io.ReadFull(br, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				case 0x03:
					l, err := br.ReadByte()
					if err != nil {
						return
					}
					buf := make([]byte, int(l))
					if _, err := io.ReadFull(br, buf); err != nil {
						return
					}
					host = string(buf)
				case 0x04:
					var ip [16]byte
					if _, err := io.ReadFull(br, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				default:
					return
				}
				var portBuf [2]byte
				if _, err := io.ReadFull(br, portBuf[:]); err != nil {
					return
				}
				port := binary.BigEndian.Uint16(portBuf[:])
				hits.Add(1)
				lastTarget.Store(fmt.Sprintf("%s:%d", host, port))

				upstream, err := net.DialTimeout("tcp", backendAddr, 2*time.Second)
				if err != nil {
					_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				trackConn(upstream)
				defer func() {
					_ = upstream.Close()
					untrackConn(upstream)
				}()
				_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})

				done := make(chan struct{})
				go func() {
					defer close(done)
					_, _ = io.Copy(upstream, br)
					if tc, ok := upstream.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					}
				}()
				_, _ = io.Copy(c, upstream)
				<-done
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		connMu.Lock()
		for c := range activeConns {
			_ = c.Close()
		}
		connMu.Unlock()
		wg.Wait()
	})
	return ln.Addr().String(), hits, lastTarget
}

func TestHTTPClientForProxyLoopbackHardRuleAndCaching(t *testing.T) {
	// Loopback targets MUST ALWAYS bypass proxy, even when policy=="proxy".
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"local-ok"}}]}`))
	}))
	defer target.Close()

	var proxyHits atomic.Int32
	fakeProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer fakeProxy.Close()

	for _, loopbackURL := range []string{target.URL, "http://localhost:11434/v1", "http://[::1]:1234/v1", "http://LOCALHOST./v1"} {
		client, err := HTTPClientForProxy(loopbackURL, ProxyPolicyProxy, fakeProxy.URL, nil)
		if err != nil {
			t.Fatalf("loopback %q: %v", loopbackURL, err)
		}
		tr := client.Transport.(*http.Transport)
		if tr.Proxy != nil {
			t.Fatalf("loopback %q unexpectedly configured Proxy != nil", loopbackURL)
		}
	}

	// Verify real HTTPBackend request and Probe against loopback NEVER hit proxy.
	connID := "ollama"
	model := Model{ID: "llama3", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
	backend, err := NewBackend([]Endpoint{{
		ID:             connID,
		BaseURL:        target.URL,
		OptionalAPIKey: true,
		ProxyPolicy:    ProxyPolicyProxy,
		ProxyURL:       fakeProxy.URL,
	}}, []Model{model})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	resp, err := backend.Request(context.Background(), ProtocolChat, []byte(`{"model":"llama3","messages":[]}`), RequestOptions{
		ConnectionID: &connID,
		Model:        &model,
	})
	if err != nil || resp.Status != http.StatusOK {
		t.Fatalf("loopback backend request failed: resp=%+v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	probeRes := Probe(context.Background(), ProbeRequest{
		BaseURL:        target.URL,
		OptionalAPIKey: true,
		Model:          "llama3",
		Protocol:       ProtocolChat,
		ProxyPolicy:    ProxyPolicyProxy,
		ProxyURL:       fakeProxy.URL,
	})
	if !probeRes.OK {
		t.Fatalf("loopback probe failed: %+v", probeRes)
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("loopback traffic hit proxy %d times (must be 0)", proxyHits.Load())
	}
	if targetHits.Load() < 2 {
		t.Fatalf("expected direct loopback hits, got %d", targetHits.Load())
	}

	// Transport caching: identical (policy, proxyURL) reuses the exact same *http.Transport.
	c1, err := HTTPClientForProxy("https://api.openai.com/v1", ProxyPolicyProxy, fakeProxy.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := HTTPClientForProxy("https://api.anthropic.com/v1", ProxyPolicyProxy, fakeProxy.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c1.Transport != c2.Transport {
		t.Fatal("expected cached *http.Transport reuse for identical (policy, proxyURL)")
	}
	cDirect, err := HTTPClientForProxy("https://api.openai.com/v1", ProxyPolicyDirect, fakeProxy.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cDirect.Transport == c1.Transport || cDirect.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("direct policy must use distinct direct transport with Proxy == nil")
	}

	// Validation errors.
	if _, err := HTTPClientForProxy("https://api.openai.com/v1", "invalid_policy", "", nil); !errors.Is(err, ErrInvalidProxyPolicy) {
		t.Fatalf("want ErrInvalidProxyPolicy, got %v", err)
	}
	if _, err := HTTPClientForProxy("https://api.openai.com/v1", ProxyPolicyProxy, "ftp://bad:21", nil); !errors.Is(err, ErrInvalidProxyURL) {
		t.Fatalf("want ErrInvalidProxyURL, got %v", err)
	}
	badProbe := Probe(context.Background(), ProbeRequest{
		BaseURL:     "https://api.openai.com/v1",
		APIKey:      "synthetic",
		ProxyPolicy: ProxyPolicyProxy,
		ProxyURL:    "ftp://bad:21",
	})
	if badProbe.OK || badProbe.Reason != "invalid_proxy_url" {
		t.Fatalf("expected invalid_proxy_url from Probe, got %+v", badProbe)
	}
}

func TestHTTPAndSOCKS5ProxyRoutingEndToEnd(t *testing.T) {
	// httptest.NewTLSServer issues a cert valid for "example.com", which is
	// non-loopback so proxy routing applies cleanly without external network.
	var upstreamHits atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"proxied-chat"}}]}`))
		case "/v1/messages":
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude","content":[{"type":"text","text":"proxied-anthropic"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer upstream.Close()

	tlsBase := upstream.Client().Transport.(*http.Transport).Clone()
	backendAddr := upstream.Listener.Addr().String()

	t.Run("http_connect_proxy_and_backend_split", func(t *testing.T) {
		proxyURL, proxyHits, lastTarget := startTestConnectProxy(t, backendAddr)

		// Chat + Anthropic routed through HTTP CONNECT proxy.
		proxiedConn := "proxied"
		anthropicWire := ProtocolAnthropic
		chatM := Model{ID: "proxied-chat", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &proxiedConn}
		anthM := Model{ID: "proxied-claude", Protocol: ProtocolChat, UpstreamProtocol: &anthropicWire, ContextWindow: 8192, ConnectionID: &proxiedConn}

		backend, err := NewBackend([]Endpoint{{
			ID:          proxiedConn,
			BaseURL:     "https://example.com/v1",
			APIKey:      "sk-test",
			ProxyPolicy: ProxyPolicyProxy,
			ProxyURL:    proxyURL,
		}}, []Model{chatM, anthM})
		if err != nil {
			t.Fatal(err)
		}
		backend.client = &http.Client{Transport: tlsBase, CheckRedirect: refuseRedirect}

		resp, err := backend.Request(context.Background(), ProtocolChat, []byte(`{"model":"proxied-chat","messages":[{"role":"user","content":"hi"}]}`), RequestOptions{
			ConnectionID: &proxiedConn,
			Model:        &chatM,
		})
		if err != nil || resp.Status != http.StatusOK {
			t.Fatalf("proxied chat failed: resp=%+v err=%v", resp, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(body), "proxied-chat") {
			t.Fatalf("unexpected body: %s", body)
		}

		resp2, err := backend.Request(context.Background(), ProtocolChat, []byte(`{"model":"proxied-claude","messages":[{"role":"user","content":"hi"}]}`), RequestOptions{
			ConnectionID: &proxiedConn,
			Model:        &anthM,
		})
		if err != nil || resp2.Status != http.StatusOK {
			t.Fatalf("proxied anthropic failed: resp=%+v err=%v", resp2, err)
		}
		body2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if !strings.Contains(string(body2), "proxied-anthropic") {
			t.Fatalf("unexpected anthropic body: %s", body2)
		}

		if proxyHits.Load() < 1 || lastTarget.Load() != "example.com:443" {
			t.Fatalf("expected CONNECT proxy hits to example.com:443, hits=%d target=%v", proxyHits.Load(), lastTarget.Load())
		}
	})

	t.Run("socks5_no_auth_and_user_pass_auth", func(t *testing.T) {
		noAuthAddr, noAuthHits, noAuthTarget := startTestSOCKS5Proxy(t, backendAddr, "", "")
		client, err := HTTPClientForProxy("https://example.com/v1", ProxyPolicyProxy, "socks5://"+noAuthAddr, tlsBase)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Get("https://example.com/v1/chat/completions")
		if err != nil {
			t.Fatalf("socks5 no-auth request failed: %v", err)
		}
		raw, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), "proxied-chat") {
			t.Fatalf("socks5 response: %d %s", res.StatusCode, raw)
		}
		if noAuthHits.Load() < 1 || noAuthTarget.Load() != "example.com:443" {
			t.Fatalf("socks5 proxy not hit: hits=%d target=%v", noAuthHits.Load(), noAuthTarget.Load())
		}

		// SOCKS5h with RFC 1929 username/password authentication.
		authAddr, authHits, _ := startTestSOCKS5Proxy(t, backendAddr, "alice", "s3cr3t")
		authClient, err := HTTPClientForProxy("https://example.com/v1", ProxyPolicyProxy, "socks5h://alice:s3cr3t@"+authAddr, tlsBase)
		if err != nil {
			t.Fatal(err)
		}
		res, err = authClient.Get("https://example.com/v1/chat/completions")
		if err != nil {
			t.Fatalf("socks5h auth request failed: %v", err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || authHits.Load() < 1 {
			t.Fatalf("socks5h auth response=%d hits=%d", res.StatusCode, authHits.Load())
		}

		// Wrong SOCKS5 credentials must fail cleanly.
		badAuthClient, err := HTTPClientForProxy("https://example.com/v1", ProxyPolicyProxy, "socks5h://alice:wrong@"+authAddr, tlsBase)
		if err != nil {
			t.Fatal(err)
		}
		if badRes, err := badAuthClient.Get("https://example.com/v1/chat/completions"); err == nil {
			_ = badRes.Body.Close()
			t.Fatal("expected SOCKS5 auth failure with wrong password")
		}
	})

	t.Run("system_policy_falls_back_to_detected_proxy_when_env_unset", func(t *testing.T) {
		for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
			t.Setenv(k, "")
		}
		socksAddr, socksHits, _ := startTestSOCKS5Proxy(t, backendAddr, "", "")
		client, err := HTTPClientForProxy("https://example.com/v1", ProxyPolicySystem, "socks5://"+socksAddr, tlsBase)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Get("https://example.com/v1/chat/completions")
		if err != nil {
			t.Fatalf("system fallback socks5 failed: %v", err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || socksHits.Load() < 1 {
			t.Fatalf("system fallback response=%d hits=%d", res.StatusCode, socksHits.Load())
		}
	})
}

func startResilienceGateway(t *testing.T, endpoints []Endpoint, models []Model, cfgMut func(*Config)) (*Gateway, string) {
	t.Helper()
	backend, err := NewBackend(endpoints, models)
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	cfg := Config{
		Backend:        backend,
		Key:            "resilience-test-key",
		RecordRequests: true,
	}
	if cfgMut != nil {
		cfgMut(&cfg)
	}
	gw, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	srv, baseURL, err := gw.Listen(0)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return gw, baseURL
}

func postGateway(t *testing.T, baseURL string, payload map[string]any) (*http.Response, string) {
	t.Helper()
	body, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer resilience-test-key")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, string(raw)
}

func TestResilienceTransientRetryBackoffAndRecovery(t *testing.T) {
	// Default (Resilience disabled): 429 on single candidate is NOT retried.
	t.Run("disabled_keeps_legacy_no_429_retry", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
		}))
		defer up.Close()
		connID := "primary"
		model := Model{ID: "kimi-r", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
		_, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, nil)

		resp, _ := postGateway(t, baseURL, map[string]any{"model": "kimi-r", "messages": []any{}})
		if resp.StatusCode != http.StatusTooManyRequests || calls.Load() != 1 {
			t.Fatalf("status=%d calls=%d, want 429 and 1 call", resp.StatusCode, calls.Load())
		}
	})

	// Enabled: retries 429 (with Retry-After) then 503, succeeds on 3rd attempt.
	t.Run("recovers_after_two_transient_errors_and_honors_retry_after", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch calls.Add(1) {
			case 1:
				w.Header().Set("Retry-After", "4")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
			case 2:
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"overloaded"}}`))
			default:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"recovered-ok"}}]}`))
			}
		}))
		defer up.Close()

		var backoffMu sync.Mutex
		type backoffCall struct {
			attempt    int
			retryAfter time.Duration
		}
		var backoffCalls []backoffCall
		alerts := make(chan GatewayAlert, 4)

		connID := "primary"
		model := Model{ID: "kimi-r", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
		gw, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
			cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: true, NotifyErrors: true}
			cfg.RetryBackoff = func(attempt int, retryAfter time.Duration) time.Duration {
				backoffMu.Lock()
				backoffCalls = append(backoffCalls, backoffCall{attempt: attempt, retryAfter: retryAfter})
				backoffMu.Unlock()
				return time.Millisecond
			}
			cfg.OnAlert = func(alert GatewayAlert) {
				alerts <- alert
			}
		})

		resp, body := postGateway(t, baseURL, map[string]any{"model": "kimi-r", "messages": []any{}})
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "recovered-ok") {
			t.Fatalf("status=%d body=%s", resp.StatusCode, body)
		}
		if calls.Load() != 3 {
			t.Fatalf("calls=%d, want 3", calls.Load())
		}
		backoffMu.Lock()
		gotBackoffs := append([]backoffCall(nil), backoffCalls...)
		backoffMu.Unlock()
		if len(gotBackoffs) != 2 || gotBackoffs[0].attempt != 1 || gotBackoffs[0].retryAfter != 4*time.Second ||
			gotBackoffs[1].attempt != 2 || gotBackoffs[1].retryAfter != 0 {
			t.Fatalf("unexpected backoff calls: %+v", gotBackoffs)
		}
		record := gw.Metrics().Recent[0]
		if record.Attempts != 3 || !record.Recovered {
			t.Fatalf("expected attempts=3 recovered=true, got %+v", record)
		}
		select {
		case alert := <-alerts:
			if !alert.Recovered || alert.Model != "kimi-r" || alert.ConnectionID != "primary" {
				t.Fatalf("unexpected recovery alert: %+v", alert)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for recovery alert")
		}
	})

	// Never retries 400 / 401 / 402 / 403 / 404.
	t.Run("never_retries_non_retryable_4xx", func(t *testing.T) {
		for _, status := range []int{400, 401, 402, 403, 404} {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"client error"}}`))
			}))
			connID := "primary"
			model := Model{ID: "kimi-r", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
			_, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
				cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: true}
				cfg.RetryBackoff = func(int, time.Duration) time.Duration { return time.Millisecond }
			})
			resp, _ := postGateway(t, baseURL, map[string]any{"model": "kimi-r", "messages": []any{}})
			up.Close()
			if resp.StatusCode != status || calls.Load() != 1 {
				t.Fatalf("status=%d: got resp=%d calls=%d, want exactly 1 attempt", status, resp.StatusCode, calls.Load())
			}
		}
	})

	// Never retries after stream bytes have started flowing.
	t.Run("never_retries_mid_stream_disconnect", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"chunk-1\"}}]}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if h, ok := w.(http.Hijacker); ok {
				if conn, _, err := h.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		}))
		defer up.Close()
		connID := "primary"
		model := Model{ID: "kimi-r", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
		_, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
			cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: true}
			cfg.RetryBackoff = func(int, time.Duration) time.Duration { return time.Millisecond }
		})
		resp, body := postGateway(t, baseURL, map[string]any{"model": "kimi-r", "stream": true, "messages": []any{}})
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "chunk-1") || calls.Load() != 1 {
			t.Fatalf("mid-stream retry occurred: status=%d calls=%d body=%q", resp.StatusCode, calls.Load(), body)
		}
	})

	// Exhausts max 2 retries (3 total calls) and surfaces upstream error + alert.
	t.Run("exhausts_at_two_retries_and_emits_alert", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(529)
			_, _ = w.Write([]byte(`{"error":{"message":"vendor overloaded"}}`))
		}))
		defer up.Close()
		alerts := make(chan GatewayAlert, 4)
		connID := "primary"
		model := Model{ID: "kimi-r", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
		_, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
			cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: true, NotifyErrors: true}
			cfg.RetryBackoff = func(int, time.Duration) time.Duration { return time.Millisecond }
			cfg.OnAlert = func(alert GatewayAlert) { alerts <- alert }
		})
		resp, body := postGateway(t, baseURL, map[string]any{"model": "kimi-r", "messages": []any{}})
		if resp.StatusCode != 529 || calls.Load() != 3 || !strings.Contains(body, "vendor overloaded") {
			t.Fatalf("status=%d calls=%d body=%s", resp.StatusCode, calls.Load(), body)
		}
		select {
		case alert := <-alerts:
			if alert.Recovered || alert.Code != "upstream_unavailable" || alert.HTTPStatus != 529 {
				t.Fatalf("unexpected alert: %+v", alert)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing final failure alert")
		}
	})

	// Recovers/retries pre-send dial failure cleanly.
	t.Run("retries_pre_send_connection_error", func(t *testing.T) {
		dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		deadURL := dead.URL
		dead.Close()

		var backoffCount atomic.Int32
		alerts := make(chan GatewayAlert, 4)
		connID := "dead"
		model := Model{ID: "kimi-r", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
		gw, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: deadURL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
			cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: true, NotifyErrors: true}
			cfg.RetryBackoff = func(int, time.Duration) time.Duration {
				backoffCount.Add(1)
				return time.Millisecond
			}
			cfg.OnAlert = func(alert GatewayAlert) { alerts <- alert }
		})
		resp, _ := postGateway(t, baseURL, map[string]any{"model": "kimi-r", "messages": []any{}})
		if resp.StatusCode != http.StatusServiceUnavailable || backoffCount.Load() != 2 || gw.Metrics().Recent[0].Attempts != 3 {
			t.Fatalf("status=%d backoffs=%d attempts=%d", resp.StatusCode, backoffCount.Load(), gw.Metrics().Recent[0].Attempts)
		}
		select {
		case alert := <-alerts:
			if alert.Code != "upstream_unavailable" || alert.Title != "服务商暂时不可用" {
				t.Fatalf("unexpected alert: %+v", alert)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing connection error alert")
		}
	})
}

func TestResilienceBackoffBudgetAndRetryAfterParsing(t *testing.T) {
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	if got := parseRetryAfter("5", now); got != 5*time.Second {
		t.Fatalf("integer Retry-After = %v", got)
	}
	if got := parseRetryAfter(now.Add(7*time.Second).Format(http.TimeFormat), now); got != 7*time.Second {
		t.Fatalf("HTTP-date Retry-After = %v", got)
	}
	if got := parseRetryAfter("invalid", now); got != 0 {
		t.Fatalf("invalid Retry-After = %v", got)
	}

	// Default schedule: 1s -> 3s.
	d1, ok := nextResilienceDelay(1, 0, resilienceMaxRetryBudget, nil)
	if !ok || d1 != time.Second {
		t.Fatalf("attempt 1 default = (%v, %v)", d1, ok)
	}
	d2, ok := nextResilienceDelay(2, 0, resilienceMaxRetryBudget-d1, nil)
	if !ok || d2 != 3*time.Second {
		t.Fatalf("attempt 2 default = (%v, %v)", d2, ok)
	}

	if _, ok := nextResilienceDelay(1, 60*time.Second, resilienceMaxRetryBudget, nil); ok {
		t.Fatal("must not retry earlier than Retry-After")
	}
	if parseRetryAfter("99999999999999", now) <= resilienceMaxRetryBudget {
		t.Fatal("Retry-After overflow")
	}
	if _, ok := nextResilienceDelay(2, 5*time.Second, 0, nil); ok {
		t.Fatal("expected budget exhaustion when remaining == 0")
	}
}

func TestClassifyUpstreamAlertAllCategories(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		err       error
		wantCode  string
		wantTitle string
	}{
		{"402_balance", 402, `{"error":{"message":"payment required"}}`, nil, "insufficient_balance", "服务商余额不足"},
		{"429_insufficient_quota", 429, `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}`, nil, "insufficient_balance", "服务商余额不足"},
		{"400_credit_low", 400, `{"error":{"message":"Your credit balance is too low"}}`, nil, "insufficient_balance", "服务商余额不足"},
		{"401_auth", 401, `{"error":{"message":"Invalid API key"}}`, nil, "auth_failed", "API Key 失效或无权限"},
		{"429_rate_limit", 429, `{"error":{"message":"Rate limit reached for RPM"}}`, nil, "rate_limited", "触发服务商限流"},
		{"400_vision", 400, `{"error":{"message":"This model does not support image_url inputs"}}`, nil, "vision_unsupported", "当前模型不支持图片输入"},
		{"400_multimodal", 400, `{"error":{"message":"multimodal input is not supported"}}`, nil, "vision_unsupported", "当前模型不支持图片输入"},
		{"400_context_length", 400, `{"error":{"code":"context_length_exceeded","message":"maximum context length is 128000 tokens"}}`, nil, "context_exceeded", "对话长度超出模型上限"},
		{"400_token_limit", 400, `{"error":{"message":"prompt exceeds token limit"}}`, nil, "context_exceeded", "对话长度超出模型上限"},
		{"400_tools", 400, `{"error":{"message":"tool_choice and function calling are unsupported"}}`, nil, "tools_unsupported", "当前模型不支持工具调用"},
		{"503_server", 503, `{"error":{"message":"service unavailable"}}`, nil, "upstream_unavailable", "服务商暂时不可用"},
		{"network_err", 0, "", errors.New("dial tcp: connection refused"), "upstream_unavailable", "服务商暂时不可用"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyUpstreamAlert(tc.status, []byte(tc.body), tc.err, "gpt-5", "openai")
			if got == nil {
				t.Fatal("expected non-nil alert")
			}
			if got.Code != tc.wantCode || got.Title != tc.wantTitle || got.Model != "gpt-5" || got.ConnectionID != "openai" || got.Message == "" || got.ActionHint == "" {
				t.Fatalf("got %+v, want code=%q title=%q", got, tc.wantCode, tc.wantTitle)
			}
		})
	}
	if got := ClassifyUpstreamAlert(200, []byte(`{"ok":true}`), nil, "gpt-5", "openai"); got != nil {
		t.Fatalf("200 should not alert: %+v", got)
	}
	if got := ClassifyUpstreamAlert(0, nil, context.Canceled, "gpt-5", "openai"); got != nil {
		t.Fatalf("context.Canceled should not alert: %+v", got)
	}
}

func TestGatewayOnAlertPreservesLargeErrorBodyAndIsNonBlocking(t *testing.T) {
	// Build an upstream 400 error body larger than the 16 KiB peek limit (32 KiB total)
	// and verify the downstream client receives EVERY SINGLE BYTE untouched.
	padding := strings.Repeat("Z", 32*1024)
	fullErrorBody := fmt.Sprintf(`{"error":{"code":"context_length_exceeded","message":"maximum context length exceeded","detail":"%s"}}`, padding)

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(fullErrorBody))
	}))
	defer up.Close()

	blockAlert := make(chan struct{})
	alertSeen := make(chan GatewayAlert, 1)
	connID := "openai"
	model := Model{ID: "gpt-big", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}

	_, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
		cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: false, NotifyErrors: true}
		cfg.OnAlert = func(alert GatewayAlert) {
			alertSeen <- alert
			<-blockAlert
			panic("callback panic must be recovered")
		}
	})
	defer close(blockAlert)

	resp, gotBody := postGateway(t, baseURL, map[string]any{"model": "gpt-big", "messages": []any{}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", resp.StatusCode)
	}
	if gotBody != fullErrorBody {
		t.Fatalf("downstream error body was truncated or corrupted: got %d bytes, want %d bytes", len(gotBody), len(fullErrorBody))
	}
	select {
	case alert := <-alertSeen:
		if alert.Code != "context_exceeded" || alert.Title != "对话长度超出模型上限" || alert.HTTPStatus != 400 {
			t.Fatalf("unexpected alert: %+v", alert)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnAlert")
	}

	// Verify NotifyErrors=false suppresses OnAlert.
	var suppressed atomic.Int32
	_, quietURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
		cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: false, NotifyErrors: false}
		cfg.OnAlert = func(GatewayAlert) { suppressed.Add(1) }
	})
	resp2, gotBody2 := postGateway(t, quietURL, map[string]any{"model": "gpt-big", "messages": []any{}})
	time.Sleep(30 * time.Millisecond)
	if resp2.StatusCode != http.StatusBadRequest || gotBody2 != fullErrorBody || suppressed.Load() != 0 {
		t.Fatalf("suppressed check failed: status=%d bodyLen=%d alerts=%d", resp2.StatusCode, len(gotBody2), suppressed.Load())
	}
}

func TestGatewayOnAlertPeekStallDoesNotDelayTheResponseHead(t *testing.T) {
	// An upstream error that emits a few bytes and then stalls without EOF must
	// not hold the forwarded status head hostage: classification runs after forwarding, so the client still receives the real status promptly, and the body
	// keeps streaming (peeked bytes included) once the upstream lets go.
	headReleased := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"context_length_exceeded","message":"partial`))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-headReleased
	}))
	defer up.Close()
	defer close(headReleased)

	alertSeen := make(chan GatewayAlert, 1)
	connID := "stall"
	model := Model{ID: "gpt-stall", Protocol: ProtocolChat, ContextWindow: 8192, ConnectionID: &connID}
	_, baseURL := startResilienceGateway(t, []Endpoint{{ID: connID, BaseURL: up.URL, APIKey: "sk-1"}}, []Model{model}, func(cfg *Config) {
		cfg.Resilience = ResiliencePolicy{Enabled: true, RetryTransient: false, NotifyErrors: true}
		cfg.OnAlert = func(alert GatewayAlert) { alertSeen <- alert }
	})

	client := &http.Client{Timeout: 4 * time.Second}
	requestBody, _ := json.Marshal(map[string]any{"model": "gpt-stall", "messages": []any{map[string]string{"role": "user", "content": "ok"}}})
	req, err := http.NewRequest(http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(requestBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer resilience-test-key")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("gateway request failed: %v", err)
	}
	// The status head must arrive within the client timeout, not after the
	// upstream finally releases the stalled body.
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", resp.StatusCode)
	}
	// The head is out; release the upstream so the forwarded body can finish.
	headReleased <- struct{}{}
	gotBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(gotBody), `"partial`) {
		t.Fatalf("forwarded body lost peeked bytes: %q", gotBody)
	}
	select {
	case <-alertSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnAlert after the peek timeout")
	}
}
