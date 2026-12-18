package extbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const LeaseSchemaVersion = 1

// PACOwnerKind classifies who currently owns an OS automatic proxy (PAC) URL.
type PACOwnerKind string

const (
	PACOwnerNone       PACOwnerKind = "none"
	PACOwnerSelf       PACOwnerKind = "self"
	PACOwnerSibling    PACOwnerKind = "sibling"
	PACOwnerThirdParty PACOwnerKind = "third_party"
)

// SiblingOwnerStatus describes a sibling Kimi Plus family app (e.g. KimiWork +)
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

// LeasePeer is reserved in schemaVersion=1 for future optional federated sharing.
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

// WriteSharedLease atomically persists the shared lease file while preserving
// schemaVersion=1 and any reserved peers entries.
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

// ClassifyPACURL determines whether raw belongs to the default KimiCode+
// profile, a known sibling Kimi Plus app, or an unrelated third-party PAC script.
func ClassifyPACURL(raw string, ownPort int, lease *SharedLease) PACClassification {
	return ClassifyPACURLWithProfile(KimiCodeProfile(), raw, ownPort, lease)
}

// ClassifyPACURLWithProfile determines whether raw belongs to profile, a known
// sibling Kimi Plus app, or an unrelated third-party PAC script.
func ClassifyPACURLWithProfile(profile Profile, raw string, ownPort int, lease *SharedLease) PACClassification {
	profile = profile.Normalize()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return PACClassification{Kind: PACOwnerNone}
	}
	path, port, ok := parseLoopbackPACURL(trimmed)
	if !ok {
		return PACClassification{Kind: PACOwnerThirdParty}
	}
	if profile.MatchesPACPath(path) {
		return PACClassification{
			Kind:           PACOwnerSelf,
			Port:           port,
			MatchesOwnPort: ownPort <= 0 || port == ownPort,
		}
	}
	for _, sib := range profile.Siblings {
		matched := false
		for _, candidate := range sib.AllPACPaths() {
			if strings.EqualFold(path, candidate) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		name := sib.AppName
		appID := sib.AppID
		if lease != nil && lease.Owner != nil && lease.Owner.AppID != "" && lease.Owner.AppID != profile.AppID {
			if strings.EqualFold(strings.TrimSpace(lease.Owner.PACURL), trimmed) || lease.Owner.AppID == sib.AppID {
				appID = lease.Owner.AppID
				if strings.TrimSpace(lease.Owner.AppName) != "" {
					name = lease.Owner.AppName
				}
			}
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
	if lease != nil && lease.Owner != nil && lease.Owner.AppID != "" && lease.Owner.AppID != profile.AppID {
		ownerURL := strings.TrimSpace(lease.Owner.PACURL)
		if ownerURL != "" && strings.EqualFold(ownerURL, trimmed) {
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
	return PACClassification{Kind: PACOwnerThirdParty}
}

// ProbeSiblingAlive performs a fast, read-only loopback probe against a
// sibling app's local extbridge listener to determine whether it is running.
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
	probeCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	client := &http.Client{
		Timeout: 600 * time.Millisecond,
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

func claimSharedLeaseOwnership(leasePath string, profile Profile, port int, pacURL string) {
	if strings.TrimSpace(leasePath) == "" {
		return
	}
	profile = profile.Normalize()
	lease, _ := ReadSharedLease(leasePath)
	lease.SchemaVersion = LeaseSchemaVersion
	lease.Owner = &LeaseOwner{
		AppID:       profile.AppID,
		AppName:     profile.AppName,
		Port:        port,
		PACURL:      pacURL,
		ModelPrefix: profile.ModelPrefix,
		PID:         os.Getpid(),
		UpdatedAt:   time.Now().UnixMilli(),
	}
	_ = WriteSharedLease(leasePath, lease)
}

func releaseSharedLeaseOwnership(leasePath string, profile Profile, clearOriginal bool) {
	if strings.TrimSpace(leasePath) == "" {
		return
	}
	profile = profile.Normalize()
	lease, ok := ReadSharedLease(leasePath)
	if !ok {
		return
	}
	// Never clear a lease currently owned by a sibling app.
	if lease.Owner != nil && lease.Owner.AppID != "" && lease.Owner.AppID != profile.AppID {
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

func saveOriginalProxy(path string, profile Profile, original SharedOriginalProxy) error {
	if path == "" {
		return errors.New("sysproxy_backup_failed")
	}
	lease, _ := ReadSharedLease(path)
	original.CapturedBy = profile.Normalize().AppID
	original.CapturedAt = time.Now().UnixMilli()
	lease.OriginalProxy = &original
	return WriteSharedLease(path, lease)
}

func (m *Manager) enrichSystemProxyWithLease(ctx context.Context, st SystemProxyStatus, port int) SystemProxyStatus {
	// Native multi-service inspection is richer than one configured URL.
	if st.OwnService || st.SiblingOwner != nil || st.ConflictPAC || st.CheckError != "" {
		return st
	}
	lease, hasLease := ReadSharedLease(m.sharedLeasePath())
	probe := m.opts.ProbeSiblingAlive
	if probe == nil {
		probe = ProbeSiblingAlive
	}

	if strings.TrimSpace(st.ConfiguredURL) != "" {
		cls := ClassifyPACURLWithProfile(m.profile, st.ConfiguredURL, port, &lease)
		switch cls.Kind {
		case PACOwnerSelf:
			st.Active = cls.MatchesOwnPort
		case PACOwnerSibling:
			st.Active = false
			st.SiblingOwner = cls.Sibling
			st.SiblingOwner.Alive = probe(ctx, cls.Sibling.PACURL, cls.Port)
		case PACOwnerThirdParty:
			st.Active = false
			st.ConflictPAC = true
			st.ConflictPACURL = st.ConfiguredURL
		}
		return st
	}

	if !st.Active && hasLease && lease.Owner != nil && lease.Owner.AppID != "" && lease.Owner.AppID != m.profile.AppID {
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

// Lock a stable sibling file, not the atomically replaced lease. Both apps
// hold it from the live ownership check until the OS and lease agree. Never
// queue a silent sync behind a user's authorization dialog.
func (m *Manager) lockPAC() (func(), error) {
	if m.opts.InspectSysProxy != nil && m.opts.SharedLeasePath == "" {
		return func() {}, nil // isolated platform adapter
	}
	path := m.sharedLeasePath()
	if path == "" {
		return nil, errors.New("sysproxy_unavailable")
	}
	dir := filepath.Dir(path)
	if ensureNotSymlink(dir) != nil || os.MkdirAll(dir, 0700) != nil || ensureNotSymlink(path+".lock") != nil {
		return nil, errors.New("sysproxy_unavailable")
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errors.New("sysproxy_unavailable")
	}
	if err := tryLockPAC(f.Fd()); err != nil {
		f.Close()
		return nil, errors.New("sysproxy_busy")
	}
	return func() { _ = f.Close() }, nil
}
