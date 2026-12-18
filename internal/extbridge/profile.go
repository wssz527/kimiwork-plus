package extbridge

import "strings"

// SiblingProfile identifies another Kimi Plus family application that shares
// the cross-app browser-extension coexistence lease.
type SiblingProfile struct {
	AppID            string
	AppName          string
	CanonicalPACPath string
	LegacyPACPaths   []string
}

// AllPACPaths returns every loopback PAC path recognized for this sibling app.
func (s SiblingProfile) AllPACPaths() []string {
	out := make([]string, 0, 1+len(s.LegacyPACPaths))
	if p := strings.TrimSpace(s.CanonicalPACPath); p != "" {
		out = append(out, p)
	}
	for _, p := range s.LegacyPACPaths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Profile parameterizes all app-specific identity, PAC paths, CA metadata, and
// sibling coexistence rules so KimiCode+ and KimiWork + share the exact same
// zero-dependency extbridge implementation.
type Profile struct {
	AppID               string
	AppName             string
	DefaultPort         int
	CanonicalPACPath    string
	LegacyPACPaths      []string
	ModelPrefix         string
	SelfTestHeader      string
	SelfTestOrigin      string
	ErrorType           string
	CACommonName        string
	CAOrganization      string
	TempPrefix          string
	MaxChatBodyBytes    int64
	ModelCollisionTag   string
	ModelDefaultDesc    string
	ModelProviderSuffix string
	Siblings            []SiblingProfile
}

// KimiCodeProfile returns the canonical browser extension bridge profile for KimiCode+.
func KimiCodeProfile() Profile {
	return Profile{
		AppID:               "kimicode-plus",
		AppName:             "KimiCode+",
		DefaultPort:         28767,
		CanonicalPACPath:    "/kcp-extbridge.pac",
		ModelPrefix:         "kcp/",
		SelfTestHeader:      "X-KCP-Self-Test",
		SelfTestOrigin:      "chrome-extension://kimicode-self-test",
		ErrorType:           "kimicode_ext_bridge_error",
		CACommonName:        "KimiCode+ Local Extension CA",
		CAOrganization:      "KimiCode+ Local",
		TempPrefix:          "kcp-",
		MaxChatBodyBytes:    MaxChatBodyBytes,
		ModelCollisionTag:   " (KCP)",
		ModelDefaultDesc:    "KimiCode+ 本机桥接",
		ModelProviderSuffix: " · KimiCode+",
		Siblings: []SiblingProfile{
			{
				AppID:            "kimiwork-plus",
				AppName:          "KimiWork +",
				CanonicalPACPath: "/kwp-extbridge.pac",
				LegacyPACPaths:   []string{"/extbridge.pac"},
			},
		},
	}
}

// KimiWorkProfile returns the canonical browser extension bridge profile for KimiWork +.
func KimiWorkProfile() Profile {
	return Profile{
		AppID:               "kimiwork-plus",
		AppName:             "KimiWork +",
		DefaultPort:         28766,
		CanonicalPACPath:    "/kwp-extbridge.pac",
		LegacyPACPaths:      []string{"/extbridge.pac"},
		ModelPrefix:         "kwp/",
		SelfTestHeader:      "X-KimiWork-ExtBridge-SelfTest",
		SelfTestOrigin:      "chrome-extension://kimiwork-self-test",
		ErrorType:           "kimiwork_ext_bridge_error",
		CACommonName:        "KimiWork+ Local Extension CA",
		CAOrganization:      "KimiWork+ Local",
		TempPrefix:          "kwp-",
		MaxChatBodyBytes:    MaxChatBodyBytes,
		ModelCollisionTag:   " (网关)",
		ModelDefaultDesc:    "KimiWork + 本机网关",
		ModelProviderSuffix: " · 本机网关",
		Siblings: []SiblingProfile{
			{
				AppID:            "kimicode-plus",
				AppName:          "KimiCode+",
				CanonicalPACPath: "/kcp-extbridge.pac",
			},
		},
	}
}

// Normalize fills omitted fields using KimiCodeProfile defaults so zero-value
// Options.Profile remains valid while explicit profiles keep every field intact.
func (p Profile) Normalize() Profile {
	def := KimiCodeProfile()
	if strings.TrimSpace(p.AppID) == "" {
		return def
	}
	if strings.TrimSpace(p.AppName) == "" {
		p.AppName = p.AppID
	}
	if p.DefaultPort < 1024 || p.DefaultPort > 65535 {
		p.DefaultPort = def.DefaultPort
	}
	if strings.TrimSpace(p.CanonicalPACPath) == "" {
		p.CanonicalPACPath = def.CanonicalPACPath
	}
	if strings.TrimSpace(p.ModelPrefix) == "" {
		p.ModelPrefix = def.ModelPrefix
	}
	if strings.TrimSpace(p.SelfTestHeader) == "" {
		p.SelfTestHeader = def.SelfTestHeader
	}
	if strings.TrimSpace(p.SelfTestOrigin) == "" {
		p.SelfTestOrigin = def.SelfTestOrigin
	}
	if strings.TrimSpace(p.ErrorType) == "" {
		p.ErrorType = def.ErrorType
	}
	if strings.TrimSpace(p.CACommonName) == "" {
		p.CACommonName = p.AppName + " Local Extension CA"
	}
	if strings.TrimSpace(p.CAOrganization) == "" {
		p.CAOrganization = p.AppName + " Local"
	}
	if strings.TrimSpace(p.TempPrefix) == "" {
		p.TempPrefix = def.TempPrefix
	}
	if p.MaxChatBodyBytes <= 0 {
		p.MaxChatBodyBytes = MaxChatBodyBytes
	}
	if p.ModelCollisionTag == "" {
		p.ModelCollisionTag = def.ModelCollisionTag
	}
	if p.ModelDefaultDesc == "" {
		p.ModelDefaultDesc = p.AppName + " 本机桥接"
	}
	if p.ModelProviderSuffix == "" {
		p.ModelProviderSuffix = " · " + p.AppName
	}
	return p
}

// AllPACPaths returns the canonical PAC path followed by any legacy PAC paths.
func (p Profile) AllPACPaths() []string {
	p = p.Normalize()
	out := make([]string, 0, 1+len(p.LegacyPACPaths))
	out = append(out, p.CanonicalPACPath)
	for _, legacy := range p.LegacyPACPaths {
		if trimmed := strings.TrimSpace(legacy); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// MatchesPACPath reports whether urlPath matches this profile's canonical or
// legacy PAC endpoint path.
func (p Profile) MatchesPACPath(urlPath string) bool {
	for _, candidate := range p.AllPACPaths() {
		if strings.EqualFold(urlPath, candidate) {
			return true
		}
	}
	return false
}

// DefaultConfig returns the safe initial settings for this profile.
func (p Profile) DefaultConfig() Config {
	p = p.Normalize()
	return Config{
		Enabled:              false,
		Port:                 p.DefaultPort,
		TargetModelID:        "",
		DefaultModelID:       "",
		OverrideQuickActions: false,
		OverrideOfficial:     false,
		InjectModels:         true,
		HideOfficialModels:   false,
		ModelSyncMode:        ModelSyncAll,
		SelectedModelIDs:     nil,
		AutoSystemProxy:      true,
	}
}

// NormalizeConfig clamps invalid ports to p.DefaultPort while preserving toggles.
func (p Profile) NormalizeConfig(cfg Config) Config {
	p = p.Normalize()
	if cfg.Port < 1024 || cfg.Port > 65535 {
		cfg.Port = p.DefaultPort
	}
	cfg.TargetModelID = strings.TrimSpace(cfg.TargetModelID)
	cfg.DefaultModelID = strings.TrimSpace(cfg.DefaultModelID)
	if strings.EqualFold(strings.TrimSpace(cfg.ModelSyncMode), ModelSyncSelected) {
		cfg.ModelSyncMode = ModelSyncSelected
	} else {
		cfg.ModelSyncMode = ModelSyncAll
	}
	if len(cfg.SelectedModelIDs) > 0 {
		seen := make(map[string]struct{}, len(cfg.SelectedModelIDs))
		clean := make([]string, 0, len(cfg.SelectedModelIDs))
		for _, id := range cfg.SelectedModelIDs {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" {
				continue
			}
			if _, dup := seen[trimmed]; dup {
				continue
			}
			seen[trimmed] = struct{}{}
			clean = append(clean, trimmed)
		}
		cfg.SelectedModelIDs = clean
	} else {
		cfg.SelectedModelIDs = nil
	}
	return cfg
}

// ClassifyPACURL classifies raw relative to this profile and its siblings.
func (p Profile) ClassifyPACURL(raw string, ownPort int, lease *SharedLease) PACClassification {
	return ClassifyPACURLWithProfile(p, raw, ownPort, lease)
}

// IsOurPACURL reports whether raw points to one of this profile's PAC endpoints.
func (p Profile) IsOurPACURL(raw string, expectedPort int) bool {
	return IsOurPACURLWithProfile(p, raw, expectedPort)
}
