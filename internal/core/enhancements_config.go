package core

import (
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	ProxySettingsKey       = "proxy"
	ResilienceSettingsKey  = "resilience"
	SidebarMenuSettingsKey = "sidebarMenu"
	PromptPredictionKey    = "promptPrediction"
	ExtBridgeSettingsKey   = "extBridge"

	DefaultExtBridgePort       = 28766
	ExtBridgeModelSyncAll      = "all"
	ExtBridgeModelSyncSelected = "selected"

	ProxyPolicySystem = "system"
	ProxyPolicyDirect = "direct"
	ProxyPolicyProxy  = "proxy"
)

type ProxySettings struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	URLRef  string `json:"urlRef,omitempty"`
}

// ProxyHasAuth reports whether a proxy URL carries userinfo credentials.
func ProxyHasAuth(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	return err == nil && parsed.User != nil
}

type ResilienceSettings struct {
	Enabled        bool `json:"enabled"`
	RetryTransient bool `json:"retryTransient"`
	NotifyErrors   bool `json:"notifyErrors"`
}

type SidebarMenuSettings struct {
	Enabled bool `json:"enabled"`
}

// ExtBridgeSettings configures the optional Kimi browser extension local HTTPS
// relay (routing agent-gw.kimi.com sidepanel inference to KimiWork+ gateway
// models such as Kimi Code or third-party providers). Defaults to disabled.
type ExtBridgeSettings struct {
	Enabled              bool     `json:"enabled"`
	Port                 int      `json:"port"`
	TargetModelID        string   `json:"targetModelId"`
	DefaultModelID       string   `json:"defaultModelId"`
	OverrideQuickActions bool     `json:"overrideQuickActions"`
	OverrideOfficial     bool     `json:"overrideOfficial"`
	InjectModels         bool     `json:"injectModels"`
	HideOfficialModels   bool     `json:"hideOfficialModels"`
	ModelSyncMode        string   `json:"modelSyncMode"`
	SelectedModelIDs     []string `json:"selectedModelIds"`
	AutoSystemProxy      bool     `json:"autoSystemProxy"`
}

func DefaultExtBridgeSettings() ExtBridgeSettings {
	return ExtBridgeSettings{
		Enabled:              false,
		Port:                 DefaultExtBridgePort,
		TargetModelID:        "",
		DefaultModelID:       "",
		OverrideQuickActions: false,
		OverrideOfficial:     false,
		InjectModels:         true,
		HideOfficialModels:   false,
		ModelSyncMode:        ExtBridgeModelSyncAll,
		SelectedModelIDs:     nil,
		AutoSystemProxy:      true,
	}
}

func (s ExtBridgeSettings) Equal(other ExtBridgeSettings) bool {
	if s.Enabled != other.Enabled ||
		s.Port != other.Port ||
		s.TargetModelID != other.TargetModelID ||
		s.DefaultModelID != other.DefaultModelID ||
		s.OverrideQuickActions != other.OverrideQuickActions ||
		s.OverrideOfficial != other.OverrideOfficial ||
		s.InjectModels != other.InjectModels ||
		s.HideOfficialModels != other.HideOfficialModels ||
		s.ModelSyncMode != other.ModelSyncMode ||
		s.AutoSystemProxy != other.AutoSystemProxy ||
		len(s.SelectedModelIDs) != len(other.SelectedModelIDs) {
		return false
	}
	for i := range s.SelectedModelIDs {
		if s.SelectedModelIDs[i] != other.SelectedModelIDs[i] {
			return false
		}
	}
	return true
}

type SystemProxyInfo struct {
	URL       string `json:"url"`
	Source    string `json:"source"`
	Available bool   `json:"available"`
}

// ValidateProxyURL validates an optional proxy URL. Empty string is accepted;
// non-empty values must use http/https/socks5/socks5h with a valid host and
// optional port, and must not contain control characters.
func ValidateProxyURL(raw string) (string, error) {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("invalid_proxy_url")
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 2048 || strings.Contains(trimmed, "#") {
		return "", errors.New("invalid_proxy_url")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("invalid_proxy_url")
	}
	switch parsed.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", errors.New("invalid_proxy_url")
	}
	if parsed.Opaque != "" || parsed.RawQuery != "" || parsed.ForceQuery {
		return "", errors.New("invalid_proxy_url")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", errors.New("invalid_proxy_url")
	}
	if parsed.Host == "" || strings.HasSuffix(parsed.Host, ":") {
		return "", errors.New("invalid_proxy_url")
	}
	host := parsed.Hostname()
	if !validProxyHostname(host) {
		return "", errors.New("invalid_proxy_url")
	}
	if portText := parsed.Port(); portText != "" {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			return "", errors.New("invalid_proxy_url")
		}
	}
	if parsed.Path == "/" {
		parsed.Path = ""
		parsed.RawPath = ""
	}
	return parsed.String(), nil
}

func validProxyHostname(host string) bool {
	if host == "" || host == "." {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if strings.ContainsAny(host, " \t\r\n/\\?#@%[]") || strings.Contains(host, "..") {
		return false
	}
	for _, r := range host {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

// MaskProxyURL hides both username and password from a proxy URL for logs and
// UI status displays while keeping the scheme and host readable.
func MaskProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		if parsed.User != nil {
			mask := "***"
			if _, hasPass := parsed.User.Password(); hasPass {
				mask = "***:***"
			}
			out := parsed.Scheme + "://" + mask + "@" + parsed.Host
			if parsed.Path != "" && parsed.Path != "/" {
				out += parsed.Path
			}
			return out
		}
		if parsed.Path == "/" {
			parsed.Path = ""
			parsed.RawPath = ""
		}
		return parsed.String()
	}
	if idx := strings.LastIndexByte(trimmed, '@'); idx >= 0 {
		if schemeEnd := strings.Index(trimmed, "://"); schemeEnd >= 0 && schemeEnd+3 <= idx {
			return trimmed[:schemeEnd+3] + "***@" + trimmed[idx+1:]
		}
		return "***@" + trimmed[idx+1:]
	}
	return trimmed
}

// ValidateProxyPolicy checks an optional per-connection proxy policy field.
// Absent/nil/empty values are allowed and default to ProxyPolicySystem.
func ValidateProxyPolicy(raw any) (string, error) {
	if raw == nil {
		return "", nil
	}
	policy, ok := raw.(string)
	if !ok {
		return "", errors.New("invalid_proxy_policy")
	}
	switch policy {
	case "", ProxyPolicySystem, ProxyPolicyDirect, ProxyPolicyProxy:
		return policy, nil
	default:
		return "", errors.New("invalid_proxy_policy")
	}
}

// ConnectionProxyPolicy returns the effective proxy policy for a connection row,
// defaulting to ProxyPolicySystem when omitted or empty.
func ConnectionProxyPolicy(c map[string]any) string {
	if c == nil {
		return ProxyPolicySystem
	}
	switch String(c["proxyPolicy"]) {
	case ProxyPolicyDirect:
		return ProxyPolicyDirect
	case ProxyPolicyProxy:
		return ProxyPolicyProxy
	default:
		return ProxyPolicySystem
	}
}

func ValidProxyReference(ref string) bool {
	id, ok := strings.CutPrefix(ref, "proxy-")
	if !ok || len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func IsMaskedProxyURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil || u.User.Username() != "***" {
		return false
	}
	password, present := u.User.Password()
	return !present || password == "***"
}

func validateProxyDocument(raw any, normalize bool) error {
	if raw == nil {
		return nil
	}
	obj := Object(raw)
	if obj == nil {
		return errors.New("invalid_proxy_settings")
	}
	for key, val := range obj {
		switch key {
		case "enabled":
			if val != nil {
				if _, ok := val.(bool); !ok {
					return errors.New("invalid_proxy_settings")
				}
			}
		case "url":
			if val != nil {
				s, ok := val.(string)
				if !ok {
					return errors.New("invalid_proxy_url")
				}
				clean, err := ValidateProxyURL(s)
				if err != nil {
					return err
				}
				if normalize {
					if ProxyHasAuth(clean) && (!IsMaskedProxyURL(clean) || !ValidProxyReference(String(obj["urlRef"]))) {
						return errors.New("invalid_proxy_settings")
					}
					obj["url"] = clean
				}
			}
		case "urlRef":
			if val != nil {
				s, ok := val.(string)
				if !ok || (s != "" && !ValidProxyReference(s)) {
					return errors.New("invalid_proxy_settings")
				}
			}
		default:
			return errors.New("invalid_proxy_settings")
		}
	}
	return nil
}

func validateResilienceDocument(raw any) error {
	if raw == nil {
		return nil
	}
	obj := Object(raw)
	if obj == nil {
		return errors.New("invalid_resilience_settings")
	}
	for key, val := range obj {
		switch key {
		case "enabled", "retryTransient", "notifyErrors":
			if val != nil {
				if _, ok := val.(bool); !ok {
					return errors.New("invalid_resilience_settings")
				}
			}
		default:
			return errors.New("invalid_resilience_settings")
		}
	}
	return nil
}

func validateSidebarMenuDocument(raw any) error {
	if raw == nil {
		return nil
	}
	obj := Object(raw)
	if obj == nil {
		return errors.New("invalid_sidebar_menu_settings")
	}
	for key, val := range obj {
		switch key {
		case "enabled":
			if val != nil {
				if _, ok := val.(bool); !ok {
					return errors.New("invalid_sidebar_menu_settings")
				}
			}
		default:
			return errors.New("invalid_sidebar_menu_settings")
		}
	}
	return nil
}

func validateExtBridgePort(raw any) (int, error) {
	if raw == nil {
		return DefaultExtBridgePort, nil
	}
	var port int
	switch v := raw.(type) {
	case int:
		port = v
	case int64:
		port = int(v)
	case float64:
		if v != float64(int(v)) {
			return 0, errors.New("invalid_ext_bridge_port")
		}
		port = int(v)
	default:
		return 0, errors.New("invalid_ext_bridge_port")
	}
	if port == 0 {
		return DefaultExtBridgePort, nil
	}
	if port < 1024 || port > 65535 {
		return 0, errors.New("invalid_ext_bridge_port")
	}
	return port, nil
}

func validateExtBridgeModelID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > 256 {
		return "", errors.New("invalid_ext_bridge_settings")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("invalid_ext_bridge_settings")
		}
	}
	return trimmed, nil
}

func normalizeExtBridgeModelSyncMode(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	switch trimmed {
	case "", ExtBridgeModelSyncAll:
		return ExtBridgeModelSyncAll, nil
	case ExtBridgeModelSyncSelected:
		return ExtBridgeModelSyncSelected, nil
	default:
		return "", errors.New("invalid_ext_bridge_settings")
	}
}

func validateExtBridgeSelectedModels(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	var items []string
	switch v := raw.(type) {
	case []string:
		items = v
	case []any:
		items = make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			items = append(items, s)
		}
	default:
		return nil, errors.New("invalid_ext_bridge_settings")
	}
	if len(items) > 500 {
		return nil, errors.New("invalid_ext_bridge_settings")
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, rawID := range items {
		id, err := validateExtBridgeModelID(rawID)
		if err != nil {
			return nil, err
		}
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func validateExtBridgeDocument(raw any) error {
	if raw == nil {
		return nil
	}
	obj := Object(raw)
	if obj == nil {
		return errors.New("invalid_ext_bridge_settings")
	}
	for key, val := range obj {
		switch key {
		case "enabled", "overrideQuickActions", "overrideOfficial", "injectModels", "hideOfficialModels", "autoSystemProxy":
			if val != nil {
				if _, ok := val.(bool); !ok {
					return errors.New("invalid_ext_bridge_settings")
				}
			}
		case "port":
			if _, err := validateExtBridgePort(val); err != nil {
				return err
			}
		case "targetModelId", "defaultModelId":
			if val != nil {
				s, ok := val.(string)
				if !ok {
					return errors.New("invalid_ext_bridge_settings")
				}
				if _, err := validateExtBridgeModelID(s); err != nil {
					return err
				}
			}
		case "modelSyncMode":
			if val != nil {
				s, ok := val.(string)
				if !ok {
					return errors.New("invalid_ext_bridge_settings")
				}
				if _, err := normalizeExtBridgeModelSyncMode(s); err != nil {
					return err
				}
			}
		case "selectedModelIds":
			if _, err := validateExtBridgeSelectedModels(val); err != nil {
				return err
			}
		default:
			return errors.New("invalid_ext_bridge_settings")
		}
	}
	return nil
}

func ReadExtBridgeSettings(d Document) ExtBridgeSettings {
	out := DefaultExtBridgeSettings()
	if d == nil {
		return out
	}
	obj := Object(d[ExtBridgeSettingsKey])
	if obj == nil {
		return out
	}
	if v, ok := obj["enabled"].(bool); ok {
		out.Enabled = v
	}
	if port, err := validateExtBridgePort(obj["port"]); err == nil {
		out.Port = port
	}
	if s, ok := obj["targetModelId"].(string); ok {
		out.TargetModelID = strings.TrimSpace(s)
	}
	if s, ok := obj["defaultModelId"].(string); ok {
		out.DefaultModelID = strings.TrimSpace(s)
	}
	if v, ok := obj["overrideQuickActions"].(bool); ok {
		out.OverrideQuickActions = v
	}
	if v, ok := obj["overrideOfficial"].(bool); ok {
		out.OverrideOfficial = v
	}
	if v, ok := obj["injectModels"].(bool); ok {
		out.InjectModels = v
	}
	if v, ok := obj["hideOfficialModels"].(bool); ok {
		out.HideOfficialModels = v
	}
	if s, ok := obj["modelSyncMode"].(string); ok {
		if mode, err := normalizeExtBridgeModelSyncMode(s); err == nil {
			out.ModelSyncMode = mode
		}
	}
	if ids, err := validateExtBridgeSelectedModels(obj["selectedModelIds"]); err == nil {
		out.SelectedModelIDs = ids
	}
	if v, ok := obj["autoSystemProxy"].(bool); ok {
		out.AutoSystemProxy = v
	}
	return out
}

func MergeExtBridgeSettings(d Document, in ExtBridgeSettings) error {
	if d == nil {
		return errors.New("invalid_ext_bridge_settings")
	}
	if in.Port == 0 {
		in.Port = DefaultExtBridgePort
	}
	if in.Port < 1024 || in.Port > 65535 {
		return errors.New("invalid_ext_bridge_port")
	}
	var err error
	in.TargetModelID, err = validateExtBridgeModelID(in.TargetModelID)
	if err != nil {
		return err
	}
	in.DefaultModelID, err = validateExtBridgeModelID(in.DefaultModelID)
	if err != nil {
		return err
	}
	in.ModelSyncMode, err = normalizeExtBridgeModelSyncMode(in.ModelSyncMode)
	if err != nil {
		return err
	}
	in.SelectedModelIDs, err = validateExtBridgeSelectedModels(in.SelectedModelIDs)
	if err != nil {
		return err
	}
	if in.Equal(DefaultExtBridgeSettings()) {
		delete(d, ExtBridgeSettingsKey)
		return nil
	}
	entry := map[string]any{
		"enabled":              in.Enabled,
		"port":                 in.Port,
		"overrideQuickActions": in.OverrideQuickActions,
		"overrideOfficial":     in.OverrideOfficial,
		"injectModels":         in.InjectModels,
		"autoSystemProxy":      in.AutoSystemProxy,
	}
	if in.TargetModelID != "" {
		entry["targetModelId"] = in.TargetModelID
	}
	if in.DefaultModelID != "" {
		entry["defaultModelId"] = in.DefaultModelID
	}
	if in.HideOfficialModels {
		entry["hideOfficialModels"] = true
	}
	if in.ModelSyncMode == ExtBridgeModelSyncSelected {
		entry["modelSyncMode"] = ExtBridgeModelSyncSelected
	}
	if len(in.SelectedModelIDs) > 0 {
		rawIDs := make([]any, len(in.SelectedModelIDs))
		for i, id := range in.SelectedModelIDs {
			rawIDs[i] = id
		}
		entry["selectedModelIds"] = rawIDs
	}
	d[ExtBridgeSettingsKey] = entry
	return nil
}

func ReadProxySettings(d Document) ProxySettings {
	var out ProxySettings
	if d == nil {
		return out
	}
	obj := Object(d[ProxySettingsKey])
	if obj == nil {
		return out
	}
	out.Enabled, _ = obj["enabled"].(bool)
	if clean, err := ValidateProxyURL(String(obj["url"])); err == nil {
		out.URL = clean
	}
	out.URLRef = strings.TrimSpace(String(obj["urlRef"]))
	return out
}

func MergeProxySettings(d Document, in ProxySettings) error {
	if d == nil {
		return errors.New("invalid_proxy_settings")
	}
	cleanURL, err := ValidateProxyURL(in.URL)
	if err != nil {
		return err
	}
	ref := strings.TrimSpace(in.URLRef)
	if (ref != "" && !ValidProxyReference(ref)) || (ProxyHasAuth(cleanURL) && (!IsMaskedProxyURL(cleanURL) || ref == "")) {
		return errors.New("invalid_proxy_settings")
	}
	if !in.Enabled && cleanURL == "" && ref == "" {
		delete(d, ProxySettingsKey)
		return nil
	}
	entry := map[string]any{
		"enabled": in.Enabled,
		"url":     cleanURL,
	}
	if ref != "" {
		entry["urlRef"] = ref
	}
	d[ProxySettingsKey] = entry
	return nil
}

// DefaultResilienceSettings returns the default-ON pre-stream transient retry
// and upstream error alert policy. Retries only run before any response byte is
// sent, so default-ON is safe against duplicate billing and never touches Kimi.
func DefaultResilienceSettings() ResilienceSettings {
	return ResilienceSettings{
		Enabled:        true,
		RetryTransient: true,
		NotifyErrors:   true,
	}
}

func ReadResilienceSettings(d Document) ResilienceSettings {
	out := DefaultResilienceSettings()
	if d == nil {
		return out
	}
	obj := Object(d[ResilienceSettingsKey])
	if obj == nil {
		return out
	}
	if v, ok := obj["enabled"].(bool); ok {
		out.Enabled = v
	}
	if v, ok := obj["retryTransient"].(bool); ok {
		out.RetryTransient = v
	}
	if v, ok := obj["notifyErrors"].(bool); ok {
		out.NotifyErrors = v
	}
	return out
}

func MergeResilienceSettings(d Document, in ResilienceSettings) error {
	if d == nil {
		return errors.New("invalid_resilience_settings")
	}
	if in == DefaultResilienceSettings() {
		delete(d, ResilienceSettingsKey)
		return nil
	}
	d[ResilienceSettingsKey] = map[string]any{
		"enabled":        in.Enabled,
		"retryTransient": in.RetryTransient,
		"notifyErrors":   in.NotifyErrors,
	}
	return nil
}

// PromptPrediction is deliberately opt-in. Missing settings, including old
// backups, never authorize an extra model request.
func PromptPrediction(d Document) bool {
	return Object(d[PromptPredictionKey])["enabled"] == true
}

func SetPromptPrediction(d Document, enabled bool) {
	if enabled {
		d[PromptPredictionKey] = map[string]any{"enabled": true}
	} else {
		delete(d, PromptPredictionKey)
	}
}

func ReadSidebarMenuSettings(d Document) SidebarMenuSettings {
	var out SidebarMenuSettings
	if d == nil {
		return out
	}
	obj := Object(d[SidebarMenuSettingsKey])
	if obj == nil {
		return out
	}
	out.Enabled, _ = obj["enabled"].(bool)
	return out
}

func MergeSidebarMenuSettings(d Document, in SidebarMenuSettings) error {
	if d == nil {
		return errors.New("invalid_sidebar_menu_settings")
	}
	if !in.Enabled {
		delete(d, SidebarMenuSettingsKey)
		return nil
	}
	d[SidebarMenuSettingsKey] = map[string]any{
		"enabled": true,
	}
	return nil
}

func IsProxyLoopback(target string) bool {
	u, err := url.Parse(target)
	return err == nil && proxyLoopbackHost(u.Hostname())
}

func SystemProxyForTarget(target string) string {
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" || proxyLoopbackHost(u.Hostname()) {
		return ""
	}
	// Leave environment proxy routing, including NO_PROXY, to net/http.
	name := strings.ToUpper(u.Scheme) + "_PROXY"
	if os.Getenv(name) != "" || os.Getenv(strings.ToLower(name)) != "" {
		return ""
	}
	return platformProxyForTarget(u)
}

func detectEnvProxy() SystemProxyInfo {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		candidate := raw
		if !strings.Contains(candidate, "://") {
			candidate = "http://" + candidate
		}
		if clean, err := ValidateProxyURL(candidate); err == nil && clean != "" {
			return SystemProxyInfo{URL: clean, Source: "env", Available: true}
		}
	}
	return SystemProxyInfo{}
}

func parseScutilProxyOutput(output string) SystemProxyInfo {
	return scutilProxyFor(output, nil)
}

func scutilProxyFor(output string, target *url.URL) SystemProxyInfo {
	values := make(map[string]string)
	depth := 0
	exceptions := false
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		opens := strings.Count(trimmed, "{")
		closes := strings.Count(trimmed, "}")
		if depth == 1 {
			exceptions = strings.HasPrefix(trimmed, "ExceptionsList :") && opens == 1
			if key, val, ok := strings.Cut(trimmed, ":"); ok && opens == 0 && closes == 0 {
				values[strings.TrimSpace(key)] = strings.TrimSpace(val)
			}
		} else if depth == 2 && exceptions && target != nil {
			if _, val, ok := strings.Cut(trimmed, ":"); ok {
				host := strings.ToLower(target.Hostname())
				pattern := strings.ToLower(strings.TrimSpace(val))
				_, network, err := net.ParseCIDR(pattern)
				if matchProxyOverride(pattern, host) || (err == nil && network.Contains(net.ParseIP(host))) {
					return SystemProxyInfo{}
				}
			}
		}
		depth += opens - closes
		if depth < 0 {
			depth = 0
		}
	}
	if target != nil {
		if values["ExcludeSimpleHostnames"] == "1" && !strings.ContainsAny(target.Hostname(), ".:") {
			return SystemProxyInfo{}
		}
		if target.Scheme == "https" {
			delete(values, "HTTPEnable")
		} else {
			delete(values, "HTTPSEnable")
		}
	}
	if values["HTTPEnable"] == "1" {
		if u := buildDetectedProxyURL("http", values["HTTPProxy"], values["HTTPPort"]); u != "" {
			return SystemProxyInfo{URL: u, Source: "scutil", Available: true}
		}
	}
	if values["HTTPSEnable"] == "1" {
		if u := buildDetectedProxyURL("http", values["HTTPSProxy"], values["HTTPSPort"]); u != "" {
			return SystemProxyInfo{URL: u, Source: "scutil", Available: true}
		}
	}
	if values["SOCKSEnable"] == "1" {
		if u := buildDetectedProxyURL("socks5", values["SOCKSProxy"], values["SOCKSPort"]); u != "" {
			return SystemProxyInfo{URL: u, Source: "scutil", Available: true}
		}
	}
	return SystemProxyInfo{}
}

func buildDetectedProxyURL(defaultScheme, host, port string) string {
	host = strings.TrimSpace(host)
	port = strings.TrimSpace(port)
	if host == "" {
		return ""
	}
	candidate := host
	if !strings.Contains(candidate, "://") {
		if port != "" && port != "0" {
			candidate = defaultScheme + "://" + net.JoinHostPort(host, port)
		} else {
			if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
				host = "[" + host + "]"
			}
			candidate = defaultScheme + "://" + host
		}
	}
	clean, err := ValidateProxyURL(candidate)
	if err != nil {
		return ""
	}
	return clean
}
