package extbridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	trustCacheTTL                  = 15 * time.Second
	sysProxyCacheTTL               = 5 * time.Second
	maxModelsBodyBytes             = 4 << 20
	extensionModelsCacheTTLSeconds = 5
	upstreamModelsCacheTTL         = 60 * time.Second
	maxUpstreamModelsCacheEntries  = 8
)

type upstreamModelsCacheEntry struct {
	headers   http.Header
	body      []byte
	expiresAt time.Time
}

// GatewayModel describes a configured Kimi Code model exposed to the official
// Kimi Chrome/Edge browser extension under the kcp/ prefix.
type GatewayModel struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"displayName"`
	ProviderLabel    string   `json:"providerLabel,omitempty"`
	Protocol         string   `json:"protocol,omitempty"`
	ContextWindow    int      `json:"contextWindow,omitempty"`
	SupportedEfforts []string `json:"supportedEfforts,omitempty"`
	DefaultEffort    string   `json:"defaultEffort,omitempty"`
	Reasoning        bool     `json:"reasoning,omitempty"`
	IsKimiCode       bool     `json:"isKimiCode,omitempty"`
}

// Options configures a Manager instance.
type Options struct {
	Profile           Profile
	StateDir          string
	ChatHandler       func(w http.ResponseWriter, r *http.Request, modelID string)
	ListModels        func(ctx context.Context) []GatewayModel
	UpstreamTransport func() *http.Transport
	// TargetOrigin overrides "https://agent-gw.kimi.com" in unit tests.
	TargetOrigin        string
	VerifyTrust         func(ctx context.Context, caCertPath string, leafPEM []byte, sha1Hex string) (bool, error)
	InstallTrust        func(ctx context.Context, caCertPath string) error
	UninstallTrust      func(ctx context.Context, caCertPath, sha1Hex string) error
	DetectChain         func(ctx context.Context, selfPort int) SystemProxyChain
	InspectSysProxy     func(ctx context.Context, port int) SystemProxyStatus
	ApplySysProxy       func(ctx context.Context, stateDir, pacURL string) error
	RestoreSysProxy     func(ctx context.Context, stateDir string, port int) error
	InstallAndApply     func(ctx context.Context, caCertPath, stateDir, pacURL string) (bool, error)
	RestoreAndUninstall func(ctx context.Context, caCertPath, sha1Hex, stateDir string, port int) error
	SilentSysProxy      *bool
	// SharedLeasePath overrides the cross-app lease file path in unit tests.
	SharedLeasePath string
	// ProbeSiblingAlive overrides the loopback sibling liveness check in unit tests.
	ProbeSiblingAlive func(ctx context.Context, pacURL string, port int) bool
	// OnModelsSynced is invoked asynchronously when a real browser extension
	// fetches /coding/v1/models and advances the observed sync revision.
	OnModelsSynced func()
}

// Status reports the live runtime, certificate, and OS proxy state of the relay.
type Status struct {
	Running             bool              `json:"running"`
	ListenAddr          string            `json:"listenAddr,omitempty"`
	Port                int               `json:"port"`
	PACURL              string            `json:"pacUrl,omitempty"`
	TargetHost          string            `json:"targetHost"`
	Cert                CertInfo          `json:"cert"`
	SystemProxy         SystemProxyStatus `json:"systemProxy"`
	InterceptedRequests int64             `json:"interceptedRequests"`
	PassthroughRequests int64             `json:"passthroughRequests"`
	LastModel           string            `json:"lastModel,omitempty"`
	LastError           string            `json:"lastError,omitempty"`
	LastAt              int64             `json:"lastAt,omitempty"`
	ModelsConfigRev     int64             `json:"modelsConfigRev"`
	ModelsSyncedRev     int64             `json:"modelsSyncedRev"`
	ModelsSyncedAt      int64             `json:"modelsSyncedAt,omitempty"`
}

// SelfTestResult summarizes a live end-to-end CONNECT + TLS + /models probe.
type SelfTestResult struct {
	OK                 bool   `json:"ok"`
	ProxyRunning       bool   `json:"proxyRunning"`
	CertExists         bool   `json:"certExists"`
	CertTrusted        bool   `json:"certTrusted"`
	TLSHandshakeOK     bool   `json:"tlsHandshakeOk"`
	ModelsEndpointOK   bool   `json:"modelsEndpointOk"`
	InjectedModelCount int    `json:"injectedModelCount"`
	ListenAddr         string `json:"listenAddr,omitempty"`
	Error              string `json:"error,omitempty"`
	DurationMS         int64  `json:"durationMs"`
}

// Manager runs the optional local HTTP CONNECT relay for the official Kimi
// browser extension. Only TargetHost (agent-gw.kimi.com) is TLS-terminated;
// all other domains pass through blindly as TCP tunnels.
type Manager struct {
	profile       Profile
	opts          Options
	ca            *caStore
	targetOrigin  string
	selfTestNonce string
	defaultTrans  *http.Transport

	mu            sync.Mutex
	cfg           Config
	running       bool
	listenAddr    string
	listenPort    int
	server        *http.Server
	listener      net.Listener
	trustChecked  time.Time
	trustValue    bool
	trustError    string
	trustCertSHA1 string

	sysProxyChecked time.Time
	sysProxyPort    int
	sysProxyValue   SystemProxyStatus

	connsMu sync.Mutex
	conns   map[net.Conn]struct{}

	intercepted     atomic.Int64
	passthrough     atomic.Int64
	modelsConfigRev atomic.Int64

	telemetryMu     sync.RWMutex
	lastModel       string
	lastError       string
	lastAt          int64
	modelsSyncedRev int64
	modelsSyncedAt  int64

	modelsCacheMu sync.Mutex
	modelsCache   map[string]upstreamModelsCacheEntry
}

// NewManager creates an idle extension bridge Manager. Call Configure to start.
func NewManager(opts Options) *Manager {
	profile := opts.Profile.Normalize()
	origin := strings.TrimRight(strings.TrimSpace(opts.TargetOrigin), "/")
	if origin == "" {
		origin = "https://" + TargetHost
	}
	nonceBytes := make([]byte, 16)
	_, _ = rand.Read(nonceBytes)
	m := &Manager{
		profile:       profile,
		opts:          opts,
		ca:            newCAStore(opts.StateDir, profile),
		targetOrigin:  origin,
		selfTestNonce: hex.EncodeToString(nonceBytes),
		cfg:           profile.DefaultConfig(),
		conns:         make(map[net.Conn]struct{}),
	}
	m.modelsConfigRev.Store(1)
	// Direct dial (Proxy: nil) prevents both self-loops and indirect
	// Clash/Mihomo/ZeroOmega -> extbridge -> Clash loops for agent-gw.kimi.com.
	m.defaultTrans = &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return m
}

// Profile returns the normalized app profile bound to this Manager.
func (m *Manager) Profile() Profile {
	return m.profile
}

// PACScript returns the live Proxy Auto-Config script for the relay, chaining
// any active OS manual proxy (and bypass rules) for non-target hosts.
func (m *Manager) PACScript(ctx context.Context) string {
	running, _, port := m.currentListen()
	if port == 0 {
		port = m.currentConfig().Port
	}
	if port == 0 {
		port = m.profile.DefaultPort
	}
	chain := m.detectChain(ctx, port)
	return PACScriptWithChain(port, running, chain)
}

func (m *Manager) detectChain(ctx context.Context, selfPort int) SystemProxyChain {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.opts.DetectChain != nil {
		return sanitizeChain(m.opts.DetectChain(ctx, selfPort), selfPort)
	}
	return detectSystemProxyChain(ctx, selfPort)
}

func (m *Manager) isSilentSysProxy() bool {
	if m.opts.SilentSysProxy != nil {
		return *m.opts.SilentSysProxy
	}
	return systemProxySilentLifecycle()
}

func cloneConfig(cfg Config) Config {
	if len(cfg.SelectedModelIDs) > 0 {
		cfg.SelectedModelIDs = append([]string(nil), cfg.SelectedModelIDs...)
	} else {
		cfg.SelectedModelIDs = nil
	}
	return cfg
}

func modelsCatalogConfigEqual(a, b Config) bool {
	if a.Enabled != b.Enabled ||
		a.InjectModels != b.InjectModels ||
		a.HideOfficialModels != b.HideOfficialModels ||
		a.ModelSyncMode != b.ModelSyncMode ||
		a.OverrideOfficial != b.OverrideOfficial ||
		a.DefaultModelID != b.DefaultModelID ||
		a.TargetModelID != b.TargetModelID ||
		len(a.SelectedModelIDs) != len(b.SelectedModelIDs) {
		return false
	}
	for i := range a.SelectedModelIDs {
		if a.SelectedModelIDs[i] != b.SelectedModelIDs[i] {
			return false
		}
	}
	return true
}

// BumpModelsConfigRev marks the exposed gateway model catalog as changed so the
// UI reports pending sync until the browser extension refreshes /coding/v1/models.
func (m *Manager) BumpModelsConfigRev() {
	m.mu.Lock()
	enabled := m.cfg.Enabled
	m.mu.Unlock()
	if enabled {
		m.modelsConfigRev.Add(1)
	}
}

func (m *Manager) resetModelsSyncStateLocked() {
	m.telemetryMu.Lock()
	m.modelsSyncedRev = 0
	m.modelsSyncedAt = 0
	m.telemetryMu.Unlock()
}

func (m *Manager) recordModelsSynced(rev int64) {
	now := time.Now().Unix()
	m.mu.Lock()
	if !m.cfg.Enabled {
		m.mu.Unlock()
		return
	}
	m.telemetryMu.Lock()
	changed := m.modelsSyncedAt == 0 || rev > m.modelsSyncedRev
	if rev > m.modelsSyncedRev {
		m.modelsSyncedRev = rev
	}
	m.modelsSyncedAt = now
	m.telemetryMu.Unlock()
	m.mu.Unlock()
	if changed && m.opts.OnModelsSynced != nil {
		go m.opts.OnModelsSynced()
	}
}

// Configure applies updated Config. When enabled on the same port, routing
// options update live without restarting the listener.
func (m *Manager) Configure(cfg Config) error {
	cfg = m.profile.NormalizeConfig(cloneConfig(cfg))
	if cfg.Port < 1024 || cfg.Port > 65535 {
		return errors.New("invalid_ext_bridge_port")
	}

	m.mu.Lock()
	prevCfg := m.cfg
	catalogChanged := !modelsCatalogConfigEqual(prevCfg, cfg)
	if !cfg.Enabled {
		m.cfg = cloneConfig(cfg)
		if catalogChanged {
			m.modelsConfigRev.Add(1)
		}
		m.resetModelsSyncStateLocked()
		srv, ln := m.detachLocked()
		m.mu.Unlock()
		m.shutdownServer(srv, ln)
		return nil
	}

	if m.running && m.listenPort == cfg.Port {
		m.cfg = cloneConfig(cfg)
		if catalogChanged {
			m.modelsConfigRev.Add(1)
		}
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	if _, _, _, err := m.ca.ensureCA(); err != nil {
		return err
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", cfg.Port))
	if err != nil {
		return errors.New("ext_bridge_port_in_use")
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(m.handleProxy),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	m.mu.Lock()
	oldSrv, oldLn := m.detachLocked()
	catalogChanged = !modelsCatalogConfigEqual(m.cfg, cfg)
	m.cfg = cloneConfig(cfg)
	if catalogChanged || !prevCfg.Enabled {
		m.modelsConfigRev.Add(1)
	}
	m.running = true
	m.listenAddr = ln.Addr().String()
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		m.listenPort = tcp.Port
	} else {
		m.listenPort = cfg.Port
	}
	m.server = srv
	m.listener = ln
	m.mu.Unlock()

	m.shutdownServer(oldSrv, oldLn)
	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// Close shuts down the listener and any active hijacked tunnels. On platforms
// that support silent per-user PAC cleanup (Windows HKCU), it also restores
// AutoConfigURL when live OS PAC belongs to KimiCode+ (never touching a sibling).
func (m *Manager) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := m.StopAndRestoreIfSelf(ctx, true)
	if m.defaultTrans != nil {
		m.defaultTrans.CloseIdleConnections()
	}
	return err
}

// StopAndRestoreIfSelf never prompts during background pauses. An explicit
// disable still stops the listener if the user cancels system cleanup.
func (m *Manager) StopAndRestoreIfSelf(ctx context.Context, silentOnly bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var err error
	if !silentOnly || m.isSilentSysProxy() {
		_, err = m.RestoreSystemProxy(ctx)
	}
	cfg := m.currentConfig()
	cfg.Enabled = false
	return errors.Join(err, m.Configure(cfg))
}

func (m *Manager) detachLocked() (*http.Server, net.Listener) {
	srv := m.server
	ln := m.listener
	m.running = false
	m.listenAddr = ""
	m.listenPort = 0
	m.server = nil
	m.listener = nil
	return srv, ln
}

func (m *Manager) shutdownServer(srv *http.Server, ln net.Listener) {
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	m.closeAllConns()
}

func (m *Manager) currentConfig() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneConfig(m.cfg)
}

func (m *Manager) currentListen() (bool, string, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running, m.listenAddr, m.listenPort
}

// ListenPort returns the active listener port without probing OS trust or
// system proxy state. Returns 0 when the relay is not currently listening.
func (m *Manager) ListenPort() int {
	running, _, port := m.currentListen()
	if !running {
		return 0
	}
	return port
}

// Status returns runtime, certificate, and telemetry state. Trust checks are
// cached briefly so frequent UI state polls do not spawn OS tools every second.
func (m *Manager) Status(ctx context.Context) Status {
	running, addr, port := m.currentListen()
	cfg := m.currentConfig()
	if port == 0 {
		port = cfg.Port
	}
	if port == 0 {
		port = m.profile.DefaultPort
	}
	cert := m.certInfo(ctx, false)
	sysProxy := m.sysProxyInfo(ctx, port, false)
	m.telemetryMu.RLock()
	lastModel := m.lastModel
	lastErr := m.lastError
	lastAt := m.lastAt
	syncedRev := m.modelsSyncedRev
	syncedAt := m.modelsSyncedAt
	m.telemetryMu.RUnlock()

	pacURL := ""
	if running && addr != "" {
		pacURL = "http://" + addr + m.profile.CanonicalPACPath
	}
	return Status{
		Running:             running,
		ListenAddr:          addr,
		Port:                port,
		PACURL:              pacURL,
		TargetHost:          TargetHost,
		Cert:                cert,
		SystemProxy:         sysProxy,
		InterceptedRequests: m.intercepted.Load(),
		PassthroughRequests: m.passthrough.Load(),
		LastModel:           lastModel,
		LastError:           lastErr,
		LastAt:              lastAt,
		ModelsConfigRev:     m.modelsConfigRev.Load(),
		ModelsSyncedRev:     syncedRev,
		ModelsSyncedAt:      syncedAt,
	}
}

// SyncSilentSystemProxy applies or restores OS PAC silently on platforms that
// require no elevation prompt (Windows HKCU). On macOS it is a no-op so startup
// or background sync never pops an unexpected password dialog.
func (m *Manager) SyncSilentSystemProxy(ctx context.Context) {
	if !m.isSilentSysProxy() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	unlock, err := m.lockPAC()
	if err != nil {
		return
	}
	defer unlock()
	_ = m.syncProxy(ctx)
}

func (m *Manager) ownsProxy(st SystemProxyStatus) bool {
	return st.OwnService || st.SiblingOwner == nil && !st.ConflictPAC && (st.Active || m.isOwnConfiguredPAC(st.ConfiguredURL))
}

// Ordinary edits and startup yield to other apps. Only takeover may switch owners.
func (m *Manager) syncProxy(ctx context.Context) error {
	running, addr, port := m.currentListen()
	cfg := m.currentConfig()
	if port == 0 {
		port = cfg.Port
	}
	st := m.sysProxyInfo(ctx, port, true)
	if st.CheckError != "" {
		return errors.New(st.CheckError)
	}
	if !running || !cfg.Enabled || !cfg.AutoSystemProxy {
		if !m.ownsProxy(st) {
			return nil
		}
		defer m.invalidateSysProxyCache()
		return m.runRestoreSysProxy(ctx, port)
	}
	if st.Active || st.SiblingOwner != nil || st.ConflictPAC {
		return nil
	}
	if !m.certInfo(ctx, true).Trusted {
		if m.ownsProxy(st) {
			return errors.New("cert_not_trusted")
		}
		return nil
	}
	defer m.invalidateSysProxyCache()
	return m.runApplySysProxy(ctx, "http://"+addr+m.profile.CanonicalPACPath)
}

// EditMode separates ordinary saves and activation from an explicit switch
// away from a sibling app. Only the switch action can replace its PAC.
type EditMode uint8

const (
	SaveSettings EditMode = iota
	EnableOrDisable
	SwitchOwner
)

// Only an explicit switch can replace a sibling detected again at write time.
type handoverKey struct{}

func handoverAllowed(ctx context.Context) bool {
	allowed, _ := ctx.Value(handoverKey{}).(bool)
	return allowed
}

// CommitSettings checks the listener before persisting, and only changes the
// system PAC after the store accepts the edit. The undo callback must restore
// the old revision without overwriting a concurrent edit.
func (m *Manager) CommitSettings(ctx context.Context, cfg Config, mode EditMode, persist func() (undo func() error, err error)) (TakeoverResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	prev := m.currentConfig()
	takeover := mode != SaveSettings
	changeProxy := takeover || prev.Port != cfg.Port || prev.Enabled != cfg.Enabled || prev.AutoSystemProxy != cfg.AutoSystemProxy
	if changeProxy {
		unlock, err := m.lockPAC()
		if err != nil {
			return TakeoverResult{}, err
		}
		defer unlock()
	}
	// Changing the listener while another service prevents PAC updates
	// would leave our own service pointing at the old port.
	if prev.Enabled && cfg.Enabled && cfg.AutoSystemProxy && prev.Port != cfg.Port {
		st := m.sysProxyInfo(ctx, prev.Port, true)
		if st.CheckError != "" {
			return TakeoverResult{}, errors.New(st.CheckError)
		}
		if m.ownsProxy(st) {
			if st.ConflictPAC {
				return TakeoverResult{}, errors.New("sysproxy_conflict_pac")
			}
			if st.SiblingOwner != nil && mode != SwitchOwner {
				return TakeoverResult{}, errors.New("sysproxy_owner_changed")
			}
		}
	}
	if mode == SwitchOwner {
		ctx = context.WithValue(ctx, handoverKey{}, true)
	} else if takeover && cfg.Enabled && cfg.AutoSystemProxy {
		if st := m.sysProxyInfo(ctx, prev.Port, true); st.SiblingOwner != nil {
			return TakeoverResult{}, errors.New("sysproxy_owner_changed")
		}
	}
	if err := m.Configure(cfg); err != nil {
		return TakeoverResult{}, err
	}
	undo, err := persist()
	res := TakeoverResult{}
	if err == nil {
		if takeover {
			res, err = m.takeover(ctx, cfg)
			if err == nil && !res.OK {
				err = errors.New("cert_not_trusted")
			}
		} else if changeProxy {
			err = m.syncProxy(ctx)
		}
	}
	if err != nil {
		rollbackErr := m.Configure(prev)
		if undo != nil {
			rollbackErr = errors.Join(rollbackErr, undo())
		}
		if rollbackErr != nil {
			return res, fmt.Errorf("ext_bridge_rollback_failed: %w", errors.Join(err, rollbackErr))
		}
	}
	return res, err
}

// ApplySystemProxy configures the OS automatic proxy (PAC) to point at the
// running relay. Refuses to enable OS PAC unless our local CA is trusted.
func (m *Manager) ApplySystemProxy(ctx context.Context) (SystemProxyStatus, error) {
	unlock, lockErr := m.lockPAC()
	if lockErr != nil {
		return SystemProxyStatus{}, lockErr
	}
	defer unlock()
	running, addr, port := m.currentListen()
	if !running || addr == "" {
		return m.sysProxyInfo(ctx, port, true), errors.New("ext_bridge_not_running")
	}
	st := m.sysProxyInfo(ctx, port, true)
	if st.CheckError != "" {
		return st, errors.New(st.CheckError)
	}
	if st.SiblingOwner != nil {
		return st, errors.New("sysproxy_owner_changed")
	}
	if st.ConflictPAC {
		return st, errors.New("sysproxy_conflict_pac")
	}
	cert := m.certInfo(ctx, true)
	if !cert.Trusted {
		return st, errors.New("cert_not_trusted")
	}
	pacURL := "http://" + addr + m.profile.CanonicalPACPath
	if err := m.runApplySysProxy(ctx, pacURL); err != nil {
		m.invalidateSysProxyCache()
		return m.sysProxyInfo(ctx, port, true), err
	}
	m.invalidateSysProxyCache()
	return m.sysProxyInfo(ctx, port, true), nil
}

// RestoreSystemProxy removes KimiCode+'s OS automatic proxy (PAC) entry if
// currently active (never touching a sibling), restoring any backed-up user setting.
func (m *Manager) RestoreSystemProxy(ctx context.Context) (SystemProxyStatus, error) {
	unlock, lockErr := m.lockPAC()
	if lockErr != nil {
		return SystemProxyStatus{}, lockErr
	}
	defer unlock()
	_, _, port := m.currentListen()
	if port == 0 {
		port = m.currentConfig().Port
	}
	curSys := m.sysProxyInfo(ctx, port, true)
	if curSys.CheckError != "" {
		return curSys, errors.New(curSys.CheckError)
	}
	if !m.ownsProxy(curSys) {
		return curSys, nil
	}
	if err := m.runRestoreSysProxy(ctx, port); err != nil {
		m.invalidateSysProxyCache()
		return m.sysProxyInfo(ctx, port, true), err
	}
	m.invalidateSysProxyCache()
	return m.sysProxyInfo(ctx, port, true), nil
}

// OneClickTakeover executes the end-to-end enable/disable takeover flow:
//   - When enabling: starts the relay, ensures CA exists, installs CA + applies
//     OS PAC (combining both into one single macOS authorization dialog when
//     needed), and returns live cert & OS proxy status.
//   - When disabling: restores OS PAC if currently ours (never touching a
//     sibling and never trapping disable if macOS prompt is cancelled) and
//     stops the relay.
func (m *Manager) OneClickTakeover(ctx context.Context, cfg Config) (TakeoverResult, error) {
	return m.CommitSettings(ctx, cfg, SwitchOwner, func() (func() error, error) { return nil, nil })
}

func (m *Manager) takeover(ctx context.Context, cfg Config) (TakeoverResult, error) {
	if !cfg.Enabled {
		_, _, port := m.currentListen()
		if port == 0 {
			port = cfg.Port
		}
		if port == 0 {
			port = m.profile.DefaultPort
		}
		curSys := m.sysProxyInfo(ctx, port, true)
		if curSys.CheckError != "" {
			return TakeoverResult{}, errors.New(curSys.CheckError)
		}
		if m.ownsProxy(curSys) {
			if err := m.runRestoreSysProxy(ctx, port); err != nil {
				m.invalidateSysProxyCache()
				return TakeoverResult{}, err
			}
			m.invalidateSysProxyCache()
		}
		cert := m.certInfo(ctx, false)
		return TakeoverResult{
			OK:          true,
			CertTrusted: cert.Trusted,
			SystemProxy: m.sysProxyInfo(ctx, port, true),
		}, nil
	}

	_, addr, port := m.currentListen()
	pacURL := "http://" + addr + m.profile.CanonicalPACPath

	cert := m.certInfo(ctx, true)
	sysProxy := m.sysProxyInfo(ctx, port, true)
	res := TakeoverResult{
		CertTrusted: cert.Trusted,
		SystemProxy: sysProxy,
	}

	if sysProxy.CheckError != "" {
		return res, errors.New(sysProxy.CheckError)
	}
	if !cfg.AutoSystemProxy && m.ownsProxy(sysProxy) {
		err := m.runRestoreSysProxy(ctx, port)
		m.invalidateSysProxyCache()
		res.SystemProxy = m.sysProxyInfo(ctx, port, true)
		if err != nil {
			return res, err
		}
	}
	switch {
	case !cert.Trusted && cfg.AutoSystemProxy:
		pacConflict, err := m.runInstallAndApply(ctx, m.ca.certPath(), pacURL)
		m.invalidateTrustCache()
		m.invalidateSysProxyCache()
		cert = m.certInfo(ctx, true)
		sysProxy = m.sysProxyInfo(ctx, port, true)
		res.CertInstalled = cert.Trusted
		res.CertTrusted = cert.Trusted
		res.SystemProxy = sysProxy
		res.CombinedPrompted = true
		if err != nil {
			return res, err
		}
		if pacConflict || sysProxy.ConflictPAC {
			res.Warning = "sysproxy_conflict_pac"
		}
		res.OK = cert.Trusted
		return res, nil

	case !cert.Trusted && !cfg.AutoSystemProxy:
		cert, err := m.InstallCA(ctx)
		res.CertInstalled = cert.Trusted
		res.CertTrusted = cert.Trusted
		res.SystemProxy = m.sysProxyInfo(ctx, port, true)
		if err != nil {
			return res, err
		}
		res.OK = cert.Trusted
		return res, nil

	case cert.Trusted && cfg.AutoSystemProxy && (!sysProxy.Active || sysProxy.SiblingOwner != nil || sysProxy.ConflictPAC):
		if sysProxy.ConflictPAC {
			res.Warning = "sysproxy_conflict_pac"
			res.OK = true
			return res, nil
		}
		if err := m.runApplySysProxy(ctx, pacURL); err != nil {
			m.invalidateSysProxyCache()
			res.SystemProxy = m.sysProxyInfo(ctx, port, true)
			if ShortErrCode(err) == "sysproxy_conflict_pac" {
				res.Warning = "sysproxy_conflict_pac"
				res.OK = true
				return res, nil
			}
			return res, err
		}
		m.invalidateSysProxyCache()
		res.SystemProxy = m.sysProxyInfo(ctx, port, true)
		res.OK = true
		return res, nil

	default:
		res.OK = true
		return res, nil
	}
}

func isMachineErrCode(s string) bool {
	if s == "" || !strings.Contains(s, "_") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

// ShortErrCode extracts a leading snake_case machine error code (such as
// "cert_install_failed: ...") while preserving arbitrary error strings that
// merely contain colons (such as "listen tcp 127.0.0.1:18080: bind: ...").
func ShortErrCode(err error) string {
	if err == nil {
		return ""
	}
	raw := strings.TrimSpace(err.Error())
	if idx := strings.Index(raw, ": "); idx > 0 {
		prefix := strings.TrimSpace(raw[:idx])
		if isMachineErrCode(prefix) {
			return prefix
		}
	}
	return raw
}

func (m *Manager) sharedLeasePath() string {
	if strings.TrimSpace(m.opts.SharedLeasePath) != "" {
		return strings.TrimSpace(m.opts.SharedLeasePath)
	}
	return DefaultSharedLeasePath()
}

func (m *Manager) isOwnConfiguredPAC(raw string) bool {
	lease, _ := ReadSharedLease(m.sharedLeasePath())
	return ClassifyPACURLWithProfile(m.profile, raw, 0, &lease).Kind == PACOwnerSelf
}

func (m *Manager) runApplySysProxy(ctx context.Context, pacURL string) error {
	fn := m.opts.ApplySysProxy
	if fn == nil {
		fn = func(ctx context.Context, stateDir, pacURL string) error {
			return applySystemProxy(ctx, m.profile, stateDir, pacURL)
		}
	}
	if err := fn(ctx, m.opts.StateDir, pacURL); err != nil {
		return err
	}
	if m.opts.SharedLeasePath != "" {
		_, port, _ := parseLoopbackPACURL(pacURL)
		claimSharedLeaseOwnership(m.sharedLeasePath(), m.profile, port, pacURL)
	}
	return nil
}

func (m *Manager) runRestoreSysProxy(ctx context.Context, port int) error {
	fn := m.opts.RestoreSysProxy
	if fn == nil {
		fn = func(ctx context.Context, stateDir string, port int) error {
			return restoreSystemProxy(ctx, m.profile, stateDir, port)
		}
	}
	if err := fn(ctx, m.opts.StateDir, port); err != nil {
		return err
	}
	if m.opts.SharedLeasePath != "" {
		releaseSharedLeaseOwnership(m.sharedLeasePath(), m.profile, true)
	}
	return nil
}

func (m *Manager) runInstallAndApply(ctx context.Context, caCertPath, pacURL string) (bool, error) {
	fn := m.opts.InstallAndApply
	if fn == nil {
		fn = func(ctx context.Context, caCertPath, stateDir, pacURL string) (bool, error) {
			return installCATrustAndApplySystemProxy(ctx, m.profile, caCertPath, stateDir, pacURL)
		}
	}
	conflict, err := fn(ctx, caCertPath, m.opts.StateDir, pacURL)
	if err == nil && !conflict && m.opts.SharedLeasePath != "" {
		_, port, _ := parseLoopbackPACURL(pacURL)
		claimSharedLeaseOwnership(m.sharedLeasePath(), m.profile, port, pacURL)
	}
	return conflict, err
}

func (m *Manager) runRestoreAndUninstall(ctx context.Context, caCertPath, sha1Hex string, port int) error {
	if m.opts.RestoreAndUninstall != nil {
		return m.opts.RestoreAndUninstall(ctx, caCertPath, sha1Hex, m.opts.StateDir, port)
	}
	if m.opts.UninstallTrust != nil {
		curSys := m.sysProxyInfo(ctx, port, true)
		if m.ownsProxy(curSys) {
			if err := m.runRestoreSysProxy(ctx, port); err != nil {
				return err
			}
		}
		return m.opts.UninstallTrust(ctx, caCertPath, sha1Hex)
	}
	return restoreSystemProxyAndUninstallCATrust(ctx, m.profile, caCertPath, sha1Hex, m.opts.StateDir, port)
}

// InstallCA ensures the scoped CA exists and installs it in the OS trust store.
func (m *Manager) InstallCA(ctx context.Context) (CertInfo, error) {
	if _, _, _, err := m.ca.ensureCA(); err != nil {
		return CertInfo{}, err
	}
	installer := m.opts.InstallTrust
	if installer == nil {
		installer = installCATrust
	}
	if err := installer(ctx, m.ca.certPath()); err != nil {
		m.invalidateTrustCache()
		return m.certInfo(ctx, true), err
	}
	m.invalidateTrustCache()
	return m.certInfo(ctx, true), nil
}

// UninstallCA restores any active KimiCode+ OS PAC first (never touching a
// sibling's PAC) and removes our local CA from the OS trust store.
func (m *Manager) UninstallCA(ctx context.Context) (CertInfo, error) {
	unlock, lockErr := m.lockPAC()
	if lockErr != nil {
		return CertInfo{}, lockErr
	}
	defer unlock()
	_, _, port := m.currentListen()
	if port == 0 {
		port = m.currentConfig().Port
	}
	cert, _, _, err := m.ca.loadExisting()
	if err != nil {
		m.invalidateTrustCache()
		m.invalidateSysProxyCache()
		return CertInfo{Exists: false, Trusted: false}, nil
	}
	_, sha1Hex := certFingerprints(cert)
	if err := m.runRestoreAndUninstall(ctx, m.ca.certPath(), sha1Hex, port); err != nil {
		m.invalidateTrustCache()
		m.invalidateSysProxyCache()
		return m.certInfo(ctx, true), err
	}
	m.invalidateTrustCache()
	m.invalidateSysProxyCache()
	return m.certInfo(ctx, true), nil
}

func (m *Manager) invalidateTrustCache() {
	m.mu.Lock()
	m.trustChecked = time.Time{}
	m.trustValue = false
	m.trustError = ""
	m.trustCertSHA1 = ""
	m.mu.Unlock()
}

func (m *Manager) invalidateSysProxyCache() {
	m.mu.Lock()
	m.sysProxyChecked = time.Time{}
	m.sysProxyPort = 0
	m.sysProxyValue = SystemProxyStatus{}
	m.mu.Unlock()
}

func (m *Manager) sysProxyInfo(ctx context.Context, port int, forceRefresh bool) SystemProxyStatus {
	if port == 0 {
		port = m.profile.DefaultPort
	}
	m.mu.Lock()
	if !forceRefresh && m.sysProxyPort == port && !m.sysProxyChecked.IsZero() && time.Since(m.sysProxyChecked) < sysProxyCacheTTL {
		cached := m.sysProxyValue
		m.mu.Unlock()
		return cached
	}
	m.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	inspector := m.opts.InspectSysProxy
	if inspector == nil {
		inspector = func(ctx context.Context, port int) SystemProxyStatus {
			return inspectSystemProxy(ctx, m.profile, port)
		}
	}
	st := inspector(checkCtx, port)
	st = m.enrichSystemProxyWithLease(checkCtx, st, port)

	m.mu.Lock()
	m.sysProxyChecked = time.Now()
	m.sysProxyPort = port
	m.sysProxyValue = st
	m.mu.Unlock()
	return st
}

func (m *Manager) certInfo(ctx context.Context, forceRefresh bool) CertInfo {
	cert, _, _, err := m.ca.loadExisting()
	if err != nil {
		return CertInfo{Exists: false, Trusted: false}
	}
	sha256Hex, sha1Hex := certFingerprints(cert)
	info := CertInfo{
		Exists:            true,
		CertPath:          m.ca.certPath(),
		FingerprintSHA256: sha256Hex,
		FingerprintSHA1:   sha1Hex,
		ExpiresAt:         cert.NotAfter.UTC().Format(time.RFC3339),
	}

	m.mu.Lock()
	if !forceRefresh && m.trustCertSHA1 == sha1Hex && !m.trustChecked.IsZero() && time.Since(m.trustChecked) < trustCacheTTL {
		info.Trusted = m.trustValue
		info.TrustCheckError = m.trustError
		m.mu.Unlock()
		return info
	}
	m.mu.Unlock()

	_, leafPEM, leafErr := m.ca.targetLeaf()
	if leafErr != nil {
		info.TrustCheckError = leafErr.Error()
		return info
	}
	verifier := m.opts.VerifyTrust
	if verifier == nil {
		verifier = func(ctx context.Context, caCertPath string, leafPEM []byte, sha1Hex string) (bool, error) {
			return verifyCertTrusted(ctx, m.profile, caCertPath, leafPEM, sha1Hex)
		}
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	trusted, checkErr := verifier(checkCtx, info.CertPath, leafPEM, sha1Hex)
	errStr := ""
	if checkErr != nil {
		errStr = checkErr.Error()
	}

	m.mu.Lock()
	m.trustChecked = time.Now()
	m.trustValue = trusted
	m.trustError = errStr
	m.trustCertSHA1 = sha1Hex
	m.mu.Unlock()

	info.Trusted = trusted
	info.TrustCheckError = errStr
	return info
}

// SelfTest executes a real loopback CONNECT + TLS handshake + /coding/v1/models
// check against the running relay without touching external servers.
func (m *Manager) SelfTest(ctx context.Context) SelfTestResult {
	started := time.Now()
	running, addr, _ := m.currentListen()
	cert := m.certInfo(ctx, true)
	res := SelfTestResult{
		ProxyRunning: running,
		CertExists:   cert.Exists,
		CertTrusted:  cert.Trusted,
		ListenAddr:   addr,
	}
	defer func() {
		res.DurationMS = time.Since(started).Milliseconds()
	}()
	if !running || addr == "" {
		res.Error = "ext_bridge_not_running"
		return res
	}
	pool, err := m.ca.certPool()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	rawConn, err := dialer.DialContext(dialCtx, "tcp4", addr)
	if err != nil {
		res.Error = "proxy_connect_failed: " + err.Error()
		return res
	}
	defer rawConn.Close()
	_ = rawConn.SetDeadline(time.Now().Add(5 * time.Second))

	connectReq := fmt.Sprintf("CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n\r\n", TargetHost, TargetHost)
	if _, err := io.WriteString(rawConn, connectReq); err != nil {
		res.Error = "connect_write_failed: " + err.Error()
		return res
	}
	br := bufio.NewReader(rawConn)
	connectResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || connectResp.StatusCode != http.StatusOK {
		if err != nil {
			res.Error = "connect_response_failed: " + err.Error()
		} else {
			res.Error = fmt.Sprintf("connect_status_%d", connectResp.StatusCode)
		}
		return res
	}

	tlsConn := tls.Client(&bufferedConn{Conn: rawConn, r: br}, &tls.Config{
		ServerName: TargetHost,
		RootCAs:    pool,
		MinVersion: tls.VersionTLS12,
	})
	if err := tlsConn.HandshakeContext(dialCtx); err != nil {
		res.Error = "tls_handshake_failed: " + err.Error()
		return res
	}
	res.TLSHandshakeOK = true

	httpReq := fmt.Sprintf(
		"GET /coding/v1/models HTTP/1.1\r\n"+
			"Host: %s\r\n"+
			"Origin: %s\r\n"+
			"%s: %s\r\n"+
			"Connection: close\r\n\r\n",
		TargetHost, m.profile.SelfTestOrigin, m.profile.SelfTestHeader, m.selfTestNonce,
	)
	if _, err := io.WriteString(tlsConn, httpReq); err != nil {
		res.Error = "models_write_failed: " + err.Error()
		return res
	}
	resp, err := http.ReadResponse(bufio.NewReader(tlsConn), &http.Request{Method: http.MethodGet})
	if err != nil {
		res.Error = "models_read_failed: " + err.Error()
		return res
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		if err != nil {
			res.Error = "models_body_failed: " + err.Error()
		} else {
			res.Error = fmt.Sprintf("models_status_%d", resp.StatusCode)
		}
		return res
	}
	var doc struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		res.Error = "models_invalid_json"
		return res
	}
	injected := 0
	for _, item := range doc.Data {
		if strings.HasPrefix(item.ID, m.profile.ModelPrefix) {
			injected++
		}
	}
	res.ModelsEndpointOK = true
	res.InjectedModelCount = injected
	res.OK = res.ProxyRunning && res.TLSHandshakeOK && res.ModelsEndpointOK && res.CertTrusted
	if !res.CertTrusted && res.Error == "" {
		res.Error = "cert_not_trusted"
	}
	return res
}

func (m *Manager) handleProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		m.handleConnect(w, r)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if m.profile.MatchesPACPath(r.URL.Path) {
			w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, m.PACScript(r.Context()))
			}
			return
		}
		if r.URL.Path == "/health" {
			running, addr, port := m.currentListen()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":          running,
					"appId":       m.profile.AppID,
					"appName":     m.profile.AppName,
					"targetHost":  TargetHost,
					"listenAddr":  addr,
					"port":        port,
					"pacPath":     m.profile.CanonicalPACPath,
					"modelPrefix": m.profile.ModelPrefix,
				})
			}
			return
		}
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (m *Manager) handleConnect(w http.ResponseWriter, r *http.Request) {
	host, port, err := splitHostPortDefault(r.Host, "443")
	if err != nil || host == "" {
		http.Error(w, "bad host", http.StatusBadRequest)
		return
	}
	if m.isSelfHostPort(host, port) {
		http.Error(w, "loop prevented", http.StatusBadGateway)
		return
	}
	if strings.EqualFold(host, TargetHost) && port == "443" {
		m.handleTargetConnect(w)
		return
	}
	m.handleBlindTunnel(w, net.JoinHostPort(host, port))
}

func (m *Manager) handleTargetConnect(w http.ResponseWriter) {
	leafCert, _, err := m.ca.targetLeaf()
	if err != nil {
		m.recordError("leaf_cert_error: " + err.Error())
		http.Error(w, "certificate error", http.StatusInternalServerError)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	rawConn, bufRW, err := hj.Hijack()
	if err != nil {
		return
	}
	if _, err := io.WriteString(rawConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = rawConn.Close()
		return
	}
	var baseConn net.Conn = rawConn
	if bufRW != nil && bufRW.Reader.Buffered() > 0 {
		baseConn = &bufferedConn{Conn: rawConn, r: bufRW.Reader}
	}
	tlsConn := tls.Server(baseConn, &tls.Config{
		Certificates: []tls.Certificate{*leafCert},
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"http/1.1"},
	})
	tracked := m.trackConn(tlsConn)
	inner := &http.Server{
		Handler:           http.HandlerFunc(m.handleTargetHTTP),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	_ = inner.Serve(newSingleConnListener(tracked))
}

func (m *Manager) handleBlindTunnel(w http.ResponseWriter, targetAddr string) {
	upstream, err := net.DialTimeout("tcp", targetAddr, 15*time.Second)
	if err != nil {
		http.Error(w, "upstream dial failed", http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	clientRaw, bufRW, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if _, err := io.WriteString(clientRaw, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = upstream.Close()
		_ = clientRaw.Close()
		return
	}
	var clientConn net.Conn = clientRaw
	if bufRW != nil && bufRW.Reader.Buffered() > 0 {
		clientConn = &bufferedConn{Conn: clientRaw, r: bufRW.Reader}
	}
	trackedClient := m.trackConn(clientConn)
	trackedUpstream := m.trackConn(upstream)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(trackedUpstream, trackedClient)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(trackedClient, trackedUpstream)
		closeWrite(clientRaw)
	}()
	wg.Wait()
	_ = trackedClient.Close()
	_ = trackedUpstream.Close()
}

func (m *Manager) handleTargetHTTP(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if r.Method == http.MethodOptions && isExtensionOrigin(origin) {
		writeCORSHeaders(w, origin, r.Header.Get("Access-Control-Request-Headers"))
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if !m.isExtensionRequest(r) {
		m.passthrough.Add(1)
		m.forwardUpstream(w, r, nil)
		return
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/coding/v1/models":
		reqRev := m.modelsConfigRev.Load()
		cfg := m.currentConfig()
		if !cfg.InjectModels && !m.isSelfTest(r) {
			m.passthrough.Add(1)
			if status := m.forwardUpstream(w, r, nil); status >= 200 && status < 300 {
				m.recordModelsSynced(reqRev)
			}
			return
		}
		m.handleModels(w, r, cfg, reqRev)
	case r.Method == http.MethodPost && r.URL.Path == "/coding/v1/chat/completions":
		m.handleChatCompletions(w, r)
	default:
		m.passthrough.Add(1)
		m.forwardUpstream(w, r, nil)
	}
}

func (m *Manager) isSelfTest(r *http.Request) bool {
	got := r.Header.Get(m.profile.SelfTestHeader)
	if got == "" || m.selfTestNonce == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(m.selfTestNonce)) == 1
}

func (m *Manager) isExtensionRequest(r *http.Request) bool {
	if m.isSelfTest(r) {
		return true
	}
	if isExtensionOrigin(r.Header.Get("Origin")) {
		return true
	}
	if r.Header.Get("X-Msh-Track-Id") != "" && r.Header.Get("X-Kimi-Chat-Id") != "" {
		return true
	}
	if r.Method == http.MethodGet && r.URL.Path == "/coding/v1/models" &&
		r.Header.Get("X-Language") != "" && !strings.Contains(r.UserAgent(), "Electron/") {
		return true
	}
	return false
}

func isExtensionOrigin(origin string) bool {
	lower := strings.ToLower(strings.TrimSpace(origin))
	return strings.HasPrefix(lower, "chrome-extension://") ||
		strings.HasPrefix(lower, "moz-extension://") ||
		strings.HasPrefix(lower, "safari-web-extension://") ||
		strings.HasPrefix(lower, "extension://")
}

func writeCORSHeaders(w http.ResponseWriter, origin, reqHeaders string) {
	if !isExtensionOrigin(origin) {
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Credentials", "true")
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	if reqHeaders != "" {
		h.Set("Access-Control-Allow-Headers", reqHeaders)
	} else {
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Language, X-Msh-Track-Id, X-Kimi-Chat-Id, X-Kimi-Message-Id")
	}
	h.Add("Vary", "Origin")
}

func setExtensionModelsCacheTTL(doc map[string]any) {
	// Official Kimi extension reads `o.cacheTtlSeconds ?? o.cache_ttl_seconds`,
	// so strip any upstream camelCase TTL before setting our short local TTL.
	delete(doc, "cacheTtlSeconds")
	doc["cache_ttl_seconds"] = extensionModelsCacheTTLSeconds
}

func stripCORSHeaders(h http.Header) {
	if h == nil {
		return
	}
	for _, k := range []string{
		"Access-Control-Allow-Origin",
		"Access-Control-Allow-Credentials",
		"Access-Control-Allow-Methods",
		"Access-Control-Allow-Headers",
		"Access-Control-Expose-Headers",
		"Access-Control-Max-Age",
		"Vary",
	} {
		h.Del(k)
	}
}

var volatileTraceHeaders = map[string]struct{}{
	"X-Msh-Track-Id":    {},
	"X-Request-Id":      {},
	"X-Kimi-Message-Id": {},
	"X-Kimi-Chat-Id":    {},
	"Traceparent":       {},
	"Tracestate":        {},
}

func upstreamModelsCacheKey(r *http.Request) string {
	keys := make([]string, 0, len(r.Header))
	seen := make(map[string]struct{}, len(r.Header))
	for k := range r.Header {
		ck := http.CanonicalHeaderKey(k)
		if _, hop := hopByHopHeaders[ck]; hop {
			continue
		}
		if ck == "Host" || ck == "Accept-Encoding" || ck == "If-None-Match" || ck == "If-Modified-Since" {
			continue
		}
		if _, volatile := volatileTraceHeaders[ck]; volatile {
			continue
		}
		if _, dup := seen[ck]; dup {
			continue
		}
		seen[ck] = struct{}{}
		keys = append(keys, ck)
	}
	sort.Strings(keys)

	h := sha256.New()
	_, _ = h.Write([]byte(r.URL.RequestURI()))
	_, _ = h.Write([]byte{0})
	for _, ck := range keys {
		_, _ = h.Write([]byte(ck))
		_, _ = h.Write([]byte{':'})
		vals := r.Header.Values(ck)
		for i, v := range vals {
			if i > 0 {
				_, _ = h.Write([]byte{','})
			}
			_, _ = h.Write([]byte(strings.TrimSpace(v)))
		}
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (m *Manager) getCachedUpstreamModels(key string) (http.Header, []byte, bool) {
	m.modelsCacheMu.Lock()
	defer m.modelsCacheMu.Unlock()
	if m.modelsCache == nil {
		return nil, nil, false
	}
	entry, ok := m.modelsCache[key]
	if !ok || time.Now().After(entry.expiresAt) {
		delete(m.modelsCache, key)
		return nil, nil, false
	}
	return entry.headers.Clone(), append([]byte(nil), entry.body...), true
}

func (m *Manager) putCachedUpstreamModels(key string, headers http.Header, body []byte) {
	m.modelsCacheMu.Lock()
	defer m.modelsCacheMu.Unlock()
	if m.modelsCache == nil {
		m.modelsCache = make(map[string]upstreamModelsCacheEntry)
	}
	now := time.Now()
	for k, v := range m.modelsCache {
		if now.After(v.expiresAt) {
			delete(m.modelsCache, k)
		}
	}
	if len(m.modelsCache) >= maxUpstreamModelsCacheEntries {
		for k := range m.modelsCache {
			delete(m.modelsCache, k)
			if len(m.modelsCache) < maxUpstreamModelsCacheEntries {
				break
			}
		}
	}
	cachedHeaders := headers.Clone()
	stripCORSHeaders(cachedHeaders)
	m.modelsCache[key] = upstreamModelsCacheEntry{
		headers:   cachedHeaders,
		body:      append([]byte(nil), body...),
		expiresAt: now.Add(upstreamModelsCacheTTL),
	}
}

func (m *Manager) handleModels(w http.ResponseWriter, r *http.Request, cfg Config, configRev int64) {
	origin := r.Header.Get("Origin")
	if m.isSelfTest(r) {
		base := map[string]any{
			"object":            "list",
			"default_model_id":  "",
			"cache_ttl_seconds": extensionModelsCacheTTLSeconds,
			"data":              []any{},
		}
		m.mergeInjectedModels(r.Context(), base, cfg)
		writeCORSHeaders(w, origin, "")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(base)
		return
	}

	cacheKey := upstreamModelsCacheKey(r)
	respHeaders, body, cached := m.getCachedUpstreamModels(cacheKey)
	if !cached {
		upReq, err := m.buildUpstreamRequest(r, nil, true)
		if err != nil {
			m.recordError("models_request_failed")
			m.writeOpenAIError(w, origin, http.StatusBadGateway, "upstream_error", "无法连接官方扩展服务，请检查网络后重试。")
			return
		}
		resp, err := m.upstreamClient().Do(upReq)
		if err != nil {
			m.recordError("models_upstream_unreachable")
			m.writeOpenAIError(w, origin, http.StatusBadGateway, "upstream_error", "无法连接官方扩展服务，请检查网络后重试。")
			return
		}
		defer resp.Body.Close()

		var readErr error
		body, readErr = io.ReadAll(io.LimitReader(resp.Body, maxModelsBodyBytes+1))
		if readErr != nil || len(body) > maxModelsBodyBytes {
			m.recordError("models_upstream_read_failed")
			m.writeOpenAIError(w, origin, http.StatusBadGateway, "upstream_error", "读取扩展模型列表失败。")
			return
		}

		if resp.StatusCode != http.StatusOK {
			copyResponseHeaders(w.Header(), resp.Header, false)
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(body)
			return
		}
		respHeaders = resp.Header
	}

	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil || doc == nil {
		copyResponseHeaders(w.Header(), respHeaders, false)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
		return
	}
	if !cached {
		m.putCachedUpstreamModels(cacheKey, respHeaders, body)
	}

	m.mergeInjectedModels(r.Context(), doc, cfg)
	out, err := json.Marshal(doc)
	if err != nil {
		copyResponseHeaders(w.Header(), respHeaders, false)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
		return
	}
	copyResponseHeaders(w.Header(), respHeaders, true)
	if isExtensionOrigin(origin) {
		stripCORSHeaders(w.Header())
		writeCORSHeaders(w, origin, "")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	m.recordModelsSynced(configRev)
}

func filterInjectedModels(models []GatewayModel, cfg Config) []GatewayModel {
	if !strings.EqualFold(strings.TrimSpace(cfg.ModelSyncMode), ModelSyncSelected) {
		return models
	}
	if len(cfg.SelectedModelIDs) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(cfg.SelectedModelIDs))
	for _, id := range cfg.SelectedModelIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	out := make([]GatewayModel, 0, len(allowed))
	for _, gm := range models {
		if _, ok := allowed[gm.ID]; ok {
			out = append(out, gm)
		}
	}
	return out
}

func (m *Manager) mergeInjectedModels(ctx context.Context, doc map[string]any, cfg Config) {
	models := filterInjectedModels(m.listModels(ctx), cfg)
	if len(models) == 0 {
		setExtensionModelsCacheTTL(doc)
		return
	}
	existing, _ := doc["data"].([]any)
	officialNames := make(map[string]bool)
	if !cfg.HideOfficialModels {
		for _, raw := range existing {
			obj, _ := raw.(map[string]any)
			if obj == nil {
				continue
			}
			if dn, _ := obj["display_name"].(string); strings.TrimSpace(dn) != "" {
				officialNames[strings.ToLower(strings.TrimSpace(dn))] = true
			}
		}
	}
	primaryID := strings.TrimSpace(cfg.DefaultModelID)
	if primaryID == "" && cfg.OverrideOfficial {
		primaryID = strings.TrimSpace(cfg.TargetModelID)
	}
	ordered := orderGatewayModels(models, primaryID)
	seen := make(map[string]struct{}, len(ordered)+len(existing))
	merged := make([]any, 0, len(ordered)+len(existing))

	// When official models are shown, keep all official models first as a
	// contiguous block and place imported models cleanly after them.
	if !cfg.HideOfficialModels {
		for _, raw := range existing {
			if obj, _ := raw.(map[string]any); obj != nil {
				if id, _ := obj["id"].(string); id != "" {
					if _, dup := seen[id]; dup {
						continue
					}
					seen[id] = struct{}{}
				}
			}
			merged = append(merged, raw)
		}
	}

	firstInjectedExtID := ""
	defaultExists := false
	targetExists := false
	for _, gm := range ordered {
		if gm.ID == "" {
			continue
		}
		extID := m.profile.ModelPrefix + gm.ID
		if _, dup := seen[extID]; dup {
			continue
		}
		seen[extID] = struct{}{}
		if firstInjectedExtID == "" {
			firstInjectedExtID = extID
		}
		if cfg.DefaultModelID != "" && gm.ID == cfg.DefaultModelID {
			defaultExists = true
		}
		if cfg.TargetModelID != "" && gm.ID == cfg.TargetModelID {
			targetExists = true
		}
		merged = append(merged, buildExtensionModelEntryWithOfficial(m.profile, gm, officialNames))
	}
	doc["data"] = merged
	if cfg.HideOfficialModels && firstInjectedExtID != "" {
		delete(doc, "more_models")
		delete(doc, "moreModels")
	}
	setExtensionModelsCacheTTL(doc)
	if cfg.DefaultModelID != "" && defaultExists {
		doc["default_model_id"] = m.profile.ModelPrefix + cfg.DefaultModelID
	} else if cfg.OverrideOfficial && targetExists {
		doc["default_model_id"] = m.profile.ModelPrefix + cfg.TargetModelID
	} else if cfg.HideOfficialModels && firstInjectedExtID != "" {
		doc["default_model_id"] = firstInjectedExtID
	}
}

func orderGatewayModels(models []GatewayModel, targetID string) []GatewayModel {
	out := append([]GatewayModel(nil), models...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if targetID != "" {
			aTarget := a.ID == targetID
			bTarget := b.ID == targetID
			if aTarget != bTarget {
				return aTarget
			}
		}
		if a.IsKimiCode != b.IsKimiCode {
			return a.IsKimiCode
		}
		return false
	})
	return out
}

// CleanModelDisplayName strips raw provider-slug prefixes and duplicate
// trailing " · <provider>" suffixes so extension dropdown labels stay concise.
func CleanModelDisplayName(displayName, id, providerLabel string) string {
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = strings.TrimSpace(id)
	}
	if slash := strings.Index(name, "/"); slash > 0 && slash < len(name)-1 {
		prefix := name[:slash]
		if !strings.ContainsAny(prefix, " \t") {
			name = strings.TrimSpace(name[slash+1:])
		}
	}
	if provider := strings.TrimSpace(providerLabel); provider != "" {
		for _, sep := range []string{" · ", "·", " - "} {
			suffix := sep + provider
			if strings.HasSuffix(name, suffix) {
				trimmed := strings.TrimSpace(strings.TrimSuffix(name, suffix))
				if trimmed != "" {
					name = trimmed
				}
				break
			}
		}
	}
	return name
}

func buildExtensionModelEntryWithOfficial(profile Profile, gm GatewayModel, officialNames map[string]bool) map[string]any {
	profile = profile.Normalize()
	name := CleanModelDisplayName(gm.DisplayName, gm.ID, gm.ProviderLabel)
	if len(officialNames) > 0 && officialNames[strings.ToLower(strings.TrimSpace(name))] {
		if gm.IsKimiCode {
			if !strings.Contains(strings.ToLower(name), "code") {
				name += " (Code)"
			}
		} else {
			name += profile.ModelCollisionTag
		}
	}
	desc := profile.ModelDefaultDesc
	if provider := strings.TrimSpace(gm.ProviderLabel); provider != "" {
		desc = provider + profile.ModelProviderSuffix
	}
	ctxWin := gm.ContextWindow
	if ctxWin <= 0 {
		ctxWin = 131072
	}
	entry := map[string]any{
		"id":                 profile.ModelPrefix + gm.ID,
		"object":             "model",
		"display_name":       name,
		"description":        desc,
		"max_context_tokens": ctxWin,
	}
	if len(gm.SupportedEfforts) > 0 {
		opts := make([]map[string]any, 0, len(gm.SupportedEfforts))
		for _, effort := range gm.SupportedEfforts {
			e := strings.TrimSpace(effort)
			if e == "" {
				continue
			}
			opts = append(opts, map[string]any{
				"effort":       e,
				"display_name": effortDisplayName(e),
			})
		}
		if len(opts) > 0 {
			entry["reasoning_effort_options"] = opts
			if def := strings.TrimSpace(gm.DefaultEffort); def != "" {
				entry["default_reasoning_effort"] = def
			} else {
				entry["default_reasoning_effort"] = opts[0]["effort"]
			}
		}
	}
	return entry
}

func effortDisplayName(effort string) string {
	switch strings.ToLower(effort) {
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "xhigh":
		return "XHigh"
	case "max":
		return "Max"
	case "off", "none":
		return "Off"
	default:
		return effort
	}
}

func (m *Manager) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	maxBytes := m.profile.MaxChatBodyBytes
	if maxBytes <= 0 {
		maxBytes = MaxChatBodyBytes
	}
	limited := io.LimitReader(r.Body, maxBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		m.writeOpenAIError(w, origin, http.StatusBadRequest, "invalid_request_error", "读取请求内容失败。")
		return
	}
	if int64(len(body)) > maxBytes {
		m.writeOpenAIError(w, origin, http.StatusRequestEntityTooLarge, "request_too_large", "请求体超过本机桥接大小限制。")
		return
	}

	var payload map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil || payload == nil {
		m.passthrough.Add(1)
		m.forwardUpstream(w, r, body)
		return
	}

	rawModel, _ := payload["model"].(string)
	cfg := m.currentConfig()

	targetModelID := ""
	intercept := false
	if stripped, ok := strings.CutPrefix(rawModel, m.profile.ModelPrefix); ok && strings.TrimSpace(stripped) != "" {
		targetModelID = strings.TrimSpace(stripped)
		intercept = true
	} else if strings.TrimSpace(cfg.TargetModelID) != "" {
		if cfg.OverrideOfficial {
			targetModelID = strings.TrimSpace(cfg.TargetModelID)
			intercept = true
		} else if cfg.OverrideQuickActions && isQuickActionRequest(payload, rawModel) {
			targetModelID = strings.TrimSpace(cfg.TargetModelID)
			intercept = true
		}
	}

	if !intercept {
		m.passthrough.Add(1)
		m.forwardUpstream(w, r, body)
		return
	}

	if m.opts.ListModels != nil && !m.hasModel(r.Context(), targetModelID) {
		msg := m.profile.AppName + " 浏览器扩展目标模型不可用（" + targetModelID + "），请在 " + m.profile.AppName + " 浏览器扩展桥接设置里重新选择已配置的模型。"
		m.recordError(msg)
		m.writeOpenAIError(w, origin, http.StatusConflict, "ext_bridge_model_unavailable", msg)
		return
	}

	if m.opts.ChatHandler == nil {
		msg := m.profile.AppName + " 模型转发服务暂未就绪，请检查 " + m.profile.AppName + " 运行状态。"
		m.recordError(msg)
		m.writeOpenAIError(w, origin, http.StatusServiceUnavailable, "ext_bridge_handler_unavailable", msg)
		return
	}

	payload["model"] = targetModelID
	rewritten, err := json.Marshal(payload)
	if err != nil {
		m.recordError("rewrite_request_failed")
		m.writeOpenAIError(w, origin, http.StatusInternalServerError, "internal_error", "构造本机转发请求失败。")
		return
	}

	internalReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://127.0.0.1/v1/chat/completions", bytes.NewReader(rewritten))
	if err != nil {
		m.recordError("internal_request_failed")
		m.writeOpenAIError(w, origin, http.StatusInternalServerError, "internal_error", "构造本机转发请求失败。")
		return
	}
	internalReq.ContentLength = int64(len(rewritten))
	internalReq.Header.Set("Content-Type", "application/json")
	if accept := r.Header.Get("Accept"); accept != "" {
		internalReq.Header.Set("Accept", accept)
	}
	if chatID := strings.TrimSpace(r.Header.Get("X-Kimi-Chat-Id")); chatID != "" {
		internalReq.Header.Set("X-Session-Id", chatID)
	}

	if isExtensionOrigin(origin) {
		writeCORSHeaders(w, origin, "")
	}
	m.intercepted.Add(1)
	m.recordSuccess(targetModelID)
	m.opts.ChatHandler(w, internalReq, targetModelID)
}

func isQuickActionRequest(payload map[string]any, rawModel string) bool {
	if rawTools, ok := payload["tools"].([]any); ok && len(rawTools) > 0 {
		return false
	}
	msgs, _ := payload["messages"].([]any)
	if len(msgs) == 0 {
		return false
	}
	hasSelectionMarkers := false
	for _, raw := range msgs {
		msg, _ := raw.(map[string]any)
		if msg == nil {
			continue
		}
		role, _ := msg["role"].(string)
		text := extractPayloadText(msg["content"])
		if text == "" {
			continue
		}
		if role == "system" || role == "developer" {
			trimmed := strings.TrimSpace(text)
			if strings.HasPrefix(trimmed, "Explain the selected page text to help an unfamiliar reader") ||
				strings.HasPrefix(trimmed, "Translate only the selected term into the requested target language") ||
				strings.HasPrefix(trimmed, "You translate a passage the reader selected on a web page.") {
				return true
			}
		}
		if role == "user" && strings.Contains(text, "⟦") && strings.Contains(text, "⟧") {
			hasSelectionMarkers = true
		}
	}
	return hasSelectionMarkers && strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawModel)), "k2d")
}

func extractPayloadText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, item := range v {
			part, _ := item.(map[string]any)
			if part == nil {
				continue
			}
			if t, _ := part["text"].(string); t != "" {
				b.WriteString(t)
			}
		}
		return b.String()
	default:
		return ""
	}
}

func (m *Manager) forwardUpstream(w http.ResponseWriter, r *http.Request, bufferedBody []byte) int {
	upReq, err := m.buildUpstreamRequest(r, bufferedBody, false)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return 0
	}
	resp, err := m.upstreamClient().Do(upReq)
	if err != nil {
		http.Error(w, "upstream unreachable", http.StatusBadGateway)
		return 0
	}
	defer resp.Body.Close()

	copyResponseHeaders(w.Header(), resp.Header, false)
	w.WriteHeader(resp.StatusCode)

	flusher, canFlush := w.(http.Flusher)
	isStream := strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
	if !isStream || !canFlush {
		_, _ = io.Copy(w, resp.Body)
		return resp.StatusCode
	}
	buf := make([]byte, 4096)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return resp.StatusCode
			}
			flusher.Flush()
		}
		if readErr != nil {
			return resp.StatusCode
		}
	}
}

func (m *Manager) buildUpstreamRequest(r *http.Request, bufferedBody []byte, stripAcceptEncoding bool) (*http.Request, error) {
	targetURL := m.targetOrigin + r.URL.RequestURI()
	var body io.Reader
	if bufferedBody != nil {
		body = bytes.NewReader(bufferedBody)
	} else if r.Body != nil {
		body = r.Body
	}
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, body)
	if err != nil {
		return nil, err
	}
	if bufferedBody != nil {
		upReq.ContentLength = int64(len(bufferedBody))
	} else if r.ContentLength >= 0 {
		upReq.ContentLength = r.ContentLength
	}
	copyRequestHeaders(upReq.Header, r.Header, stripAcceptEncoding)
	return upReq, nil
}

func (m *Manager) wrapTransport(tr *http.Transport) *http.Transport {
	if tr.Proxy == nil {
		return tr
	}
	baseProxy := tr.Proxy
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		u, err := baseProxy(req)
		if err != nil || u == nil {
			return u, err
		}
		if m.isSelfURL(u) {
			return nil, nil
		}
		return u, nil
	}
	return tr
}

func (m *Manager) upstreamClient() *http.Client {
	tr := m.defaultTrans
	if m.opts.UpstreamTransport != nil {
		if base := m.opts.UpstreamTransport(); base != nil {
			tr = m.wrapTransport(base.Clone())
		}
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (m *Manager) isSelfURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return m.isSelfHostPort(host, port)
}

func (m *Manager) isSelfHostPort(host, portStr string) bool {
	_, _, listenPort := m.currentListen()
	if listenPort <= 0 {
		return false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port != listenPort {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" {
		return true
	}
	ip := net.ParseIP(lower)
	return ip != nil && ip.IsLoopback()
}

func (m *Manager) listModels(ctx context.Context) []GatewayModel {
	if m.opts.ListModels == nil {
		return nil
	}
	return m.opts.ListModels(ctx)
}

func (m *Manager) hasModel(ctx context.Context, id string) bool {
	for _, gm := range m.listModels(ctx) {
		if gm.ID == id {
			return true
		}
	}
	return false
}

func (m *Manager) recordSuccess(modelID string) {
	m.telemetryMu.Lock()
	m.lastModel = modelID
	m.lastError = ""
	m.lastAt = time.Now().UnixMilli()
	m.telemetryMu.Unlock()
}

func (m *Manager) recordError(msg string) {
	m.telemetryMu.Lock()
	m.lastError = msg
	m.lastAt = time.Now().UnixMilli()
	m.telemetryMu.Unlock()
}

func (m *Manager) trackConn(c net.Conn) net.Conn {
	tc := &trackedConn{Conn: c, m: m}
	m.connsMu.Lock()
	m.conns[tc] = struct{}{}
	m.connsMu.Unlock()
	return tc
}

func (m *Manager) untrackConn(c net.Conn) {
	m.connsMu.Lock()
	delete(m.conns, c)
	m.connsMu.Unlock()
}

func (m *Manager) closeAllConns() {
	m.connsMu.Lock()
	all := make([]net.Conn, 0, len(m.conns))
	for c := range m.conns {
		all = append(all, c)
	}
	m.conns = make(map[net.Conn]struct{})
	m.connsMu.Unlock()
	for _, c := range all {
		_ = c.Close()
	}
}

type trackedConn struct {
	net.Conn
	m    *Manager
	once sync.Once
}

func (t *trackedConn) Close() error {
	var err error
	t.once.Do(func() {
		t.m.untrackConn(t)
		err = t.Conn.Close()
	})
	return err
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

type singleConnListener struct {
	conn   net.Conn
	served atomic.Bool
	closed atomic.Bool
}

func newSingleConnListener(conn net.Conn) *singleConnListener {
	return &singleConnListener{conn: conn}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	if l.closed.Load() || !l.served.CompareAndSwap(false, true) {
		return nil, net.ErrClosed
	}
	return l.conn, nil
}

func (l *singleConnListener) Close() error {
	l.closed.Store(true)
	return nil
}

func (l *singleConnListener) Addr() net.Addr {
	return l.conn.LocalAddr()
}

func splitHostPortDefault(raw, defaultPort string) (string, string, error) {
	if strings.Contains(raw, ":") {
		return net.SplitHostPort(raw)
	}
	return raw, defaultPort, nil
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func (m *Manager) writeOpenAIError(w http.ResponseWriter, origin string, status int, code, msg string) {
	WriteOpenAIError(w, origin, m.profile.ErrorType, status, code, msg)
}

// WriteOpenAIError writes an OpenAI-shaped JSON error response with extension
// CORS headers when origin belongs to a Chrome/Edge extension.
func WriteOpenAIError(w http.ResponseWriter, origin, errType string, status int, code, msg string) {
	if strings.TrimSpace(errType) == "" {
		errType = KimiCodeProfile().ErrorType
	}
	if isExtensionOrigin(origin) {
		writeCORSHeaders(w, origin, "")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    code,
		},
	})
}

var hopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Proxy-Connection":    {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

func copyRequestHeaders(dst, src http.Header, stripAcceptEncoding bool) {
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if _, hop := hopByHopHeaders[ck]; hop {
			continue
		}
		if ck == "Host" {
			continue
		}
		if stripAcceptEncoding && (ck == "Accept-Encoding" || ck == "If-None-Match" || ck == "If-Modified-Since") {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copyResponseHeaders(dst, src http.Header, rewrittenBody bool) {
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if _, hop := hopByHopHeaders[ck]; hop {
			continue
		}
		if rewrittenBody && (ck == "Content-Length" || ck == "Content-Encoding" || ck == "Etag" || ck == "Last-Modified") {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}
