//go:build windows

package launcher

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wssz527/kimiwork-plus/internal/platform"
)

var (
	shell32DLL         = syscall.NewLazyDLL("shell32.dll")
	procSHChangeNotify = shell32DLL.NewProc("SHChangeNotify")
)

type realWindowsShortcutBackend struct{}

func (realWindowsShortcutBackend) DesktopDir() (string, error) {
	out, err := platform.WindowsPowerShellCommand(`[Environment]::GetFolderPath('DesktopDirectory')`).Output()
	if err == nil {
		if dir := strings.TrimSpace(string(out)); dir != "" {
			if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
				return dir, nil
			}
		}
	}
	if profile := strings.TrimSpace(os.Getenv("USERPROFILE")); profile != "" {
		dir := filepath.Join(profile, "Desktop")
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return dir, nil
		}
	}
	if oneDrive := strings.TrimSpace(os.Getenv("OneDrive")); oneDrive != "" {
		dir := filepath.Join(oneDrive, "Desktop")
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return dir, nil
		}
	}
	return "", fmt.Errorf("desktop_dir_unavailable")
}

func (realWindowsShortcutBackend) WriteShortcut(lnkPath, targetExe, args, workDir, iconLocation, description string) error {
	ps := fmt.Sprintf(
		`$s = (New-Object -ComObject WScript.Shell).CreateShortcut(%s); $s.TargetPath = %s; $s.Arguments = %s; $s.WorkingDirectory = %s; $s.IconLocation = %s; $s.Description = %s; $s.Save()`,
		platform.PowerShellLiteral(lnkPath),
		platform.PowerShellLiteral(targetExe),
		platform.PowerShellLiteral(args),
		platform.PowerShellLiteral(workDir),
		platform.PowerShellLiteral(iconLocation),
		platform.PowerShellLiteral(description),
	)
	out, err := platform.WindowsPowerShellCommand(ps).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (realWindowsShortcutBackend) NotifyShell() {
	const (
		shcneAssocChanged = 0x08000000
		shcnfIDList       = 0x0000
	)
	_, _, _ = procSHChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
}

func (realWindowsShortcutBackend) EnvMap() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	return env
}

// Inspect returns the current Windows desktop Kimi.lnk takeover status.
func (m *Manager) Inspect() Status {
	return inspectWindowsShortcutCore(m.opts.StateDir, m.opts.DesktopExe, realWindowsShortcutBackend{})
}

// Enable takes over the Windows desktop Kimi.lnk safely and reversibly.
func (m *Manager) Enable() (Status, error) {
	return enableWindowsShortcutCore(m.opts.StateDir, m.opts.DesktopExe, realWindowsShortcutBackend{})
}

// Disable restores the backed-up Windows desktop Kimi.lnk and records opt-out.
func (m *Manager) Disable() (Status, error) {
	return restoreWindowsShortcutCore(m.opts.StateDir, m.opts.DesktopExe, realWindowsShortcutBackend{}, true)
}

// Reveal opens Explorer selecting the desktop Kimi.lnk.
func (m *Manager) Reveal() error {
	st := m.Inspect()
	if st.TargetPath == "" {
		return fmt.Errorf("desktop_shortcut_absent")
	}
	cmd := exec.Command("explorer.exe", "/select,"+st.TargetPath)
	return cmd.Start()
}

// EnableWindowsShortcut is a convenience entrypoint for the Windows installer.
func EnableWindowsShortcut(stateDir, desktopExe string) (Status, error) {
	return enableWindowsShortcutCore(stateDir, desktopExe, realWindowsShortcutBackend{})
}

// RestoreWindowsShortcutForUninstall restores any taken-over desktop Kimi.lnk
// cleanly before uninstall removes KimiWorkPlus.exe.
func RestoreWindowsShortcutForUninstall(stateDir string) (Status, error) {
	st, err := restoreWindowsShortcutCore(stateDir, "", realWindowsShortcutBackend{}, false)
	if err == nil && strings.TrimSpace(stateDir) != "" {
		_ = os.RemoveAll(winShortcutDir(stateDir))
	}
	return st, err
}
