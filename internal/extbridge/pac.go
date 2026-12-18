package extbridge

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// SystemProxyChain describes an existing OS manual proxy (e.g. Clash / Mihomo /
// v2rayN system proxy) that kcp-extbridge.pac should chain for non-target hosts
// so enabling one-click PAC takeover never breaks the user's existing proxy.
type SystemProxyChain struct {
	Active         bool     `json:"active"`
	HTTPProxy      string   `json:"httpProxy,omitempty"`
	HTTPSProxy     string   `json:"httpsProxy,omitempty"`
	SOCKSProxy     string   `json:"socksProxy,omitempty"`
	BypassPatterns []string `json:"bypassPatterns,omitempty"`
	Summary        string   `json:"summary,omitempty"`
}

// SystemProxyStatus reports live read-only OS automatic proxy (PAC) state.
type SystemProxyStatus struct {
	OwnService     bool                `json:"ownService,omitempty"` // May coexist with a sibling on another network service.
	Supported      bool                `json:"supported"`
	Active         bool                `json:"active"`
	ConfiguredURL  string              `json:"configuredUrl,omitempty"`
	ConflictPAC    bool                `json:"conflictPac,omitempty"`
	ConflictPACURL string              `json:"conflictPacUrl,omitempty"`
	SiblingOwner   *SiblingOwnerStatus `json:"siblingOwner,omitempty"`
	ChainedProxy   string              `json:"chainedProxy,omitempty"`
	Services       []string            `json:"services,omitempty"`
	CheckError     string              `json:"checkError,omitempty"`
}

// TakeoverResult summarizes a one-click takeover or restore operation.
type TakeoverResult struct {
	OK               bool              `json:"ok"`
	CertInstalled    bool              `json:"certInstalled"`
	CertTrusted      bool              `json:"certTrusted"`
	SystemProxy      SystemProxyStatus `json:"systemProxy"`
	Warning          string            `json:"warning,omitempty"`
	CombinedPrompted bool              `json:"combinedPrompted,omitempty"`
}

// IsOurPACURL reports whether raw points to the default KimiCode+ profile's
// loopback PAC endpoint, never matching sibling apps such as KimiWork +.
func IsOurPACURL(raw string, expectedPort int) bool {
	return IsOurPACURLWithProfile(KimiCodeProfile(), raw, expectedPort)
}

// IsOurPACURLWithProfile reports whether raw points to profile's loopback PAC
// endpoint (canonical or legacy), never matching sibling apps.
func IsOurPACURLWithProfile(profile Profile, raw string, expectedPort int) bool {
	cls := ClassifyPACURLWithProfile(profile, raw, expectedPort, nil)
	if cls.Kind != PACOwnerSelf {
		return false
	}
	return expectedPort <= 0 || cls.MatchesOwnPort
}

// PACScript generates a Proxy Auto-Config script that routes only TargetHost
// through the local relay with graceful DIRECT fallback when stopped.
func PACScript(port int, enabled bool) string {
	return PACScriptWithChain(port, enabled, SystemProxyChain{})
}

// PACScriptWithChain generates a Proxy Auto-Config script that routes only
// TargetHost through the local relay while preserving any active OS manual
// proxy (and its bypass rules) for all other domains.
func PACScriptWithChain(port int, enabled bool, chain SystemProxyChain) string {
	chain = sanitizeChain(chain, port)
	fallback := buildChainPACBody(chain)
	if !enabled || port < 1024 || port > 65535 {
		return "function FindProxyForURL(url, host) {\n" + fallback + "}\n"
	}
	var b strings.Builder
	b.WriteString("function FindProxyForURL(url, host) {\n")
	b.WriteString("  var h = (host || \"\").toLowerCase();\n")
	b.WriteString(fmt.Sprintf("  if (h === %q) {\n", TargetHost))
	b.WriteString(fmt.Sprintf("    return \"PROXY 127.0.0.1:%d; DIRECT\";\n", port))
	b.WriteString("  }\n")
	b.WriteString(fallback)
	b.WriteString("}\n")
	return b.String()
}

func buildChainPACBody(chain SystemProxyChain) string {
	if !chain.Active {
		return "  return \"DIRECT\";\n"
	}
	var b strings.Builder
	b.WriteString("  var lh = (host || \"\").toLowerCase();\n")
	b.WriteString("  if (isPlainHostName(lh) || lh === \"localhost\" || lh === \"127.0.0.1\" || lh === \"::1\" || lh === \"[::1]\") {\n")
	b.WriteString("    return \"DIRECT\";\n")
	b.WriteString("  }\n")
	for _, expr := range buildBypassExprs(chain.BypassPatterns) {
		b.WriteString("  if (" + expr + ") {\n")
		b.WriteString("    return \"DIRECT\";\n")
		b.WriteString("  }\n")
	}
	if chain.HTTPSProxy != "" && chain.HTTPSProxy != chain.HTTPProxy {
		b.WriteString("  var u = (url || \"\").toLowerCase();\n")
		b.WriteString("  if (u.indexOf(\"https:\") === 0 || u.indexOf(\"wss:\") === 0) {\n")
		b.WriteString(fmt.Sprintf("    return %s;\n", pacJSONString("PROXY "+chain.HTTPSProxy+"; DIRECT")))
		b.WriteString("  }\n")
	}
	switch {
	case chain.HTTPProxy != "":
		b.WriteString(fmt.Sprintf("  return %s;\n", pacJSONString("PROXY "+chain.HTTPProxy+"; DIRECT")))
	case chain.HTTPSProxy != "":
		b.WriteString(fmt.Sprintf("  return %s;\n", pacJSONString("PROXY "+chain.HTTPSProxy+"; DIRECT")))
	case chain.SOCKSProxy != "":
		b.WriteString(fmt.Sprintf("  return %s;\n", pacJSONString("SOCKS5 "+chain.SOCKSProxy+"; SOCKS "+chain.SOCKSProxy+"; DIRECT")))
	default:
		b.WriteString("  return \"DIRECT\";\n")
	}
	return b.String()
}

func pacJSONString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func buildBypassExprs(patterns []string) []string {
	if len(patterns) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(patterns))
	out := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" || p == "<local>" || p == "localhost" || p == "127.0.0.1" || p == "::1" {
			continue
		}
		if strings.ContainsAny(p, "\r\n\x00'\"\\;()") {
			continue
		}
		if strings.Contains(p, "/") {
			ip, ipNet, err := net.ParseCIDR(p)
			if err == nil && ip.To4() != nil {
				mask := net.IP(ipNet.Mask).To4()
				if mask != nil {
					expr := fmt.Sprintf("isInNet(lh, %s, %s)", pacJSONString(ipNet.IP.To4().String()), pacJSONString(mask.String()))
					if _, dup := seen[expr]; !dup {
						seen[expr] = struct{}{}
						out = append(out, expr)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(p, ".") {
			p = "*" + p
		}
		var expr string
		if strings.ContainsAny(p, "*?") {
			expr = fmt.Sprintf("shExpMatch(lh, %s)", pacJSONString(p))
		} else {
			expr = fmt.Sprintf("(lh === %s || shExpMatch(lh, %s))", pacJSONString(p), pacJSONString("*."+p))
		}
		if _, dup := seen[expr]; !dup {
			seen[expr] = struct{}{}
			out = append(out, expr)
		}
	}
	return out
}

func sanitizeChain(chain SystemProxyChain, selfPort int) SystemProxyChain {
	chain.HTTPProxy = cleanProxyHostPort(chain.HTTPProxy, selfPort)
	chain.HTTPSProxy = cleanProxyHostPort(chain.HTTPSProxy, selfPort)
	chain.SOCKSProxy = cleanProxyHostPort(chain.SOCKSProxy, selfPort)
	chain.Active = chain.HTTPProxy != "" || chain.HTTPSProxy != "" || chain.SOCKSProxy != ""
	if !chain.Active {
		chain.Summary = ""
		chain.BypassPatterns = nil
		return chain
	}
	switch {
	case chain.HTTPSProxy != "":
		chain.Summary = chain.HTTPSProxy
	case chain.HTTPProxy != "":
		chain.Summary = chain.HTTPProxy
	default:
		chain.Summary = "socks5://" + chain.SOCKSProxy
	}
	return chain
}

func cleanProxyHostPort(raw string, selfPort int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n;\"'\\") {
		return ""
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return ""
	}
	host = strings.TrimSpace(host)
	port, err := strconv.Atoi(portStr)
	if err != nil || host == "" || port < 1 || port > 65535 {
		return ""
	}
	if selfPort > 0 && port == selfPort && isLoopbackHost(host) {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" {
		return true
	}
	ip := net.ParseIP(lower)
	return ip != nil && ip.IsLoopback()
}

// ParseScutilSystemProxy parses `scutil --proxy` output into both the active
// PAC URL (if any) and the underlying manual HTTP/HTTPS/SOCKS proxy chain.
func ParseScutilSystemProxy(output string, selfPort int) (pacEnabled bool, pacURL string, chain SystemProxyChain) {
	vals := map[string]string{}
	var exceptions []string
	inExceptions := false
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if _, val, ok := strings.Cut(line, ":"); ok {
				if item := strings.TrimSpace(val); item != "" {
					exceptions = append(exceptions, item)
				}
			}
			continue
		}
		if strings.HasPrefix(line, "ExceptionsList") && strings.Contains(line, "{") {
			inExceptions = true
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		vals[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}

	pacEnabled = vals["ProxyAutoConfigEnable"] == "1"
	pacURL = strings.TrimSpace(vals["ProxyAutoConfigURLString"])

	if vals["HTTPEnable"] == "1" && vals["HTTPProxy"] != "" && vals["HTTPPort"] != "" {
		chain.HTTPProxy = net.JoinHostPort(vals["HTTPProxy"], vals["HTTPPort"])
	}
	if vals["HTTPSEnable"] == "1" && vals["HTTPSProxy"] != "" && vals["HTTPSPort"] != "" {
		chain.HTTPSProxy = net.JoinHostPort(vals["HTTPSProxy"], vals["HTTPSPort"])
	}
	if vals["SOCKSEnable"] == "1" && vals["SOCKSProxy"] != "" && vals["SOCKSPort"] != "" {
		chain.SOCKSProxy = net.JoinHostPort(vals["SOCKSProxy"], vals["SOCKSPort"])
	}
	chain.BypassPatterns = exceptions
	chain = sanitizeChain(chain, selfPort)
	return pacEnabled, pacURL, chain
}

// ParseWindowsSystemProxy parses Windows Internet Settings registry values
// (`ProxyEnable`, `ProxyServer`, `ProxyOverride`) into a SystemProxyChain.
func ParseWindowsSystemProxy(proxyEnable uint64, proxyServer, proxyOverride string, selfPort int) SystemProxyChain {
	if proxyEnable != 1 || strings.TrimSpace(proxyServer) == "" {
		return SystemProxyChain{}
	}
	var chain SystemProxyChain
	raw := strings.TrimSpace(proxyServer)
	if !strings.Contains(raw, "=") {
		hp := normalizeWinHostPort(raw)
		chain.HTTPProxy = hp
		chain.HTTPSProxy = hp
	} else {
		for _, part := range strings.Split(raw, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			scheme, addr, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			hp := normalizeWinHostPort(addr)
			if hp == "" {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(scheme)) {
			case "http":
				chain.HTTPProxy = hp
			case "https":
				chain.HTTPSProxy = hp
			case "socks", "socks5":
				chain.SOCKSProxy = hp
			}
		}
	}
	if strings.TrimSpace(proxyOverride) != "" {
		for _, item := range strings.Split(proxyOverride, ";") {
			if t := strings.TrimSpace(item); t != "" {
				chain.BypassPatterns = append(chain.BypassPatterns, t)
			}
		}
	}
	return sanitizeChain(chain, selfPort)
}

func normalizeWinHostPort(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
			trimmed = u.Host
		}
	}
	if _, _, err := net.SplitHostPort(trimmed); err == nil {
		return trimmed
	}
	return ""
}
