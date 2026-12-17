package extbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// AppID and AppName identify KimiWork + in the shared Kimi family
	// browser-extension coexistence lease.
	AppID   = "kimiwork-plus"
	AppName = "KimiWork +"

	// CanonicalPACPath is KimiWork +'s app-scoped PAC endpoint path so sibling
	// apps (such as KimiCode+) can identify ownership without ambiguity.
	CanonicalPACPath = "/kwp-extbridge.pac"
	// LegacyPACPath remains served for backward compatibility with existing
	// users and manual proxy rules configured before v1.2.1.
	LegacyPACPath = "/extbridge.pac"

	// Known sibling app identifiers in the Kimi Plus family.
	SiblingKimiCodeAppID   = "kimicode-plus"
	SiblingKimiCodeAppName = "KimiCode+"
	SiblingKimiCodePACPath = "/kcp-extbridge.pac"

	LeaseSchemaVersion = 1
)

// PACOwnerKind classifies who currently owns an OS automatic proxy (PAC) URL.
type PACOwnerKind string

const (
	PACOwnerNone       PACOwnerKind = "none"
	PACOwnerSelf       PACOwnerKind = "self"
	PACOwnerSibling    PACOwnerKind = "sibling"
	PACOwnerThirdParty PACOwnerKind = "third_party"
)

// SiblingOwnerStatus describes a sibling Kimi Plus family app (e.g. KimiCode+)
// that currently holds the OS browser-extension PAC takeover lease.
type SiblingOwnerStatus struct {
	AppID   string `json:"appId"`
	AppName string `json:"appName"`
	Port    int    `json:"port,omitempty"`
	PACURL  string `json:"pacUrl,omitempty"`
	Alive   bool   `json:"alive"`
}

// PACClassification is the result of classifying a configured OS PAC URL.
type PACClassification struct {
	Kind           PACOwnerKind
	Port           int
	MatchesOwnPort bool
	Sibling        *SiblingOwnerStatus
}

// LeaseOwner identifies the active holder of the shared browser-extension lease.
type LeaseOwner struct {
	AppID       string `json:"appId"`
	AppName     string `json:"appName"`
	Port        int    `json:"port"`
	PACURL      string `json:"pacUrl"`
	ModelPrefix string `json:"modelPrefix,omitempty"`
	PID         int    `json:"pid,omitempty"`
	UpdatedAt   int64  `json:"updatedAt,omitempty"`
}

// SharedOriginalProxy stores the true pre-Kimi-family OS PAC state so handing
// ownership between KimiWork + and KimiCode+ never loses or corrupts the user's
// original system proxy configuration.
type SharedOriginalProxy struct {
	CapturedBy     string                   `json:"capturedBy,omitempty"`
	CapturedAt     int64                    `json:"capturedAt,omitempty"`
	DarwinServices []darwinServicePACBackup `json:"darwinServices,omitempty"`
	WinHadURL      bool                     `json:"winHadUrl,omitempty"`
	WinPreviousURL string                   `json:"winPreviousUrl,omitempty"`
}

// LeasePeer is reserved in schemaVersion=1 for future federated model sharing.
type LeasePeer struct {
	AppID       string `json:"appId"`
	AppName     string `json:"appName"`
	Endpoint    string `json:"endpoint,omitempty"`
	ModelPrefix string `json:"modelPrefix,omitempty"`
	UpdatedAt   int64  `json:"updatedAt,omitempty"`
}

// SharedLease is the cross-app coordination record stored at
// ~/.kimi-plus/extbridge-lease.json (macOS/Linux) or
// %LOCALAPPDATA%\KimiPlus\extbridge-lease.json (Windows).
type SharedLease struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Owner         *LeaseOwner          `json:"owner,omitempty"`
	OriginalProxy *SharedOriginalProxy `json:"originalProxy,omitempty"`
	Peers         []LeasePeer          `json:"peers,omitempty"`
}

// DefaultSharedLeasePath returns the cross-app lease file path shared between
// KimiWork + and KimiCode+ for the current OS user.
func DefaultSharedLeasePath() string {
	if runtime.GOOS == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "KimiPlus", "extbridge-lease.json")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".kimi-plus", "extbridge-lease.json")
}

// ReadSharedLease loads the shared lease file if present and valid.
func ReadSharedLease(path string) (SharedLease, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return SharedLease{}, false
	}
	if err := ensureRegularFile(path); err != nil {
		return SharedLease{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return SharedLease{}, false
	}
	var out SharedLease
	if err := json.Unmarshal(raw, &out); err != nil {
		return SharedLease{}, false
	}
	return out, true
}

// WriteSharedLease atomically persists the shared lease file.
func WriteSharedLease(path string, lease SharedLease) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := ensureNotSymlink(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := ensureNotSymlink(path); err != nil {
		return err
	}
	if lease.SchemaVersion == 0 {
		lease.SchemaVersion = LeaseSchemaVersion
	}
	if lease.Peers == nil {
		lease.Peers = []LeasePeer{}
	}
	raw, err := json.MarshalIndent(lease, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, raw, 0o600)
}

func parseLoopbackPACURL(raw string) (path string, port int, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0, false
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return "", 0, false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "127.0.0.1" && host != "localhost" {
		return "", 0, false
	}
	portNum, err := strconv.Atoi(u.Port())
	if err != nil || portNum < 1024 || portNum > 65535 {
		return "", 0, false
	}
	return u.Path, portNum, true
}

// ClassifyPACURL determines whether raw belongs to KimiWork +, a known sibling
// Kimi Plus app (such as KimiCode+), or an unrelated third-party PAC script.
func ClassifyPACURL(raw string, ownPort int, lease *SharedLease) PACClassification {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return PACClassification{Kind: PACOwnerNone}
	}
	path, port, ok := parseLoopbackPACURL(trimmed)
	if !ok {
		return PACClassification{Kind: PACOwnerThirdParty}
	}
	if path == CanonicalPACPath {
		return PACClassification{
			Kind:           PACOwnerSelf,
			Port:           port,
			MatchesOwnPort: ownPort <= 0 || port == ownPort,
		}
	}
	if path == SiblingKimiCodePACPath {
		name := SiblingKimiCodeAppName
		appID := SiblingKimiCodeAppID
		if lease != nil && lease.Owner != nil && lease.Owner.AppID == SiblingKimiCodeAppID && strings.TrimSpace(lease.Owner.AppName) != "" {
			name = lease.Owner.AppName
		}
		return PACClassification{
			Kind: PACOwnerSibling,
			Port: port,
			Sibling: &SiblingOwnerStatus{
				AppID:   appID,
				AppName: name,
				Port:    port,
				PACURL:  trimmed,
			},
		}
	}
	if lease != nil && lease.Owner != nil && lease.Owner.AppID != "" && lease.Owner.AppID != AppID {
		ownerURL := strings.TrimSpace(lease.Owner.PACURL)
		if (ownerURL != "" && strings.EqualFold(ownerURL, trimmed)) ||
			(path == LegacyPACPath && lease.Owner.Port == port) {
			name := strings.TrimSpace(lease.Owner.AppName)
			if name == "" {
				name = lease.Owner.AppID
			}
			return PACClassification{
				Kind: PACOwnerSibling,
				Port: port,
				Sibling: &SiblingOwnerStatus{
					AppID:   lease.Owner.AppID,
					AppName: name,
					Port:    port,
					PACURL:  trimmed,
				},
			}
		}
	}
	if path == LegacyPACPath {
		return PACClassification{
			Kind:           PACOwnerSelf,
			Port:           port,
			MatchesOwnPort: ownPort <= 0 || port == ownPort,
		}
	}
	return PACClassification{Kind: PACOwnerThirdParty}
}

// ProbeSiblingAlive performs a fast, read-only loopback probe against a
// sibling app's local extbridge listener to determine whether it is currently
// running.
func ProbeSiblingAlive(ctx context.Context, pacURL string, port int) bool {
	if port < 1024 || port > 65535 {
		if _, parsedPort, ok := parseLoopbackPACURL(pacURL); ok {
			port = parsedPort
		} else {
			return false
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	client := &http.Client{
		Timeout: 350 * time.Millisecond,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
	healthURL := "http://127.0.0.1:" + strconv.Itoa(port) + "/health"
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, healthURL, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func claimSharedLeaseOwnership(leasePath string, port int, pacURL string) {
	if strings.TrimSpace(leasePath) == "" {
		return
	}
	lease, _ := ReadSharedLease(leasePath)
	lease.SchemaVersion = LeaseSchemaVersion
	lease.Owner = &LeaseOwner{
		AppID:       AppID,
		AppName:     AppName,
		Port:        port,
		PACURL:      pacURL,
		ModelPrefix: ModelPrefix,
		PID:         os.Getpid(),
		UpdatedAt:   time.Now().UnixMilli(),
	}
	_ = WriteSharedLease(leasePath, lease)
}

func releaseSharedLeaseOwnership(leasePath string, clearOriginal bool) {
	if strings.TrimSpace(leasePath) == "" {
		return
	}
	lease, ok := ReadSharedLease(leasePath)
	if !ok {
		return
	}
	// Never clear a lease currently owned by a sibling app.
	if lease.Owner != nil && lease.Owner.AppID != "" && lease.Owner.AppID != AppID {
		return
	}
	lease.Owner = nil
	if clearOriginal {
		lease.OriginalProxy = nil
	}
	if lease.Owner == nil && lease.OriginalProxy == nil && len(lease.Peers) == 0 {
		if err := ensureNotSymlink(leasePath); err == nil {
			_ = os.Remove(leasePath)
		}
		return
	}
	_ = WriteSharedLease(leasePath, lease)
}

func ensureSharedOriginalWinBackup(leasePath string, hadURL bool, prevURL string) {
	if strings.TrimSpace(leasePath) == "" {
		return
	}
	lease, _ := ReadSharedLease(leasePath)
	if lease.OriginalProxy != nil {
		return
	}
	lease.SchemaVersion = LeaseSchemaVersion
	lease.OriginalProxy = &SharedOriginalProxy{
		CapturedBy:     AppID,
		CapturedAt:     time.Now().UnixMilli(),
		WinHadURL:      hadURL,
		WinPreviousURL: prevURL,
	}
	_ = WriteSharedLease(leasePath, lease)
}

func ensureSharedOriginalDarwinBackup(leasePath string, services []darwinServicePACBackup) {
	if strings.TrimSpace(leasePath) == "" || len(services) == 0 {
		return
	}
	lease, _ := ReadSharedLease(leasePath)
	if lease.OriginalProxy != nil && len(lease.OriginalProxy.DarwinServices) > 0 {
		return
	}
	lease.SchemaVersion = LeaseSchemaVersion
	if lease.OriginalProxy == nil {
		lease.OriginalProxy = &SharedOriginalProxy{
			CapturedBy: AppID,
			CapturedAt: time.Now().UnixMilli(),
		}
	}
	lease.OriginalProxy.DarwinServices = append([]darwinServicePACBackup(nil), services...)
	_ = WriteSharedLease(leasePath, lease)
}

func (m *Manager) enrichSystemProxyWithLease(ctx context.Context, st SystemProxyStatus, port int) SystemProxyStatus {
	lease, hasLease := ReadSharedLease(m.sharedLeasePath())
	probe := m.opts.ProbeSiblingAlive
	if probe == nil {
		probe = ProbeSiblingAlive
	}

	if strings.TrimSpace(st.ConfiguredURL) != "" {
		cls := ClassifyPACURL(st.ConfiguredURL, port, &lease)
		switch cls.Kind {
		case PACOwnerSelf:
			st.Active = cls.MatchesOwnPort
			st.ConflictPAC = false
			st.ConflictPACURL = ""
			st.SiblingOwner = nil
		case PACOwnerSibling:
			st.Active = false
			st.ConflictPAC = false
			st.ConflictPACURL = ""
			sib := *cls.Sibling
			if st.SiblingOwner != nil && st.SiblingOwner.AppID == sib.AppID {
				sib.Alive = st.SiblingOwner.Alive
			} else {
				sib.Alive = probe(ctx, sib.PACURL, sib.Port)
			}
			st.SiblingOwner = &sib
		case PACOwnerThirdParty:
			st.Active = false
			st.ConflictPAC = true
			st.ConflictPACURL = st.ConfiguredURL
			st.SiblingOwner = nil
		}
		return st
	}

	if st.SiblingOwner == nil && !st.Active && !st.ConflictPAC && hasLease && lease.Owner != nil && lease.Owner.AppID != "" && lease.Owner.AppID != AppID {
		if probe(ctx, lease.Owner.PACURL, lease.Owner.Port) {
			name := strings.TrimSpace(lease.Owner.AppName)
			if name == "" {
				name = lease.Owner.AppID
			}
			st.SiblingOwner = &SiblingOwnerStatus{
				AppID:   lease.Owner.AppID,
				AppName: name,
				Port:    lease.Owner.Port,
				PACURL:  lease.Owner.PACURL,
				Alive:   true,
			}
		}
	}
	return st
}

