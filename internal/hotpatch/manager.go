package hotpatch

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/appupdate"
)

var (
	ErrBusy        = errors.New("another hotpatch operation is in progress")
	errCoreVersion = errors.New("this hotpatch requires a different core version; update the main application")
)

type Options struct {
	StateDir             string
	CurrentVersion       string
	EmbeddedCoreVersion  string
	Channel              string
	CurrentChannel       func() string
	FeedURL              string
	MirrorBase           string
	GitHubRepo           string
	GitHubWebBase        string
	PublicKey            []byte
	HTTPClient           *http.Client
	CheckSourceTimeout   time.Duration
	DownloadStallTimeout time.Duration
	OnApplied            func(components []string)
}

type Available struct {
	BundleVersion string   `json:"bundleVersion"`
	Notes         string   `json:"notes"`
	Size          int64    `json:"size"`
	Components    []string `json:"components"`
	Source        string   `json:"source"`
	PublishedAt   string   `json:"publishedAt"`
}

type PatchError struct {
	Stage   string `json:"stage"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Status struct {
	State                string      `json:"state"`
	CurrentBundleVersion string      `json:"currentBundleVersion"`
	EmbeddedCoreVersion  string      `json:"embeddedCoreVersion"`
	ActiveComponents     []string    `json:"activeComponents"`
	Available            *Available  `json:"available"`
	ActiveSource         string      `json:"activeSource"`
	LastCheckedAt        string      `json:"lastCheckedAt"`
	AppliedAt            string      `json:"appliedAt"`
	CanRollback          bool        `json:"canRollback"`
	LastError            *PatchError `json:"lastError"`
	FrontendChanged      bool        `json:"-"`
}

type Manager struct {
	opts   Options
	pubKey ed25519.PublicKey
	client *http.Client
	dir    string

	mu              sync.RWMutex
	busy            bool
	channelRevision uint64
	state           string
	active          *installedBundle
	previous        *installedBundle
	available       *candidate
	lastChecked     string
	lastErr         *PatchError
}

func NewManager(opts Options) (*Manager, error) {
	if opts.StateDir == "" {
		return nil, errors.New("hotpatch state directory is required")
	}
	if opts.CurrentVersion != "development" && !validCoreVersion(opts.CurrentVersion) {
		return nil, errors.New("invalid current hotpatch core version")
	}
	if opts.EmbeddedCoreVersion == "" {
		opts.EmbeddedCoreVersion = opts.CurrentVersion
	}
	if opts.EmbeddedCoreVersion != "development" && !validCoreVersion(opts.EmbeddedCoreVersion) {
		return nil, errors.New("invalid embedded hotpatch core version")
	}
	key := opts.PublicKey
	if len(key) == 0 {
		var err error
		key, err = appupdate.PinnedPublicKey()
		if err != nil {
			return nil, err
		}
	}
	if len(key) != ed25519.PublicKeySize {
		return nil, errors.New("invalid hotpatch Ed25519 public key")
	}
	if opts.Channel == "" {
		opts.Channel = "stable"
	}
	if !validChannel(opts.Channel) {
		return nil, errors.New("invalid hotpatch channel")
	}
	if opts.GitHubRepo == "" {
		opts.GitHubRepo = appupdate.DefaultGitHubRepo
	}
	if opts.GitHubWebBase == "" {
		opts.GitHubWebBase = appupdate.DefaultGitHubWebBase
	}
	if opts.MirrorBase == "" {
		opts.MirrorBase = strings.TrimSpace(os.Getenv("KIMI_WORK_PLUS_UPDATE_MIRROR_BASE"))
	}
	if opts.MirrorBase == "" && opts.GitHubRepo == appupdate.DefaultGitHubRepo {
		opts.MirrorBase = appupdate.DefaultMirrorBase
	}
	switch strings.ToLower(strings.TrimSpace(opts.MirrorBase)) {
	case "off", "none", "disabled":
		opts.MirrorBase = ""
	}
	opts.MirrorBase = strings.TrimRight(opts.MirrorBase, "/")
	opts.GitHubWebBase = strings.TrimRight(opts.GitHubWebBase, "/")
	if opts.CheckSourceTimeout <= 0 {
		opts.CheckSourceTimeout = defaultCheckTimeout
	}
	if opts.DownloadStallTimeout <= 0 {
		opts.DownloadStallTimeout = defaultStallTimeout
	}
	m := &Manager{
		opts: opts, pubKey: slices.Clone(ed25519.PublicKey(key)), client: hotpatchClient(opts.HTTPClient),
		dir: filepath.Join(opts.StateDir, "hotpatch"), state: "idle",
	}
	m.restore()
	return m, nil
}

func (m *Manager) channel() string {
	if m.opts.CurrentChannel != nil {
		return m.opts.CurrentChannel()
	}
	return m.opts.Channel
}

func (m *Manager) Check(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if m.busy {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, ErrBusy
	}
	m.busy, m.state, m.lastErr = true, "checking", nil
	m.available = nil
	current := m.statusLocked().CurrentBundleVersion
	revision := m.channelRevision
	m.mu.Unlock()

	cand, err := m.find(ctx, m.channel(), current)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busy = false
	if revision != m.channelRevision {
		m.resetCandidateLocked()
		return m.statusLocked(), nil
	}
	m.lastChecked = timestamp()
	if err != nil {
		code := "hotpatch_check_failed"
		if errors.Is(err, errCoreVersion) {
			code = "hotpatch_core_version_incompatible"
		}
		return m.failLocked("check", code, err)
	}
	m.available = cand
	m.state = "up_to_date"
	if cand != nil {
		m.state = "available"
	}
	return m.statusLocked(), nil
}

func (m *Manager) find(ctx context.Context, channel, current string) (*candidate, error) {
	if !validChannel(channel) {
		return nil, errors.New("invalid hotpatch channel")
	}
	var failures []error
	for _, source := range m.feeds(channel) {
		cand, err := m.fetchManifest(ctx, source, channel)
		if errors.Is(err, errFeedMissing) {
			continue
		}
		if err == nil && (current == "" || compareBundleVersions(cand.manifest.BundleVersion, current) > 0) {
			if cand.manifest.compatible(m.opts.CurrentVersion) {
				return cand, nil
			}
			err = errCoreVersion
		}
		if err == nil {
			return nil, nil
		}
		failures = append(failures, fmt.Errorf("%s: %w", source.name, err))
	}
	return nil, errors.Join(failures...)
}

func (m *Manager) Apply(ctx context.Context) (Status, error) {
	channel := m.channel()
	m.mu.Lock()
	if m.busy {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, ErrBusy
	}
	cand := m.available
	if cand == nil || cand.manifest.Channel != channel {
		st, err := m.failLocked("apply", "hotpatch_not_available", errors.New("check for a hotpatch before applying"))
		m.mu.Unlock()
		return st, err
	}
	m.busy, m.state, m.lastErr = true, "applying", nil
	prior := m.active
	m.mu.Unlock()
	defer m.finishOperation()

	next, code, err := m.prepare(ctx, cand)
	if err == nil && ctx.Err() != nil {
		code, err = "hotpatch_apply_cancelled", ctx.Err()
	}
	if err == nil && m.channel() != channel {
		code, err = "hotpatch_channel_changed", errors.New("update channel changed during hotpatch apply")
	}
	if err == nil {
		code = "hotpatch_storage_failed"
		err = m.activate(next, prior)
	}
	m.mu.Lock()
	if err != nil {
		st, err := m.failLocked("apply", code, err)
		m.mu.Unlock()
		return st, err
	}
	m.active, m.previous, m.available, m.state = next, prior, nil, "applied"
	st := m.statusLocked()
	m.mu.Unlock()
	st.FrontendChanged = m.notify(prior, next)
	return st, nil
}

func (m *Manager) prepare(ctx context.Context, selected *candidate) (*installedBundle, string, error) {
	if !selected.manifest.compatible(m.opts.CurrentVersion) {
		return nil, "hotpatch_core_version_incompatible", errCoreVersion
	}
	archive, files, code, err := m.download(ctx, selected)
	if err != nil && selected.feed.name == "cnb" && ctx.Err() == nil {
		fallback := m.feeds(selected.manifest.Channel)
		github := fallback[len(fallback)-1]
		replacement, fetchErr := m.fetchManifest(ctx, github, selected.manifest.Channel)
		if fetchErr == nil && replacement.manifest.BundleVersion == selected.manifest.BundleVersion &&
			replacement.manifest.Artifact.Digest == selected.manifest.Artifact.Digest &&
			replacement.manifest.compatible(m.opts.CurrentVersion) {
			archive, files, code, err = m.download(ctx, replacement)
			selected = replacement
		}
	}
	if err != nil {
		return nil, code, err
	}
	if err = ctx.Err(); err != nil {
		return nil, "hotpatch_download_failed", err
	}
	next, err := m.install(selected, archive, files)
	if errors.Is(err, errCoreVersion) {
		return nil, "hotpatch_core_version_incompatible", err
	}
	return next, "hotpatch_storage_failed", err
}

func (m *Manager) download(ctx context.Context, cand *candidate) ([]byte, map[string][]byte, string, error) {
	archive, err := m.fetch(ctx, cand.artifact, cand.manifest.Artifact.Size, m.opts.DownloadStallTimeout)
	if err != nil {
		return nil, nil, "hotpatch_download_failed", err
	}
	if err = cand.manifest.Artifact.verify(archive, m.pubKey); err != nil {
		return nil, nil, "hotpatch_verification_failed", err
	}
	files, err := decodeArchive(archive, cand.manifest.Components)
	return archive, files, "hotpatch_invalid_archive", err
}

func (m *Manager) Rollback() (Status, error) {
	m.mu.Lock()
	if m.busy {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, ErrBusy
	}
	prior, next := m.active, m.previous
	if prior == nil {
		st, err := m.failLocked("rollback", "hotpatch_rollback_unavailable", errors.New("there is no active hotpatch to roll back"))
		m.mu.Unlock()
		return st, err
	}
	m.busy, m.state, m.lastErr = true, "applying", nil
	m.mu.Unlock()
	defer m.finishOperation()

	if next != nil {
		next, _ = m.load(next.Manifest.BundleVersion)
	}
	err := m.activate(next, nil)
	m.mu.Lock()
	if err != nil {
		st, err := m.failLocked("rollback", "hotpatch_storage_failed", err)
		m.mu.Unlock()
		return st, err
	}
	m.active, m.previous, m.available, m.state = next, nil, nil, "idle"
	if next != nil {
		m.state = "applied"
	}
	st := m.statusLocked()
	m.mu.Unlock()
	st.FrontendChanged = m.notify(prior, next)
	return st, nil
}

func (m *Manager) finishOperation() {
	m.mu.Lock()
	m.busy = false
	m.mu.Unlock()
}

func (m *Manager) notify(prior, next *installedBundle) bool {
	var changed []string
	for _, bundle := range []*installedBundle{prior, next} {
		if bundle != nil {
			changed = append(changed, bundle.Manifest.Components...)
		}
	}
	frontendChanged := slices.Contains(changed, "frontend")
	if m.opts.OnApplied != nil {
		sort.Strings(changed)
		m.opts.OnApplied(slices.Compact(changed))
	}
	return frontendChanged
}

func (m *Manager) failLocked(stage, code string, err error) (Status, error) {
	m.state = "error"
	m.lastErr = &PatchError{Stage: stage, Code: code, Message: err.Error()}
	return m.statusLocked(), err
}

func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.statusLocked()
}

// OnChannelChanged discards any cached hotpatch candidate from the previous
// update channel so the UI does not keep advertising a cross-channel bundle.
func (m *Manager) OnChannelChanged() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.channelRevision++
	m.available = nil
	if !m.busy {
		m.resetCandidateLocked()
	}
}

func (m *Manager) resetCandidateLocked() {
	m.lastErr = nil
	m.state = "idle"
	if m.active != nil {
		m.state = "applied"
	}
}

func (m *Manager) statusLocked() Status {
	st := Status{
		State: m.state, EmbeddedCoreVersion: m.opts.EmbeddedCoreVersion,
		ActiveComponents: []string{}, LastCheckedAt: m.lastChecked,
	}
	if m.active != nil {
		st.CurrentBundleVersion = m.active.Manifest.BundleVersion
		st.ActiveComponents = slices.Clone(m.active.Manifest.Components)
		st.ActiveSource, st.AppliedAt, st.CanRollback = m.active.Source, m.active.AppliedAt, true
	}
	if c := m.available; c != nil {
		p := c.manifest
		st.Available = &Available{BundleVersion: p.BundleVersion, Notes: p.Notes, Size: p.Artifact.Size,
			Components: slices.Clone(p.Components), Source: c.feed.name, PublishedAt: p.PublishedAt}
	}
	if m.lastErr != nil {
		detail := *m.lastErr
		st.LastError = &detail
	}
	return st
}

func timestamp() string { return time.Now().UTC().Format(time.RFC3339) }
