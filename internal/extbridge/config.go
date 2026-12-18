package extbridge

const (
	// TargetHost is the sole domain this local CA and MITM relay inspect.
	// X.509 NameConstraints enforce this at the browser and OS verifier level
	// so the CA can never sign valid certificates for any other site.
	TargetHost = "agent-gw.kimi.com"

	// MaxChatBodyBytes caps /coding/v1/chat/completions payloads (supports screenshots/images).
	MaxChatBodyBytes = 20 << 20

	// ModelSyncAll injects every configured gateway model into the browser extension.
	ModelSyncAll = "all"
	// ModelSyncSelected injects only the models explicitly selected in SelectedModelIDs.
	ModelSyncSelected = "selected"
)

// Config holds persisted user settings for the browser extension bridge.
type Config struct {
	Enabled              bool     `json:"enabled"`
	Port                 int      `json:"port"`
	TargetModelID        string   `json:"targetModelId"`
	DefaultModelID       string   `json:"defaultModelId,omitempty"`
	OverrideQuickActions bool     `json:"overrideQuickActions"`
	OverrideOfficial     bool     `json:"overrideOfficial"`
	InjectModels         bool     `json:"injectModels"`
	HideOfficialModels   bool     `json:"hideOfficialModels,omitempty"`
	ModelSyncMode        string   `json:"modelSyncMode,omitempty"`
	SelectedModelIDs     []string `json:"selectedModelIds,omitempty"`
	AutoSystemProxy      bool     `json:"autoSystemProxy"`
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
