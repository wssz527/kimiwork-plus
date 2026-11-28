package hotpatch

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

const (
	activeFilename  = "active.json"
	archiveFilename = "bundle.tar.gz"
	recordFilename  = "bundle.json"
	maxRecordSize   = 8 * MaxManifestSize
)

type activeRecord struct {
	ActiveVersion       string   `json:"activeVersion"`
	PreviousVersion     string   `json:"previousVersion"`
	CoreVersion         string   `json:"coreVersion"`
	EmbeddedCoreVersion string   `json:"embeddedCoreVersion"`
	MinCoreVersion      string   `json:"minCoreVersion"`
	MaxCoreVersion      string   `json:"maxCoreVersion"`
	Components          []string `json:"components"`
	AppliedAt           string   `json:"appliedAt"`
	Source              string   `json:"source"`
	SHA256              string   `json:"sha256"`
}

type bundleRecord struct {
	Manifest            Manifest `json:"manifest"`
	CoreVersion         string   `json:"coreVersion"`
	EmbeddedCoreVersion string   `json:"embeddedCoreVersion"`
	AppliedAt           string   `json:"appliedAt"`
	Source              string   `json:"source"`
}

type installedBundle struct {
	bundleRecord
	files map[string][]byte
}

func (m *Manager) restore() {
	if info, err := os.Lstat(m.dir); err != nil || !info.IsDir() || core.PrivateDirectory(m.dir) != nil {
		return
	}
	raw, err := core.ReadPrivateFile(filepath.Join(m.dir, activeFilename), MaxManifestSize)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var record activeRecord
	if err == nil {
		err = json.Unmarshal(raw, &record)
	}
	if err == nil && record.ActiveVersion == "" {
		return
	}
	if err == nil {
		var bundle *installedBundle
		bundle, err = m.load(record.ActiveVersion)
		if err == nil && bundle.matches(record) {
			m.active, m.state = bundle, "applied"
			if record.PreviousVersion != "" && compareBundleVersions(record.PreviousVersion, record.ActiveVersion) < 0 {
				m.previous, _ = m.load(record.PreviousVersion)
			}
			return
		}
	}
	_ = m.activate(nil, nil)
}

func (b *installedBundle) matches(r activeRecord) bool {
	expected := b.activeRecord()
	return r.CoreVersion == expected.CoreVersion && r.EmbeddedCoreVersion == expected.EmbeddedCoreVersion &&
		r.MinCoreVersion == expected.MinCoreVersion && r.MaxCoreVersion == expected.MaxCoreVersion &&
		slices.Equal(r.Components, expected.Components) && r.AppliedAt == expected.AppliedAt &&
		r.Source == expected.Source && r.SHA256 == expected.SHA256
}

func (b *installedBundle) activeRecord() activeRecord {
	digest, _, _ := b.Manifest.Artifact.proof()
	return activeRecord{
		ActiveVersion: b.Manifest.BundleVersion, CoreVersion: b.CoreVersion, EmbeddedCoreVersion: b.EmbeddedCoreVersion,
		MinCoreVersion: b.Manifest.MinCoreVersion, MaxCoreVersion: b.Manifest.MaxCoreVersion, Components: b.Manifest.Components,
		AppliedAt: b.AppliedAt, Source: b.Source, SHA256: hex.EncodeToString(digest),
	}
}

func (m *Manager) activate(active, previous *installedBundle) error {
	var record activeRecord
	if active != nil {
		record = active.activeRecord()
	}
	if previous != nil {
		record.PreviousVersion = previous.Manifest.BundleVersion
	}
	return core.AtomicJSON(filepath.Join(m.dir, activeFilename), record)
}

func (m *Manager) install(cand *candidate, archive []byte, files map[string][]byte) (*installedBundle, error) {
	versions := filepath.Join(m.dir, "versions")
	if err := core.PrivateDirectory(m.dir); err != nil {
		return nil, err
	}
	if err := core.PrivateDirectory(versions); err != nil {
		return nil, err
	}
	version := cand.manifest.BundleVersion
	destination := filepath.Join(versions, version)
	next := &installedBundle{
		bundleRecord: bundleRecord{Manifest: cand.manifest, CoreVersion: m.opts.CurrentVersion,
			EmbeddedCoreVersion: m.opts.EmbeddedCoreVersion, AppliedAt: timestamp(), Source: cand.feed.name},
		files: files,
	}
	if existing, err := m.readBundle(version); err == nil {
		if existing.Manifest.Artifact.Digest != cand.manifest.Artifact.Digest {
			return nil, errors.New("hotpatch bundle version was already used for a different archive")
		}
		if !m.bundleCompatible(existing) {
			return nil, errCoreVersion
		}
		return next, core.AtomicJSON(filepath.Join(destination, recordFilename), next.bundleRecord)
	}

	stage, err := os.MkdirTemp(versions, ".staging-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err = os.WriteFile(filepath.Join(stage, archiveFilename), archive, 0600); err != nil {
		return nil, err
	}
	if err = core.AtomicJSON(filepath.Join(stage, recordFilename), next.bundleRecord); err != nil {
		return nil, err
	}
	for name, body := range files {
		path := filepath.Join(stage, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		if err = os.WriteFile(path, body, 0600); err != nil {
			return nil, err
		}
	}
	// A corrupted inactive version can be repaired with a freshly verified archive.
	if err = os.RemoveAll(destination); err != nil {
		return nil, err
	}
	if err = os.Rename(stage, destination); err != nil {
		return nil, err
	}
	return next, nil
}

func (m *Manager) load(version string) (*installedBundle, error) {
	bundle, err := m.readBundle(version)
	if err != nil {
		return nil, err
	}
	if !m.bundleCompatible(bundle) {
		return nil, errCoreVersion
	}
	return bundle, nil
}

func (m *Manager) bundleCompatible(bundle *installedBundle) bool {
	appliedCore := bundle.EmbeddedCoreVersion
	currentCore := m.opts.EmbeddedCoreVersion
	return bundle.Manifest.compatible(m.opts.CurrentVersion) &&
		(currentCore == "development" || (validCoreVersion(appliedCore) && compareCoreVersions(currentCore, appliedCore) <= 0))
}

func (m *Manager) readBundle(version string) (*installedBundle, error) {
	if !validBundleVersion(version) {
		return nil, errors.New("invalid stored hotpatch version")
	}
	root, err := os.OpenRoot(filepath.Join(m.dir, "versions"))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if info, err := root.Lstat(version); err != nil || !info.IsDir() {
		return nil, errors.New("hotpatch version directory is missing")
	}
	bundleDir, err := root.OpenRoot(version)
	if err != nil {
		return nil, err
	}
	defer bundleDir.Close()
	raw, err := readRegular(bundleDir, recordFilename, maxRecordSize)
	if err != nil {
		return nil, err
	}
	var record bundleRecord
	if err = json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	if err = record.Manifest.Validate(); err != nil {
		return nil, err
	}
	if record.Manifest.BundleVersion != version {
		return nil, errors.New("hotpatch directory version mismatch")
	}
	archive, err := readRegular(bundleDir, archiveFilename, record.Manifest.Artifact.Size)
	if err != nil {
		return nil, err
	}
	if err = record.Manifest.Artifact.verify(archive, m.pubKey); err != nil {
		return nil, err
	}
	files, err := decodeArchive(archive, record.Manifest.Components)
	if err != nil {
		return nil, err
	}
	for _, component := range record.Manifest.Components {
		if info, err := bundleDir.Lstat(component); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("hotpatch component %q directory is missing", component)
		}
	}
	for name, expected := range files {
		stored, err := readRegular(bundleDir, name, int64(len(expected)))
		if err != nil || !bytes.Equal(expected, stored) {
			return nil, fmt.Errorf("hotpatch resource %q is missing or damaged", name)
		}
	}
	return &installedBundle{bundleRecord: record, files: files}, nil
}

func readRegular(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("invalid stored hotpatch file")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, errors.New("stored hotpatch file exceeds size limit")
	}
	return data, err
}

func (m *Manager) read(name string) ([]byte, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active == nil {
		return nil, false
	}
	data, ok := m.active.files[name]
	return bytes.Clone(data), ok
}

func (m *Manager) ReadFrontend(name string) ([]byte, bool)  { return m.read("frontend/" + name) }
func (m *Manager) ReadProviders() ([]byte, bool)            { return m.read("providers/providers.json") }
func (m *Manager) ReadModelHints() ([]byte, bool)           { return m.read("providers/model-hints.json") }
func (m *Manager) ReadInjection(name string) ([]byte, bool) { return m.read("injection/" + name) }
func (m *Manager) ReadCompatRules() ([]byte, bool)          { return m.read("compat/compat-rules.json") }
