package extbridge

import (
	"strings"
	"testing"
)

func TestPACScriptWithChainRoutesOnlyTargetHost(t *testing.T) {
	chain := SystemProxyChain{
		Active:         true,
		HTTPProxy:      "127.0.0.1:7890",
		HTTPSProxy:     "127.0.0.1:7890",
		BypassPatterns: []string{"*.local", "10.0.0.0/8", "example.internal"},
	}
	pac := PACScriptWithChain(28767, true, chain)
	if !strings.Contains(pac, `if (h === "agent-gw.kimi.com")`) {
		t.Fatalf("PAC missing TargetHost check:\n%s", pac)
	}
	if !strings.Contains(pac, `PROXY 127.0.0.1:28767; DIRECT`) {
		t.Fatalf("PAC missing KCP port 28767:\n%s", pac)
	}
	if !strings.Contains(pac, `PROXY 127.0.0.1:7890; DIRECT`) {
		t.Fatalf("PAC missing chained manual proxy:\n%s", pac)
	}
	if !strings.Contains(pac, `isInNet(lh, "10.0.0.0", "255.0.0.0")`) {
		t.Fatalf("PAC missing CIDR bypass rule:\n%s", pac)
	}

	// Self-port chain must be stripped to avoid loops.
	loopPac := PACScriptWithChain(28767, true, SystemProxyChain{
		Active:    true,
		HTTPProxy: "127.0.0.1:28767",
	})
	if strings.Count(loopPac, "28767") != 1 {
		t.Fatalf("self-port leaked into fallback chain:\n%s", loopPac)
	}
}

func TestParseScutilAndDarwinServices(t *testing.T) {
	scutilOut := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
  }
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://127.0.0.1:28767/kcp-extbridge.pac
}`
	pacEn, pacURL, chain := ParseScutilSystemProxy(scutilOut, 28767)
	if !pacEn || pacURL != "http://127.0.0.1:28767/kcp-extbridge.pac" {
		t.Fatalf("unexpected PAC parse: en=%v url=%q", pacEn, pacURL)
	}
	if !chain.Active || chain.HTTPProxy != "127.0.0.1:7897" || chain.Summary != "127.0.0.1:7897" {
		t.Fatalf("unexpected chain parse: %+v", chain)
	}

	orderOut := `An asterisk (*) denotes that a network service is disabled.
(1) Wi-Fi
(Hardware Port: Wi-Fi, Device: en0)
(2) USB 10/100/1000 LAN
(Hardware Port: USB 10/100/1000 LAN, Device: en7)
(3) Thunderbolt Bridge
(Hardware Port: Thunderbolt Bridge, Device: bridge0)
(*) Disabled Ethernet
(Hardware Port: Ethernet, Device: en5)`
	svcs := ParseDarwinTargetServices(orderOut, "en0")
	if len(svcs) != 2 || svcs[0] != "Wi-Fi" || svcs[1] != "USB 10/100/1000 LAN" {
		t.Fatalf("ParseDarwinTargetServices = %v", svcs)
	}
}
