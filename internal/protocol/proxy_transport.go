package protocol

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ProxyPolicySystem = "system"
	ProxyPolicyDirect = "direct"
	ProxyPolicyProxy  = "proxy"

	maxCachedProxyTransports = 64
	socks5HandshakeTimeout   = 15 * time.Second
)

var (
	ErrInvalidProxyURL    = errors.New("invalid_proxy_url")
	ErrInvalidProxyPolicy = errors.New("invalid_proxy_policy")
)

func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

var defaultBackendTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 128
	transport.MaxIdleConnsPerHost = 32
	transport.IdleConnTimeout = 90 * time.Second
	return transport
}()

type proxyTransportKey struct {
	base      *http.Transport
	effective string
	proxyURL  string
	envActive bool
}

var (
	proxyTransportMu    sync.RWMutex
	proxyTransportCache = make(map[proxyTransportKey]*http.Transport)
)

func isLoopbackHost(host string) bool {
	trimmed := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if trimmed == "localhost" || strings.HasSuffix(trimmed, ".localhost") {
		return true
	}
	address, err := netip.ParseAddr(trimmed)
	return err == nil && address.Unmap().IsLoopback()
}

func isLoopbackProxyTarget(baseURL string) bool {
	if IsLoopbackBaseURL(baseURL) {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	return err == nil && isLoopbackHost(parsed.Hostname())
}

func validateProxyPolicy(policy string) (string, error) {
	trimmed := strings.TrimSpace(policy)
	switch trimmed {
	case "", ProxyPolicySystem, ProxyPolicyDirect, ProxyPolicyProxy:
		return trimmed, nil
	default:
		return "", ErrInvalidProxyPolicy
	}
}

func parseProxyURL(raw string) (*url.URL, error) {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return nil, ErrInvalidProxyURL
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 || strings.Contains(trimmed, "#") {
		return nil, ErrInvalidProxyURL
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, ErrInvalidProxyURL
	}
	switch parsed.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, ErrInvalidProxyURL
	}
	if parsed.Opaque != "" || parsed.RawQuery != "" || parsed.ForceQuery {
		return nil, ErrInvalidProxyURL
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, ErrInvalidProxyURL
	}
	if parsed.Host == "" || strings.HasSuffix(parsed.Host, ":") {
		return nil, ErrInvalidProxyURL
	}
	host := parsed.Hostname()
	if host == "" || host == "." {
		return nil, ErrInvalidProxyURL
	}
	if net.ParseIP(host) == nil && (strings.ContainsAny(host, " \t\r\n/\\?#@%[]") || strings.Contains(host, "..")) {
		return nil, ErrInvalidProxyURL
	}
	if portText := parsed.Port(); portText != "" {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			return nil, ErrInvalidProxyURL
		}
	}
	if parsed.Path == "/" {
		parsed.Path = ""
		parsed.RawPath = ""
	}
	return parsed, nil
}

func hasEnvProxy() bool {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

// HTTPClientForProxy returns an *http.Client routed according to policy and
// proxyURL, caching underlying *http.Transport instances by (baseTransport,
// effectivePolicy, proxyURL) to avoid connection pool leaks.
//
// Anti-loopback rule: loopback targets (e.g. Ollama / LM Studio) ALWAYS bypass
// proxies and connect directly regardless of policy or proxyURL.
func HTTPClientForProxy(baseURL, policy, proxyURL string, baseTransport *http.Transport) (*http.Client, error) {
	normPolicy, err := validateProxyPolicy(policy)
	if err != nil {
		return nil, err
	}
	if isLoopbackProxyTarget(baseURL) {
		tr := cachedProxyTransport(baseTransport, ProxyPolicyDirect, "", false, nil)
		return &http.Client{Transport: tr, CheckRedirect: refuseRedirect}, nil
	}

	effective := normPolicy
	if effective == "" {
		effective = ProxyPolicySystem
	}
	trimmedURL := strings.TrimSpace(proxyURL)

	switch effective {
	case ProxyPolicyDirect:
		tr := cachedProxyTransport(baseTransport, ProxyPolicyDirect, "", false, nil)
		return &http.Client{Transport: tr, CheckRedirect: refuseRedirect}, nil

	case ProxyPolicyProxy:
		if trimmedURL == "" {
			effective = ProxyPolicySystem
		} else {
			parsed, err := parseProxyURL(trimmedURL)
			if err != nil {
				return nil, err
			}
			tr := cachedProxyTransport(baseTransport, ProxyPolicyProxy, parsed.String(), false, parsed)
			return &http.Client{Transport: tr, CheckRedirect: refuseRedirect}, nil
		}
	}

	// ProxyPolicySystem (default)
	if trimmedURL == "" {
		if baseTransport == nil {
			return &http.Client{Transport: defaultBackendTransport, CheckRedirect: refuseRedirect}, nil
		}
		tr := cachedProxyTransport(baseTransport, ProxyPolicySystem, "", false, nil)
		return &http.Client{Transport: tr, CheckRedirect: refuseRedirect}, nil
	}
	parsed, err := parseProxyURL(trimmedURL)
	if err != nil {
		return nil, err
	}
	envActive := false
	if parsed.Scheme == "socks5" || parsed.Scheme == "socks5h" {
		envActive = hasEnvProxy()
	}
	tr := cachedProxyTransport(baseTransport, ProxyPolicySystem, parsed.String(), envActive, parsed)
	return &http.Client{Transport: tr, CheckRedirect: refuseRedirect}, nil
}

func cachedProxyTransport(base *http.Transport, effective, canonicalURL string, envActive bool, parsed *url.URL) *http.Transport {
	key := proxyTransportKey{
		base:      base,
		effective: effective,
		proxyURL:  canonicalURL,
		envActive: envActive,
	}
	proxyTransportMu.RLock()
	if existing, ok := proxyTransportCache[key]; ok {
		proxyTransportMu.RUnlock()
		return existing
	}
	proxyTransportMu.RUnlock()

	tr := buildProxyTransport(base, effective, envActive, parsed)

	proxyTransportMu.Lock()
	defer proxyTransportMu.Unlock()
	if existing, ok := proxyTransportCache[key]; ok {
		return existing
	}
	if len(proxyTransportCache) >= maxCachedProxyTransports {
		clear(proxyTransportCache)
	}
	proxyTransportCache[key] = tr
	return tr
}

func buildProxyTransport(base *http.Transport, effective string, envActive bool, parsed *url.URL) *http.Transport {
	var tr *http.Transport
	if base != nil {
		tr = base.Clone()
	} else {
		tr = defaultBackendTransport.Clone()
	}
	baseDial := tr.DialContext
	if baseDial == nil {
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		baseDial = dialer.DialContext
	}

	switch effective {
	case ProxyPolicyDirect:
		tr.Proxy = nil
		return tr

	case ProxyPolicyProxy:
		if parsed == nil {
			tr.Proxy = http.ProxyFromEnvironment
			return tr
		}
		proxyCopy := *parsed
		switch proxyCopy.Scheme {
		case "http", "https":
			tr.Proxy = func(req *http.Request) (*url.URL, error) {
				if req != nil && req.URL != nil && isLoopbackHost(req.URL.Hostname()) {
					return nil, nil
				}
				return &proxyCopy, nil
			}
		case "socks5", "socks5h":
			tr.Proxy = nil
			tr.DialContext = newSOCKS5Dialer(&proxyCopy, baseDial)
		}
		return tr

	default: // ProxyPolicySystem
		if parsed == nil {
			tr.Proxy = http.ProxyFromEnvironment
			return tr
		}
		proxyCopy := *parsed
		switch proxyCopy.Scheme {
		case "http", "https":
			tr.Proxy = func(req *http.Request) (*url.URL, error) {
				if req != nil && req.URL != nil && isLoopbackHost(req.URL.Hostname()) {
					return nil, nil
				}
				if envProxy, err := http.ProxyFromEnvironment(req); envProxy != nil || err != nil {
					return envProxy, err
				}
				return &proxyCopy, nil
			}
		case "socks5", "socks5h":
			if envActive {
				tr.Proxy = http.ProxyFromEnvironment
			} else {
				tr.Proxy = nil
				tr.DialContext = newSOCKS5Dialer(&proxyCopy, baseDial)
			}
		}
		return tr
	}
}

func newSOCKS5Dialer(proxyURL *url.URL, baseDial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	proxyHost := proxyURL.Hostname()
	proxyPort := proxyURL.Port()
	if proxyPort == "" {
		proxyPort = "1080"
	}
	proxyAddr := net.JoinHostPort(proxyHost, proxyPort)
	var user *url.Userinfo
	if proxyURL.User != nil {
		u := *proxyURL.User
		user = &u
	}

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		targetHost, targetPortText, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if isLoopbackHost(targetHost) {
			return baseDial(ctx, network, addr)
		}
		if !strings.HasPrefix(network, "tcp") {
			return nil, fmt.Errorf("socks5: unsupported network %q", network)
		}
		portNum, err := strconv.Atoi(targetPortText)
		if err != nil || portNum < 1 || portNum > 65535 {
			return nil, fmt.Errorf("socks5: invalid target port %q", targetPortText)
		}
		conn, err := baseDial(ctx, "tcp", proxyAddr)
		if err != nil {
			return nil, err
		}

		deadline := time.Now().Add(socks5HandshakeTimeout)
		if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
			deadline = ctxDeadline
		}
		_ = conn.SetDeadline(deadline)
		stopCancel := context.AfterFunc(ctx, func() {
			_ = conn.SetDeadline(time.Now())
		})

		err = socks5Handshake(conn, user, targetHost, uint16(portNum))
		stopCancel()
		if err != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if ctx.Err() != nil {
			_ = conn.Close()
			return nil, ctx.Err()
		}
		_ = conn.SetDeadline(time.Time{})
		return conn, nil
	}
}

func socks5Handshake(conn net.Conn, user *url.Userinfo, targetHost string, targetPort uint16) error {
	// RFC 1928 method negotiation.
	var greeting []byte
	if user != nil {
		greeting = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		greeting = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(greeting); err != nil {
		return err
	}
	var methodReply [2]byte
	if _, err := io.ReadFull(conn, methodReply[:]); err != nil {
		return err
	}
	if methodReply[0] != 0x05 {
		return errors.New("socks5: invalid protocol version")
	}
	switch methodReply[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		if user == nil {
			return errors.New("socks5: authentication required")
		}
		username := user.Username()
		password, _ := user.Password()
		if len(username) > 255 || len(password) > 255 {
			return errors.New("socks5: credentials too long")
		}
		authReq := make([]byte, 0, 3+len(username)+len(password))
		authReq = append(authReq, 0x01, byte(len(username)))
		authReq = append(authReq, username...)
		authReq = append(authReq, byte(len(password)))
		authReq = append(authReq, password...)
		if _, err := conn.Write(authReq); err != nil {
			return err
		}
		var authReply [2]byte
		if _, err := io.ReadFull(conn, authReply[:]); err != nil {
			return err
		}
		if authReply[0] != 0x01 || authReply[1] != 0x00 {
			return errors.New("socks5: authentication failed")
		}
	default:
		return fmt.Errorf("socks5: unsupported auth method 0x%02x", methodReply[1])
	}

	// RFC 1928 CONNECT request.
	req := make([]byte, 0, 7+len(targetHost))
	req = append(req, 0x05, 0x01, 0x00)
	if addr, err := netip.ParseAddr(targetHost); err == nil {
		addr = addr.Unmap()
		if addr.Is4() {
			ip4 := addr.As4()
			req = append(req, 0x01)
			req = append(req, ip4[:]...)
		} else {
			ip6 := addr.As16()
			req = append(req, 0x04)
			req = append(req, ip6[:]...)
		}
	} else {
		if len(targetHost) == 0 || len(targetHost) > 255 {
			return errors.New("socks5: invalid target host")
		}
		req = append(req, 0x03, byte(len(targetHost)))
		req = append(req, targetHost...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], targetPort)
	req = append(req, portBuf[:]...)
	if _, err := conn.Write(req); err != nil {
		return err
	}

	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return err
	}
	if head[0] != 0x05 {
		return errors.New("socks5: invalid reply version")
	}
	if head[1] != 0x00 {
		return fmt.Errorf("socks5: connect failed with status 0x%02x", head[1])
	}
	switch head[3] {
	case 0x01:
		var discard [6]byte
		_, err := io.ReadFull(conn, discard[:])
		return err
	case 0x04:
		var discard [18]byte
		_, err := io.ReadFull(conn, discard[:])
		return err
	case 0x03:
		var length [1]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil {
			return err
		}
		discard := make([]byte, int(length[0])+2)
		_, err := io.ReadFull(conn, discard)
		return err
	default:
		return fmt.Errorf("socks5: unsupported reply address type 0x%02x", head[3])
	}
}
