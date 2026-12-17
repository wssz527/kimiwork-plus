//go:build darwin

package launcher

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func darwinAppsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Applications")
}

func (m *Manager) officialKimiExe() string {
	if m.opts.KimiExecutableFn != nil {
		if p := m.opts.KimiExecutableFn(); p != "" {
			return p
		}
	}
	return ""
}

// Inspect returns the status of ~/Applications/Kimi（受管）.app.
func (m *Manager) Inspect() Status {
	return inspectDarwinLauncherCore(darwinAppsDir(), m.officialKimiExe())
}

// Enable creates or refreshes ~/Applications/Kimi（受管）.app using the
// official Kimi.app icon (read-only copy; never touches /Applications/Kimi.app).
func (m *Manager) Enable() (Status, error) {
	appsDir := darwinAppsDir()
	st, err := enableDarwinLauncherCore(appsDir, m.opts.StateDir, m.opts.DesktopExe, m.officialKimiExe())
	if err == nil && st.TargetPath != "" {
		now := time.Now()
		_ = os.Chtimes(st.TargetPath, now, now)
	}
	return st, err
}

// Disable removes ~/Applications/Kimi（受管）.app after verifying ownership.
func (m *Manager) Disable() (Status, error) {
	return disableDarwinLauncherCore(darwinAppsDir(), m.officialKimiExe())
}

// Reveal opens Finder highlighting ~/Applications/Kimi（受管）.app.
func (m *Manager) Reveal() error {
	st := m.Inspect()
	if !st.Enabled || st.TargetPath == "" {
		return fmt.Errorf("darwin_launcher_not_installed")
	}
	return exec.Command("/usr/bin/open", "-R", st.TargetPath).Start()
}
