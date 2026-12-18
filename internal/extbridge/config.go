package extbridge

const (
	// TargetHost is the sole domain this local CA and MITM relay inspect.
	// X.509 NameConstraints enforce this at the browser and OS verifier level
	// so the CA can never sign valid certificates for any other site.
	TargetHost = "agent-gw.kimi.com"

	// MaxChatBodyBytes caps /coding/v1/chat/completions payloads (supports screenshots/images).
	MaxChatBodyBytes = 20 << 20
)

// Config holds persisted user settings for the browser extension bridge.
type Config struct {
	Enabled              bool   `json:"enabled"`
	Port                 int    `json:"port"`
	TargetModelID        string `json:"targetModelId"`
	OverrideQuickActions bool   `json:"overrideQuickActions"`
	OverrideOfficial     bool   `json:"overrideOfficial"`
	InjectModels         bool   `json:"injectModels"`
	AutoSystemProxy      bool   `json:"autoSystemProxy"`
}

// DefaultConfig returns the safe initial settings for the default KimiCode+ profile.
func DefaultConfig() Config {
	return KimiCodeProfile().DefaultConfig()
}

// NormalizeConfig clamps invalid port numbers to the default profile's port
// while keeping all explicit user toggles intact.
func NormalizeConfig(cfg Config) Config {
	return KimiCodeProfile().NormalizeConfig(cfg)
}
