package core

import (
	"context"
	"strings"
	"testing"
)

func TestEnhancementSettingsDefaultsAndRollbackCompatibility(t *testing.T) {
	// Legacy v1.1.24 document without any v1.2 enhancement keys.
	legacy := Document{
		"connections": []any{
			Document{"id": "openai", "name": "OpenAI", "baseURL": "https://api.openai.com/v1", "protocols": []any{"responses"}},
		},
		"models": []any{
			Document{"id": "gpt-5", "connectionId": "openai", "protocol": "responses", "contextWindow": float64(128000)},
		},
	}
	if err := Validate(legacy); err != nil {
		t.Fatalf("legacy document failed Validate: %v", err)
	}
	if got := ReadProxySettings(legacy); got != (ProxySettings{}) {
		t.Fatalf("default proxy settings = %+v, want zero value", got)
	}
	if got := ReadResilienceSettings(legacy); got != DefaultResilienceSettings() {
		t.Fatalf("default resilience settings = %+v, want %+v", got, DefaultResilienceSettings())
	}
	if got := ReadSidebarMenuSettings(legacy); got != (SidebarMenuSettings{}) {
		t.Fatalf("default sidebarMenu settings = %+v, want zero value", got)
	}
	if got := ReadExtBridgeSettings(legacy); !got.Equal(DefaultExtBridgeSettings()) {
		t.Fatalf("default extBridge settings = %+v, want %+v", got, DefaultExtBridgeSettings())
	}
	conn := Object(Rows(legacy["connections"])[0])
	if got := ConnectionProxyPolicy(conn); got != ProxyPolicySystem {
		t.Fatalf("default connection proxyPolicy = %q, want %q", got, ProxyPolicySystem)
	}

	// Enabling non-default values then resetting back to defaults removes the optional
	// top-level keys so the document returns to the v1.1.24-compatible minimal shape.
	if err := MergeProxySettings(legacy, ProxySettings{Enabled: true, URL: "http://127.0.0.1:7890"}); err != nil {
		t.Fatal(err)
	}
	if err := MergeResilienceSettings(legacy, ResilienceSettings{Enabled: false, RetryTransient: false, NotifyErrors: false}); err != nil {
		t.Fatal(err)
	}
	if err := MergeSidebarMenuSettings(legacy, SidebarMenuSettings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := MergeExtBridgeSettings(legacy, ExtBridgeSettings{
		Enabled:            true,
		Port:               28766,
		TargetModelID:      "k3.1-pro",
		DefaultModelID:     "gpt-5",
		OverrideOfficial:   true,
		InjectModels:       true,
		HideOfficialModels: true,
		ModelSyncMode:      ExtBridgeModelSyncSelected,
		SelectedModelIDs:   []string{"gpt-5", "gpt-5", " k3.1-pro "},
	}); err != nil {
		t.Fatal(err)
	}
	if got := ReadExtBridgeSettings(legacy); got.DefaultModelID != "gpt-5" || !got.HideOfficialModels || got.ModelSyncMode != ExtBridgeModelSyncSelected || len(got.SelectedModelIDs) != 2 || got.SelectedModelIDs[0] != "gpt-5" || got.SelectedModelIDs[1] != "k3.1-pro" {
		t.Fatalf("ReadExtBridgeSettings round-trip = %+v", got)
	}
	if err := Validate(legacy); err != nil {
		t.Fatalf("modified enhancements failed Validate: %v", err)
	}
	if got := ReadResilienceSettings(legacy); got != (ResilienceSettings{}) {
		t.Fatalf("explicitly disabled resilience = %+v, want zero value", got)
	}

	if err := MergeProxySettings(legacy, ProxySettings{}); err != nil {
		t.Fatal(err)
	}
	if err := MergeResilienceSettings(legacy, DefaultResilienceSettings()); err != nil {
		t.Fatal(err)
	}
	if err := MergeSidebarMenuSettings(legacy, SidebarMenuSettings{}); err != nil {
		t.Fatal(err)
	}
	if err := MergeExtBridgeSettings(legacy, DefaultExtBridgeSettings()); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{ProxySettingsKey, ResilienceSettingsKey, SidebarMenuSettingsKey, ExtBridgeSettingsKey} {
		if _, exists := legacy[key]; exists {
			t.Fatalf("resetting %q left key in document: %#v", key, legacy[key])
		}
	}
	if err := Validate(legacy); err != nil {
		t.Fatalf("reset document failed Validate: %v", err)
	}
}

func TestValidateAndMaskProxyURL(t *testing.T) {
	validCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"http://127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"http://127.0.0.1:7890/", "http://127.0.0.1:7890"},
		{"https://proxy.example.com:8443", "https://proxy.example.com:8443"},
		{"socks5://127.0.0.1:1080", "socks5://127.0.0.1:1080"},
		{"socks5h://alice:s3cr3t@proxy.local:1080", "socks5h://alice:s3cr3t@proxy.local:1080"},
		{"http://[::1]:7890", "http://[::1]:7890"},
		{"  HTTPS://Proxy.Example:443  ", "https://Proxy.Example:443"},
	}
	for _, tc := range validCases {
		got, err := ValidateProxyURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ValidateProxyURL(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	invalidCases := []string{
		"ftp://127.0.0.1:21",
		"127.0.0.1:7890",
		"http://127.0.0.1:7890\r\nX-Inject: 1",
		"http://127.0.0.1:7890\n",
		"http://127.0.0.1:7890\x00",
		"http://127.0.0.1:7890\t",
		"http://:7890",
		"http://proxy.example:",
		"http://proxy.example:0",
		"http://proxy.example:70000",
		"http://proxy.example/subpath",
		"http://proxy.example?k=v",
		"http://proxy.example#frag",
		"http://.",
		"http://bad..host:8080",
		"http://example.com/" + strings.Repeat("a", 2050),
	}
	for _, raw := range invalidCases {
		if got, err := ValidateProxyURL(raw); err == nil {
			t.Fatalf("ValidateProxyURL(%q) unexpectedly succeeded with %q", raw, got)
		}
	}

	maskCases := []struct {
		in      string
		want    string
		forbids []string
	}{
		{"", "", nil},
		{"http://127.0.0.1:7890", "http://127.0.0.1:7890", nil},
		{"http://alice:supersecret@127.0.0.1:7890", "http://***:***@127.0.0.1:7890", []string{"alice", "supersecret"}},
		{"socks5://tokenonly@proxy.local:1080", "socks5://***@proxy.local:1080", []string{"tokenonly"}},
		{"http://alice:secret@bad host:7890", "http://***@bad host:7890", []string{"alice", "secret"}},
	}
	for _, tc := range maskCases {
		got := MaskProxyURL(tc.in)
		if got != tc.want {
			t.Fatalf("MaskProxyURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
		for _, secret := range tc.forbids {
			if strings.Contains(got, secret) {
				t.Fatalf("MaskProxyURL(%q) leaked %q in %q", tc.in, secret, got)
			}
		}
	}
}

func TestMergeAndValidateEnhancementSettings(t *testing.T) {
	base := func() Document {
		return Document{"connections": []any{}, "models": []any{}}
	}

	// Proxy: preserves URL even when disabled, rejects invalid URL without mutating doc.
	d := base()
	if err := MergeProxySettings(d, ProxySettings{Enabled: false, URL: "socks5h://127.0.0.1:1080"}); err != nil {
		t.Fatal(err)
	}
	if got := ReadProxySettings(d); got.Enabled || got.URL != "socks5h://127.0.0.1:1080" {
		t.Fatalf("ReadProxySettings = %+v", got)
	}
	if err := MergeProxySettings(d, ProxySettings{Enabled: true, URL: "ftp://bad"}); err == nil || ErrorCode(err) != "invalid_proxy_url" {
		t.Fatalf("expected invalid_proxy_url, got %v", err)
	}
	if got := ReadProxySettings(d); got.URL != "socks5h://127.0.0.1:1080" {
		t.Fatalf("failed merge mutated document: %+v", got)
	}

	// Resilience: preserves sub-toggles when master switch is off.
	d = base()
	wantRes := ResilienceSettings{Enabled: false, RetryTransient: true, NotifyErrors: true}
	if err := MergeResilienceSettings(d, wantRes); err != nil {
		t.Fatal(err)
	}
	if got := ReadResilienceSettings(d); got != wantRes {
		t.Fatalf("ReadResilienceSettings = %+v, want %+v", got, wantRes)
	}
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}

	// Invalid top-level shapes must be rejected by Validate.
	invalidDocs := []struct {
		key  string
		val  any
		code string
	}{
		{ProxySettingsKey, "http://127.0.0.1:7890", "invalid_proxy_settings"},
		{ProxySettingsKey, Document{"enabled": "yes"}, "invalid_proxy_settings"},
		{ProxySettingsKey, Document{"extra": true}, "invalid_proxy_settings"},
		{ProxySettingsKey, Document{"url": "ftp://bad"}, "invalid_proxy_url"},
		{ResilienceSettingsKey, true, "invalid_resilience_settings"},
		{ResilienceSettingsKey, Document{"retryTransient": "yes"}, "invalid_resilience_settings"},
		{ResilienceSettingsKey, Document{"unknown": true}, "invalid_resilience_settings"},
		{SidebarMenuSettingsKey, true, "invalid_sidebar_menu_settings"},
		{SidebarMenuSettingsKey, Document{"enabled": 1}, "invalid_sidebar_menu_settings"},
		{SidebarMenuSettingsKey, Document{"unknown": false}, "invalid_sidebar_menu_settings"},
		{ExtBridgeSettingsKey, true, "invalid_ext_bridge_settings"},
		{ExtBridgeSettingsKey, Document{"port": 80}, "invalid_ext_bridge_port"},
		{ExtBridgeSettingsKey, Document{"port": 70000}, "invalid_ext_bridge_port"},
		{ExtBridgeSettingsKey, Document{"modelSyncMode": "invalid"}, "invalid_ext_bridge_settings"},
		{ExtBridgeSettingsKey, Document{"selectedModelIds": "not-a-slice"}, "invalid_ext_bridge_settings"},
		{ExtBridgeSettingsKey, Document{"selectedModelIds": []any{123}}, "invalid_ext_bridge_settings"},
		{ExtBridgeSettingsKey, Document{"defaultModelId": "bad\x00id"}, "invalid_ext_bridge_settings"},
		{ExtBridgeSettingsKey, Document{"hideOfficialModels": "yes"}, "invalid_ext_bridge_settings"},
		{ExtBridgeSettingsKey, Document{"unknown": true}, "invalid_ext_bridge_settings"},
	}
	for _, tc := range invalidDocs {
		doc := base()
		doc[tc.key] = tc.val
		if err := Validate(doc); ErrorCode(err) != tc.code {
			t.Fatalf("Validate(%s=%#v) = %v, want %q", tc.key, tc.val, err, tc.code)
		}
	}
}

func TestMergeConnectionsPreservesAndValidatesProxyPolicy(t *testing.T) {
	d := Document{"connections": []any{}, "models": []any{}}
	row := func(extra Document) Document {
		out := Document{
			"id":        "vendor",
			"name":      "Vendor",
			"baseURL":   "https://vendor.example/v1",
			"protocols": []any{ConnectionProtocolChat},
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	// Reject unknown proxyPolicy.
	if _, err := MergeConnections(d, []any{row(Document{"proxyPolicy": "tor"})}); ErrorCode(err) != "invalid_proxy_policy" {
		t.Fatalf("expected invalid_proxy_policy, got %v", err)
	}

	// Save explicit "proxy" policy.
	if _, err := MergeConnections(d, []any{row(Document{"proxyPolicy": ProxyPolicyProxy})}); err != nil {
		t.Fatal(err)
	}
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}
	stored := Object(Rows(d["connections"])[0])
	if stored["proxyPolicy"] != ProxyPolicyProxy || ConnectionProxyPolicy(stored) != ProxyPolicyProxy {
		t.Fatalf("stored connection = %#v", stored)
	}

	// Unrelated edit omitting proxyPolicy carries it forward.
	if _, err := MergeConnections(d, []any{row(Document{"name": "Vendor Renamed"})}); err != nil {
		t.Fatal(err)
	}
	stored = Object(Rows(d["connections"])[0])
	if stored["proxyPolicy"] != ProxyPolicyProxy || stored["name"] != "Vendor Renamed" {
		t.Fatalf("omitted proxyPolicy was not preserved: %#v", stored)
	}

	// Explicit "direct" updates policy.
	if _, err := MergeConnections(d, []any{row(Document{"proxyPolicy": ProxyPolicyDirect})}); err != nil {
		t.Fatal(err)
	}
	if got := ConnectionProxyPolicy(Object(Rows(d["connections"])[0])); got != ProxyPolicyDirect {
		t.Fatalf("updated proxyPolicy = %q, want direct", got)
	}

	// Explicit empty string clears the stored field and falls back to system.
	if _, err := MergeConnections(d, []any{row(Document{"proxyPolicy": ""})}); err != nil {
		t.Fatal(err)
	}
	stored = Object(Rows(d["connections"])[0])
	if _, exists := stored["proxyPolicy"]; exists {
		t.Fatalf("empty proxyPolicy should be omitted for cleanliness: %#v", stored)
	}
	if got := ConnectionProxyPolicy(stored); got != ProxyPolicySystem {
		t.Fatalf("cleared proxyPolicy = %q, want system", got)
	}

	// Validate rejects hand-edited bad proxyPolicy.
	stored["proxyPolicy"] = "invalid"
	if err := Validate(d); ErrorCode(err) != "invalid_proxy_policy" {
		t.Fatalf("Validate accepted invalid proxyPolicy: %v", err)
	}
}

func TestParseScutilAndEnvSystemProxy(t *testing.T) {
	fullScutil := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7891
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7892
  SOCKSProxy : 127.0.0.1
}`
	if got := parseScutilProxyOutput(fullScutil); !got.Available || got.URL != "http://127.0.0.1:7890" || got.Source != "scutil" {
		t.Fatalf("HTTP priority failed: %+v", got)
	}

	httpsOnly := `<dictionary> {
  HTTPEnable : 0
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7891
  HTTPSProxy : ::1
  SOCKSEnable : 1
  SOCKSPort : 1080
  SOCKSProxy : 127.0.0.1
}`
	if got := parseScutilProxyOutput(httpsOnly); !got.Available || got.URL != "http://[::1]:7891" || got.Source != "scutil" {
		t.Fatalf("HTTPS fallback failed: %+v", got)
	}

	socksOnly := `<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 1080
  SOCKSProxy : 127.0.0.1
}`
	if got := parseScutilProxyOutput(socksOnly); !got.Available || got.URL != "socks5://127.0.0.1:1080" || got.Source != "scutil" {
		t.Fatalf("SOCKS fallback failed: %+v", got)
	}

	disabled := `<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 0
}`
	if got := parseScutilProxyOutput(disabled); got.Available || got.URL != "" {
		t.Fatalf("disabled scutil returned %+v", got)
	}

	// Env detection priority: HTTPS_PROXY > HTTP_PROXY > ALL_PROXY.
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "")
	}
	if got := detectEnvProxy(); got.Available {
		t.Fatalf("empty env returned %+v", got)
	}
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1080")
	if got := detectEnvProxy(); !got.Available || got.URL != "socks5://127.0.0.1:1080" || got.Source != "env" {
		t.Fatalf("ALL_PROXY = %+v", got)
	}
	t.Setenv("HTTP_PROXY", "127.0.0.1:8080")
	if got := detectEnvProxy(); !got.Available || got.URL != "http://127.0.0.1:8080" {
		t.Fatalf("HTTP_PROXY = %+v", got)
	}
	t.Setenv("HTTPS_PROXY", "https://proxy.example:8443")
	if got := detectEnvProxy(); !got.Available || got.URL != "https://proxy.example:8443" {
		t.Fatalf("HTTPS_PROXY = %+v", got)
	}

	// Smoke test DetectSystemProxy with non-nil and nil context.
	_ = DetectSystemProxy(context.Background())
	_ = DetectSystemProxy(nil)
}
