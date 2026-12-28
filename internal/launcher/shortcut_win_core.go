package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/platform"
	"github.com/wssz527/kimiwork-plus/internal/winlnk"
)

const (
	winShortcutDirName      = "desktop-shortcut"
	winShortcutManifestName = "manifest.json"
	winShortcutBackupName   = "original-kimi.lnk"
	maxShortcutBytes        = 256 * 1024
)

// WindowsShortcutManifest tracks one backed-up and taken-over Windows desktop
// Kimi.lnk so inspection, idempotent upgrades, and verbatim restoration all
// verify SHA-256 digests before touching the desktop file.
type WindowsShortcutManifest struct {
	Version         int    `json:"version"`
	Enabled         bool   `json:"enabled"`
	OptedOut        bool   `json:"optedOut,omitempty"`
	OriginalPath    string `json:"originalPath,omitempty"`
	OriginalTarget  string `json:"originalTarget,omitempty"`
	OriginalIcon    string `json:"originalIcon,omitempty"`
	OriginalSHA256  string `json:"originalSha256,omitempty"`
	ManagedSHA256   string `json:"managedSha256,omitempty"`
	DesktopExe      string `json:"desktopExe,omitempty"`
	LaunchArguments string `json:"launchArguments,omitempty"`
	UpdatedAtUnixMS int64  `json:"updatedAt,omitempty"`
}

// WindowsShortcutBackend abstracts OS-specific Desktop directory resolution,
// .lnk synthesis, and Explorer icon refresh so the full takeover & restore
// state machine is unit-testable on any host OS.
type WindowsShortcutBackend interface {
	DesktopDir() (string, error)
	WriteShortcut(lnkPath, targetExe, args, workDir, iconLocation, description string) error
	NotifyShell()
	EnvMap() map[string]string
}

func winShortcutDir(stateDir string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, winShortcutDirName)
}

func winShortcutManifestPath(stateDir string) string {
	dir := winShortcutDir(stateDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, winShortcutManifestName)
}

func winShortcutBackupPath(stateDir string) string {
	dir := winShortcutDir(stateDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, winShortcutBackupName)
}

func readWinShortcutManifest(stateDir string) (WindowsShortcutManifest, bool) {
	p := winShortcutManifestPath(stateDir)
	if p == "" {
		return WindowsShortcutManifest{}, false
	}
	if err := ensureNotSymlink(p); err != nil {
		return WindowsShortcutManifest{}, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return WindowsShortcutManifest{}, false
	}
	var m WindowsShortcutManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return WindowsShortcutManifest{}, false
	}
	return m, true
}

func writeWinShortcutManifest(stateDir string, m WindowsShortcutManifest) error {
	p := winShortcutManifestPath(stateDir)
	if p == "" {
		return errors.New("launcher_state_dir_missing")
	}
	if err := ensureNotSymlink(filepath.Dir(p)); err != nil {
		return err
	}
	m.Version = 1
	m.UpdatedAtUnixMS = time.Now().UnixMilli()
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, raw, 0o600)
}

// IsWindowsShortcutOptedOut reports whether the user explicitly disabled
// Windows desktop shortcut takeover (so installer upgrades respect that choice).
func IsWindowsShortcutOptedOut(stateDir string) bool {
	m, ok := readWinShortcutManifest(stateDir)
	return ok && m.OptedOut
}

// RecordedOriginalKimiExecutable returns the backed-up official Kimi.exe path
// from the Windows shortcut manifest, if valid.
func RecordedOriginalKimiExecutable(stateDir string) string {
	m, ok := readWinShortcutManifest(stateDir)
	if !ok {
		return ""
	}
	if ValidateOfficialKimiExecutable("windows", m.OriginalTarget) {
		return m.OriginalTarget
	}
	return ""
}

func findDesktopKimiShortcuts(desktopDir string) ([]string, error) {
	if strings.TrimSpace(desktopDir) == "" {
		return nil, errors.New("desktop_dir_unavailable")
	}
	info, err := os.Stat(desktopDir)
	if err != nil || !info.IsDir() {
		return nil, errors.New("desktop_dir_unavailable")
	}
	candidates := []string{
		filepath.Join(desktopDir, "Kimi.lnk"),
		filepath.Join(desktopDir, "Kimi", "Kimi.lnk"),
	}
	var found []string
	for _, p := range candidates {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
			continue
		}
		found = append(found, p)
	}
	return found, nil
}

func readShortcutBytes(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
		return nil, errors.New("shortcut_not_regular_file")
	}
	if fi.Size() <= 0 || fi.Size() > maxShortcutBytes {
		return nil, errors.New("shortcut_invalid_size")
	}
	return os.ReadFile(path)
}

func sameWinPath(a, b string) bool {
	if strings.EqualFold(filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b))) {
		return true
	}
	// Explorer expands 8.3 paths such as RUNNER~1 when saving a link.
	left, err := os.Stat(a)
	if err != nil {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && os.SameFile(left, right)
}

func windowsShortcutArguments(stateDir string) string {
	return "--launch-kimi --state-dir " + platform.QuoteWindows(stateDir)
}

func inspectWindowsShortcutCore(stateDir, desktopExe string, backend WindowsShortcutBackend) Status {
	st := Status{
		Platform:  "windows",
		Supported: true,
		Kind:      KindWindowsShortcut,
	}
	manifest, hasManifest := readWinShortcutManifest(stateDir)
	if hasManifest {
		st.OptedOut = manifest.OptedOut
		if ValidateOfficialKimiExecutable("windows", manifest.OriginalTarget) {
			st.KimiExecutable = manifest.OriginalTarget
		}
	}
	if backend == nil {
		st.State = StateUnavailable
		st.Detail = "desktop_dir_unavailable"
		return st
	}
	desktopDir, err := backend.DesktopDir()
	if err != nil || strings.TrimSpace(desktopDir) == "" {
		st.State = StateUnavailable
		st.Detail = "desktop_dir_unavailable"
		return st
	}
	found, err := findDesktopKimiShortcuts(desktopDir)
	if err != nil {
		st.State = StateUnavailable
		st.Detail = "desktop_dir_unavailable"
		return st
	}
	if len(found) == 0 {
		st.State = StateAbsent
		st.Detail = "desktop_shortcut_absent"
		return st
	}
	if len(found) > 1 {
		st.State = StateAmbiguous
		st.Detail = "desktop_shortcut_ambiguous"
		return st
	}
	lnkPath := found[0]
	st.TargetPath = lnkPath
	raw, err := readShortcutBytes(lnkPath)
	if err != nil {
		st.State = StateUnavailable
		st.Detail = "shortcut_unreadable"
		return st
	}
	liveSHA := sha256Hex(raw)
	env := backend.EnvMap()
	target := strings.TrimSpace(winlnk.ParseTarget(raw, env))

	if hasManifest && manifest.Enabled && manifest.ManagedSHA256 != "" && liveSHA == manifest.ManagedSHA256 {
		st.Enabled = true
		st.State = StateActive
		st.CanRestore = true
		if desktopExe == "" {
			return st
		}
		if !sameWinPath(desktopExe, manifest.DesktopExe) {
			st.Detail = "desktop_exe_changed"
		} else if !strings.EqualFold(manifest.LaunchArguments, windowsShortcutArguments(stateDir)) {
			st.Detail = "shortcut_arguments_changed"
		}
		st.CanEnable = st.Detail != ""
		return st
	}

	if ValidateOfficialKimiExecutable("windows", target) {
		st.KimiExecutable = target
		st.State = StateAvailable
		st.CanEnable = true
		if hasManifest && manifest.Enabled {
			st.Detail = "overwritten_by_official"
		}
		return st
	}

	if hasManifest && manifest.Enabled {
		st.State = StateConflict
		st.Detail = "shortcut_modified_conflict"
		return st
	}
	st.State = StateForeign
	st.Detail = "shortcut_foreign_target"
	return st
}

func enableWindowsShortcutCore(stateDir, desktopExe string, backend WindowsShortcutBackend) (Status, error) {
	return writeWindowsShortcutCore(stateDir, desktopExe, backend, false)
}

func writeWindowsShortcutCore(stateDir, desktopExe string, backend WindowsShortcutBackend, refreshOnly bool) (Status, error) {
	if strings.TrimSpace(stateDir) == "" {
		return Status{}, errors.New("launcher_state_dir_missing")
	}
	desktopExe = strings.TrimSpace(desktopExe)
	if desktopExe == "" {
		return Status{}, errors.New("desktop_exe_missing")
	}
	if fi, err := os.Stat(desktopExe); err != nil || fi.IsDir() {
		return Status{}, errors.New("desktop_exe_missing")
	}
	if backend == nil {
		return Status{}, errors.New("desktop_dir_unavailable")
	}

	lock, err := platform.AcquireLock(winShortcutDir(stateDir))
	if err != nil {
		return Status{}, err
	}
	defer lock.Release()
	cur := inspectWindowsShortcutCore(stateDir, desktopExe, backend)
	manifest, hasManifest := readWinShortcutManifest(stateDir)
	if refreshOnly && (cur.State != StateActive || !hasManifest || manifest.OptedOut || manifest.LaunchArguments != "--launch-kimi" || !sameWinPath(manifest.OriginalPath, cur.TargetPath)) {
		return cur, nil
	}

	// Already active and pointing at the same executable: idempotent no-op.
	if cur.State == StateActive && cur.Detail == "" {
		if manifest.OptedOut {
			manifest.OptedOut = false
			_ = writeWinShortcutManifest(stateDir, manifest)
		}
		cur.OptedOut = false
		return cur, nil
	}
	if !cur.CanEnable {
		code := cur.Detail
		if code == "" {
			code = "shortcut_" + cur.State
		}
		return cur, errors.New(code)
	}

	lnkPath := cur.TargetPath
	liveBytes, err := readShortcutBytes(lnkPath)
	if err != nil {
		return cur, errors.New("shortcut_unreadable")
	}
	liveSHA := sha256Hex(liveBytes)

	var (
		origTarget string
		origSHA    string
	)
	if cur.State == StateActive && hasManifest && manifest.OriginalSHA256 != "" && ValidateOfficialKimiExecutable("windows", manifest.OriginalTarget) {
		if manifest.ManagedSHA256 != liveSHA {
			return cur, errors.New("shortcut_modified_conflict")
		}
		backupBytes, bErr := os.ReadFile(winShortcutBackupPath(stateDir))
		if bErr != nil || sha256Hex(backupBytes) != manifest.OriginalSHA256 {
			return cur, errors.New("shortcut_backup_missing")
		}
		origTarget = manifest.OriginalTarget
		origSHA = manifest.OriginalSHA256
	} else {
		env := backend.EnvMap()
		origTarget = strings.TrimSpace(winlnk.ParseTarget(liveBytes, env))
		if !ValidateOfficialKimiExecutable("windows", origTarget) {
			return cur, errors.New("shortcut_foreign_target")
		}
		origSHA = liveSHA
		if err := writeFileAtomic(winShortcutBackupPath(stateDir), liveBytes, 0o600); err != nil {
			return cur, fmt.Errorf("shortcut_backup_failed: %w", err)
		}
	}

	tmpPath := filepath.Join(winShortcutDir(stateDir), fmt.Sprintf(".Kimi.kwp-%d.lnk", time.Now().UnixNano()))
	defer func() { _ = os.Remove(tmpPath) }()

	args := windowsShortcutArguments(stateDir)
	iconLoc := origTarget + ",0"
	workDir := filepath.Dir(desktopExe)
	if err := backend.WriteShortcut(tmpPath, desktopExe, args, workDir, iconLoc, "Kimi"); err != nil {
		return cur, fmt.Errorf("shortcut_write_failed: %w", err)
	}
	managedBytes, err := readShortcutBytes(tmpPath)
	if err != nil {
		return cur, errors.New("shortcut_verify_failed")
	}
	writtenTarget := strings.TrimSpace(winlnk.ParseTarget(managedBytes, backend.EnvMap()))
	if writtenTarget == "" || !sameWinPath(writtenTarget, desktopExe) {
		return cur, errors.New("shortcut_verify_failed")
	}
	managedSHA := sha256Hex(managedBytes)

	if current, err := readShortcutBytes(lnkPath); err != nil || sha256Hex(current) != liveSHA {
		return cur, errors.New("shortcut_modified_conflict")
	}
	if err := writeFileAtomic(lnkPath, managedBytes, 0o644); err != nil {
		return cur, fmt.Errorf("shortcut_replace_failed: %w", err)
	}

	nextManifest := WindowsShortcutManifest{
		Version:         1,
		Enabled:         true,
		OptedOut:        false,
		OriginalPath:    lnkPath,
		OriginalTarget:  origTarget,
		OriginalIcon:    iconLoc,
		OriginalSHA256:  origSHA,
		ManagedSHA256:   managedSHA,
		DesktopExe:      desktopExe,
		LaunchArguments: args,
	}
	if err := writeWinShortcutManifest(stateDir, nextManifest); err != nil {
		return cur, fmt.Errorf("shortcut_manifest_failed: %w", err)
	}
	backend.NotifyShell()
	return inspectWindowsShortcutCore(stateDir, desktopExe, backend), nil
}

func restoreWindowsShortcutCore(stateDir, desktopExe string, backend WindowsShortcutBackend, userOptOut bool) (Status, error) {
	if winShortcutDir(stateDir) == "" {
		return Status{}, errors.New("launcher_state_dir_missing")
	}
	lock, err := platform.AcquireLock(winShortcutDir(stateDir))
	if err != nil {
		return Status{}, err
	}
	defer lock.Release()
	manifest, hasManifest := readWinShortcutManifest(stateDir)
	if !hasManifest || !manifest.Enabled {
		if userOptOut && stateDir != "" {
			manifest.Enabled = false
			manifest.OptedOut = true
			_ = writeWinShortcutManifest(stateDir, manifest)
		}
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), nil
	}

	lnkPath := strings.TrimSpace(manifest.OriginalPath)
	if lnkPath == "" && backend != nil {
		if dir, err := backend.DesktopDir(); err == nil {
			if found, fErr := findDesktopKimiShortcuts(dir); fErr == nil && len(found) == 1 {
				lnkPath = found[0]
			}
		}
	}
	if lnkPath == "" {
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), errors.New("desktop_shortcut_absent")
	}

	liveBytes, err := readShortcutBytes(lnkPath)
	if err != nil {
		if os.IsNotExist(err) {
			// User already deleted the desktop shortcut: never recreate it, just mark disabled.
			manifest.Enabled = false
			manifest.OptedOut = userOptOut
			_ = writeWinShortcutManifest(stateDir, manifest)
			return inspectWindowsShortcutCore(stateDir, desktopExe, backend), nil
		}
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), errors.New("shortcut_unreadable")
	}
	liveSHA := sha256Hex(liveBytes)

	// If official Kimi already replaced the shortcut with a fresh Kimi.exe link,
	// keep the fresh official shortcut untouched and just mark takeover disabled.
	if manifest.ManagedSHA256 != "" && liveSHA != manifest.ManagedSHA256 {
		if backend != nil {
			target := strings.TrimSpace(winlnk.ParseTarget(liveBytes, backend.EnvMap()))
			if ValidateOfficialKimiExecutable("windows", target) {
				manifest.Enabled = false
				manifest.OptedOut = userOptOut
				_ = writeWinShortcutManifest(stateDir, manifest)
				return inspectWindowsShortcutCore(stateDir, desktopExe, backend), nil
			}
		}
		manifest.Enabled = false
		manifest.OptedOut = userOptOut
		_ = writeWinShortcutManifest(stateDir, manifest)
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), errors.New("shortcut_modified_conflict")
	}

	backupBytes, err := os.ReadFile(winShortcutBackupPath(stateDir))
	if err != nil {
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), errors.New("shortcut_backup_missing")
	}
	if manifest.OriginalSHA256 != "" && sha256Hex(backupBytes) != manifest.OriginalSHA256 {
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), errors.New("shortcut_backup_corrupt")
	}
	if err := writeFileAtomic(lnkPath, backupBytes, 0o644); err != nil {
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), fmt.Errorf("shortcut_restore_failed: %w", err)
	}

	manifest.Enabled = false
	manifest.OptedOut = userOptOut
	if err := writeWinShortcutManifest(stateDir, manifest); err != nil {
		return inspectWindowsShortcutCore(stateDir, desktopExe, backend), err
	}
	if backend != nil {
		backend.NotifyShell()
	}
	return inspectWindowsShortcutCore(stateDir, desktopExe, backend), nil
}
