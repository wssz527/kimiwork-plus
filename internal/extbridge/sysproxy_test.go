package extbridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

func TestPACScriptWithChainAndSelfLoopGuard(t *testing.T) {
	// 1. No upstream proxy (direct / TUN mode).
	direct := PACScriptWithChain(28766, true, SystemProxyChain{})
	if !strings.Contains(direct, `"agent-gw.kimi.com"`) || !strings.Contains(direct, `PROXY 127.0.0.1:28766; DIRECT`) {
		t.Fatalf("missing target host route: %s", direct)
	}
	if strings.Contains(direct, "7890") {
		t.Fatalf("unexpected upstream proxy in direct PAC: %s", direct)
	}

	// 2. Clash system proxy with bypass list (CIDR, wildcard, domain, <local>).
	chained := PACScriptWithChain(28766, true, SystemProxyChain{
		Active:         true,
		HTTPProxy:      "127.0.0.1:7890",
		HTTPSProxy:     "127.0.0.1:7890",
		BypassPatterns: []string{"<local>", "localhost", "127.*", "192.168.0.0/16", "*.corp.local", "intranet.lan"},
	})
	for _, want := range []string{
		`PROXY 127.0.0.1:28766; DIRECT`,
		`PROXY 127.0.0.1:7890; DIRECT`,
		`isPlainHostName(lh)`,
		`shExpMatch(lh, "127.*")`,
		`isInNet(lh, "192.168.0.0", "255.255.0.0")`,
		`shExpMatch(lh, "*.corp.local")`,
		`lh === "intranet.lan"`,
	} {
		if !strings.Contains(chained, want) {
			t.Fatalf("expected %q in chained PAC:\n%s", want, chained)
		}
	}

	// 3. Separate HTTP / HTTPS proxies.
	split := PACScriptWithChain(28766, true, SystemProxyChain{
		Active:     true,
		HTTPProxy:  "127.0.0.1:7890",
		HTTPSProxy: "127.0.0.1:7891",
	})
	if !strings.Contains(split, `PROXY 127.0.0.1:7891; DIRECT`) || !strings.Contains(split, `PROXY 127.0.0.1:7890; DIRECT`) {
		t.Fatalf("expected split HTTP/HTTPS chain:\n%s", split)
	}

	// 4. SOCKS5-only upstream proxy.
	socks := PACScriptWithChain(28766, true, SystemProxyChain{
		Active:     true,
		SOCKSProxy: "127.0.0.1:1080",
	})
	if !strings.Contains(socks, `SOCKS5 127.0.0.1:1080; SOCKS 127.0.0.1:1080; DIRECT`) {
		t.Fatalf("expected SOCKS5 chain:\n%s", socks)
	}

	// 5. Loop protection: never chain back to our own extbridge port.
	selfLoop := PACScriptWithChain(28766, true, SystemProxyChain{
		Active:     true,
		HTTPProxy:  "127.0.0.1:28766",
		HTTPSProxy: "localhost:28766",
	})
	if strings.Count(selfLoop, "28766") != 1 {
		t.Fatalf("expected self port stripped from fallback chain:\n%s", selfLoop)
	}
}

func TestOSProxyParsers(t *testing.T) {
	scutilOut := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : 192.168.0.0/16
  }
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://127.0.0.1:28766/extbridge.pac
  SOCKSEnable : 1
  SOCKSPort : 7890
  SOCKSProxy : 127.0.0.1
}`
	pacEn, pacURL, chain := ParseScutilSystemProxy(scutilOut, 28766)
	if !pacEn || !IsOurPACURL(pacURL, 28766) {
		t.Fatalf("unexpected scutil PAC parse: enabled=%v url=%q", pacEn, pacURL)
	}
	if !chain.Active || chain.Summary != "127.0.0.1:7890" || len(chain.BypassPatterns) != 3 {
		t.Fatalf("unexpected scutil chain: %+v", chain)
	}

	winChain := ParseWindowsSystemProxy(1, "http=127.0.0.1:7897;https=127.0.0.1:7897;socks=127.0.0.1:7898", "localhost;127.*;10.*;<local>", 28766)
	if !winChain.Active || winChain.HTTPProxy != "127.0.0.1:7897" || winChain.SOCKSProxy != "127.0.0.1:7898" || len(winChain.BypassPatterns) != 4 {
		t.Fatalf("unexpected Windows chain: %+v", winChain)
	}
	winSingle := ParseWindowsSystemProxy(1, "127.0.0.1:7890", "", 28766)
	if !winSingle.Active || winSingle.Summary != "127.0.0.1:7890" {
		t.Fatalf("unexpected Windows single ProxyServer chain: %+v", winSingle)
	}
	if off := ParseWindowsSystemProxy(0, "127.0.0.1:7890", "", 28766); off.Active {
		t.Fatalf("disabled ProxyEnable should not produce active chain: %+v", off)
	}

	orderOut := `An asterisk (*) denotes that a network service is disabled.
(1) Ethernet
(Hardware Port: Ethernet, Device: en0)

(2) Quest 3
(Hardware Port: Quest 3, Device: en8)

(3) Thunderbolt Bridge
(Hardware Port: Thunderbolt Bridge, Device: bridge0)

(4) Wi-Fi
(Hardware Port: Wi-Fi, Device: en1)

(5) Tailscale
(Hardware Port: io.tailscale.ipn.macsys, Device: )

(*) Disabled LAN
(Hardware Port: USB 10/100/1000 LAN, Device: en5)
`
	svcs := ParseDarwinTargetServices(orderOut, "en0")
	if len(svcs) != 2 || svcs[0] != "Ethernet" || svcs[1] != "Wi-Fi" {
		t.Fatalf("expected [Ethernet Wi-Fi], got %v", svcs)
	}

	u, en := ParseDarwinAutoProxyOutput("URL: http://127.0.0.1:28766/extbridge.pac\nEnabled: Yes\n")
	if !en || u != "http://127.0.0.1:28766/extbridge.pac" {
		t.Fatalf("unexpected autoproxy output parse: url=%q en=%v", u, en)
	}
	uNull, enNull := ParseDarwinAutoProxyOutput("URL: (null)\nEnabled: No\n")
	if enNull || uNull != "" {
		t.Fatalf("expected empty null url, got url=%q en=%v", uNull, enNull)
	}
}

func TestOneClickTakeoverAndSilentLifecycle(t *testing.T) {
	port := pickFreePort(t)
	var (
		trusted       atomic.Bool
		pacActive     atomic.Bool
		conflictPAC   atomic.Bool
		combinedCalls atomic.Int32
		applyCalls    atomic.Int32
		restoreCalls  atomic.Int32
		uninstallCalls atomic.Int32
	)
	silent := true
	mgr := NewManager(Options{
		StateDir:       t.TempDir(),
		SilentSysProxy: &silent,
		VerifyTrust: func(context.Context, string, []byte, string) (bool, error) {
			return trusted.Load(), nil
		},
		DetectChain: func(context.Context, int) SystemProxyChain {
			return SystemProxyChain{
				Active:     true,
				HTTPProxy:  "127.0.0.1:7890",
				HTTPSProxy: "127.0.0.1:7890",
			}
		},
		InspectSysProxy: func(_ context.Context, p int) SystemProxyStatus {
			st := SystemProxyStatus{
				Supported:    true,
				ChainedProxy: "127.0.0.1:7890",
				Services:     []string{"Ethernet"},
			}
			if conflictPAC.Load() {
				st.ConflictPAC = true
				st.ConflictPACURL = "http://127.0.0.1:9999/other.pac"
				st.ConfiguredURL = st.ConflictPACURL
				return st
			}
			if pacActive.Load() {
				st.Active = true
				st.ConfiguredURL = fmt.Sprintf("http://127.0.0.1:%d/extbridge.pac", p)
			}
			return st
		},
		InstallAndApply: func(_ context.Context, _, _, pacURL string) (bool, error) {
			combinedCalls.Add(1)
			trusted.Store(true)
			if conflictPAC.Load() {
				return true, nil
			}
			if !IsOurPACURL(pacURL, port) {
				return false, errors.New("unexpected_pac_url")
			}
			pacActive.Store(true)
			return false, nil
		},
		ApplySysProxy: func(_ context.Context, _, pacURL string) error {
			applyCalls.Add(1)
			if conflictPAC.Load() {
				return errors.New("sysproxy_conflict_pac")
			}
			if !IsOurPACURL(pacURL, port) {
				return errors.New("unexpected_pac_url")
			}
			pacActive.Store(true)
			return nil
		},
		RestoreSysProxy: func(context.Context, string, int) error {
			restoreCalls.Add(1)
			pacActive.Store(false)
			return nil
		},
		RestoreAndUninstall: func(context.Context, string, string, string, int) error {
			uninstallCalls.Add(1)
			pacActive.Store(false)
			trusted.Store(false)
			return nil
		},
	})

	// 1. Refuse ApplySystemProxy before relay runs or cert is trusted.
	if _, err := mgr.ApplySystemProxy(context.Background()); err == nil || err.Error() != "ext_bridge_not_running" {
		t.Fatalf("expected ext_bridge_not_running, got %v", err)
	}

	// 2. One-click takeover installs cert + applies OS PAC in one combined call.
	cfg := core.DefaultExtBridgeSettings()
	cfg.Enabled = true
	cfg.Port = port
	cfg.TargetModelID = "kimi-for-coding"
	cfg.AutoSystemProxy = true

	res, err := mgr.OneClickTakeover(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OneClickTakeover enable: %v", err)
	}
	if !res.OK || !res.CertTrusted || !res.CombinedPrompted || !res.SystemProxy.Active || res.SystemProxy.ChainedProxy != "127.0.0.1:7890" {
		t.Fatalf("unexpected takeover result: %+v", res)
	}
	if combinedCalls.Load() != 1 {
		t.Fatalf("expected 1 combined call, got %d", combinedCalls.Load())
	}

	// 3. Live /extbridge.pac dynamically chains 127.0.0.1:7890.
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/extbridge.pac", port))
	if err != nil {
		t.Fatalf("GET /extbridge.pac: %v", err)
	}
	pacBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(pacBody), "PROXY 127.0.0.1:7890; DIRECT") {
		t.Fatalf("expected chained proxy in live /extbridge.pac, got:\n%s", string(pacBody))
	}

	// 4. UninstallCA restores OS PAC first in single combined step.
	if _, err := mgr.UninstallCA(context.Background()); err != nil {
		t.Fatalf("UninstallCA: %v", err)
	}
	if uninstallCalls.Load() != 1 || pacActive.Load() || trusted.Load() {
		t.Fatalf("expected combined restore+uninstall, got calls=%d pac=%v trusted=%v", uninstallCalls.Load(), pacActive.Load(), trusted.Load())
	}

	// 5. ApplySystemProxy refuses while untrusted.
	if _, err := mgr.ApplySystemProxy(context.Background()); err == nil || err.Error() != "cert_not_trusted" {
		t.Fatalf("expected cert_not_trusted, got %v", err)
	}

	// 6. Conflict PAC warning during takeover does not clobber existing third-party PAC.
	conflictPAC.Store(true)
	resConflict, err := mgr.OneClickTakeover(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OneClickTakeover with conflict PAC: %v", err)
	}
	if !resConflict.OK || !resConflict.CertTrusted || resConflict.Warning != "sysproxy_conflict_pac" || resConflict.SystemProxy.Active {
		t.Fatalf("expected conflict warning without clobbering PAC, got %+v", resConflict)
	}
	conflictPAC.Store(false)

	// 7. Re-apply via OneClickTakeover when cert already trusted calls ApplySysProxy directly.
	resReapply, err := mgr.OneClickTakeover(context.Background(), cfg)
	if err != nil || !resReapply.OK || !resReapply.SystemProxy.Active || applyCalls.Load() != 1 {
		t.Fatalf("expected direct apply on trusted cert, err=%v res=%+v applyCalls=%d", err, resReapply, applyCalls.Load())
	}

	// 8. Silent lifecycle Close() restores OS PAC cleanly.
	beforeClose := restoreCalls.Load()
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if restoreCalls.Load() <= beforeClose || pacActive.Load() {
		t.Fatalf("expected Close() to restore OS PAC on silent lifecycle")
	}
}

func TestIsQuickActionRequestDiscrimination(t *testing.T) {
	cases := []struct {
		name    string
		model   string
		payload map[string]any
		want    bool
	}{
		{
			name:  "quick-explain system prompt",
			model: "k2d8",
			payload: map[string]any{
				"messages": []any{
					map[string]any{"role": "system", "content": "Explain the selected page text to help an unfamiliar reader understand it."},
					map[string]any{"role": "user", "content": "⟦QUIC⟧"},
				},
			},
			want: true,
		},
		{
			name:  "quick-translate dictionary prompt",
			model: "k2d8",
			payload: map[string]any{
				"messages": []any{
					map[string]any{"role": "system", "content": "Translate only the selected term into the requested target language, even when its language differs from the page."},
					map[string]any{"role": "user", "content": "Translate the selected term into Chinese."},
				},
			},
			want: true,
		},
		{
			name:  "quick-translate passage prompt",
			model: "k2d8",
			payload: map[string]any{
				"messages": []any{
					map[string]any{"role": "system", "content": "You translate a passage the reader selected on a web page. The request names the translation target language."},
					map[string]any{"role": "user", "content": "Translate the selected passage into Chinese."},
				},
			},
			want: true,
		},
		{
			name:  "sidepanel official chat with tools must NOT match quick action",
			model: "k2d8",
			payload: map[string]any{
				"tools": []any{map[string]any{"type": "function"}},
				"messages": []any{
					map[string]any{"role": "system", "content": "Explain the selected page text to help an unfamiliar reader"},
					map[string]any{"role": "user", "content": "⟦foo⟧"},
				},
			},
			want: false,
		},
		{
			name:  "normal sidepanel official chat without tools",
			model: "k3",
			payload: map[string]any{
				"messages": []any{
					map[string]any{"role": "system", "content": "You are Kimi, a helpful browser assistant."},
					map[string]any{"role": "user", "content": "Summarize this page"},
				},
			},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isQuickActionRequest(tc.payload, tc.model); got != tc.want {
				t.Fatalf("isQuickActionRequest = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuildExtensionModelEntryCleanLabels(t *testing.T) {
	e1 := buildExtensionModelEntry(GatewayModel{
		ID:            "minimax-cn/kimi-DeepSeek-Flash",
		DisplayName:   "minimax-cn/kimi-DeepSeek-Flash",
		ProviderLabel: "MiniMax（国内）",
	})
	if e1["display_name"] != "kimi-DeepSeek-Flash" {
		t.Fatalf("expected stripped clean display_name without duplicate provider, got %#v", e1["display_name"])
	}
	if e1["description"] != "MiniMax（国内） · 本机网关" {
		t.Fatalf("expected concise 1-line description, got %#v", e1["description"])
	}
	e2 := buildExtensionModelEntry(GatewayModel{
		ID:            "k3.1-pro",
		DisplayName:   "K3.1 Pro",
		ProviderLabel: "Kimi Code（国内）",
		IsKimiCode:    true,
	})
	if e2["display_name"] != "K3.1 Pro" || e2["description"] != "Kimi Code（国内） · 本机网关" {
		t.Fatalf("unexpected K3.1 Pro entry: %#v", e2)
	}
	// When the official extension model list already contains "K3.1 Pro", disambiguate
	// the injected Kimi Code model so the collapsed selector distinguishes Code vs Work quota.
	official := map[string]bool{"k3.1 pro": true, "k3": true}
	e3 := buildExtensionModelEntryWithOfficial(GatewayModel{
		ID:            "kimi-code-cn/kimi-k3.1-pro",
		DisplayName:   "K3.1 Pro",
		ProviderLabel: "Kimi Code（国内）",
		IsKimiCode:    true,
	}, official)
	if e3["display_name"] != "K3.1 Pro (Code)" {
		t.Fatalf("expected K3.1 Pro (Code) on official name collision, got %#v", e3["display_name"])
	}
	e4 := buildExtensionModelEntryWithOfficial(GatewayModel{
		ID:            "relay/k3",
		DisplayName:   "K3",
		ProviderLabel: "中转站",
		IsKimiCode:    false,
	}, official)
	if e4["display_name"] != "K3 (网关)" {
		t.Fatalf("expected K3 (网关) on official non-code collision, got %#v", e4["display_name"])
	}
}
