package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	KindWindowsShortcut = "windows_shortcut"
	KindDarwinApp       = "darwin_app"
	KindUnsupported     = "unsupported"

	StateActive      = "active"
	StateAvailable   = "available"
	StateAbsent      = "absent"
	StateAmbiguous   = "ambiguous"
	StateConflict    = "conflict"
	StateForeign     = "foreign"
	StateUnavailable = "unavailable"
	StateUnsupported = "unsupported"
)

// Status describes the current state of the managed desktop launch entry
// (Windows desktop Kimi.lnk takeover or macOS ~/Applications managed app).
type Status struct {
	Platform       string `json:"platform"`
	Supported      bool   `json:"supported"`
	Kind           string `json:"kind"`
	Enabled        bool   `json:"enabled"`
	OptedOut       bool   `json:"optedOut,omitempty"`
	State          string `json:"state"`
	TargetPath     string `json:"targetPath,omitempty"`
	KimiExecutable string `json:"kimiExecutable,omitempty"`
	CanEnable      bool   `json:"canEnable"`
	CanRestore     bool   `json:"canRestore"`
	Detail         string `json:"detail,omitempty"`
}

// Options configures a desktop launcher Manager.
type Options struct {
	StateDir         string
	DesktopExe       string
	KimiExecutableFn func() string
}

// Manager coordinates inspection, enabling, disabling/restoring, and revealing
// the platform-native managed Kimi launch entry.
type Manager struct {
	opts Options
}

// NewManager creates a launcher Manager for the current platform.
func NewManager(opts Options) *Manager {
	return &Manager{opts: opts}
}

// DesktopExecutableFromSibling resolves KimiWorkPlus(.exe) next to the running
// gateway-daemon or desktop binary.
func DesktopExecutableFromSibling(selfExe string) string {
	selfExe = strings.TrimSpace(selfExe)
	if selfExe == "" {
		var err error
		selfExe, err = os.Executable()
		if err != nil {
			return ""
		}
	}
	name := "KimiWorkPlus"
	if runtime.GOOS == "windows" {
		name = "KimiWorkPlus.exe"
	}
	dir := filepath.Dir(selfExe)
	candidate := filepath.Join(dir, name)
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	if runtime.GOOS == "darwin" {
		for _, fallback := range []string{
			"/Applications/Kimi Work+.app/Contents/MacOS/KimiWorkPlus",
		} {
			if info, err := os.Stat(fallback); err == nil && !info.IsDir() {
				return fallback
			}
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			fallback := filepath.Join(home, "Applications", "Kimi Work+.app", "Contents", "MacOS", "KimiWorkPlus")
			if info, err := os.Stat(fallback); err == nil && !info.IsDir() {
				return fallback
			}
		}
	}
	return candidate
}

// ValidateOfficialKimiExecutable verifies that target looks like an official
// Kimi desktop binary (never allowing arbitrary executables to be launched or
// substituted through shortcut or CLI fallback paths).
func ValidateOfficialKimiExecutable(goos, target string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	switch goos {
	case "windows", "win32":
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(target, "\\", "/")))
		return base == "kimi.exe" || base == "kimi-desktop.exe"
	case "darwin":
		clean := filepath.Clean(target)
		if strings.HasSuffix(clean, ".app") {
			base := strings.ToLower(filepath.Base(clean))
			return base == "kimi.app"
		}
		base := filepath.Base(clean)
		return base == "Kimi" && strings.Contains(clean, "Kimi.app/Contents/MacOS/")
	default:
		return false
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".kwp-launcher-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func ensureNotSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("launcher_symlink_refused")
	}
	return nil
}
