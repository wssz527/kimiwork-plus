//go:build windows

package launcher

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32DLL         = syscall.NewLazyDLL("shell32.dll")
	procSHChangeNotify = shell32DLL.NewProc("SHChangeNotify")
)

type realWindowsShortcutBackend struct{}

func (realWindowsShortcutBackend) DesktopDir() (string, error) {
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0); err == nil && dir != "" {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return dir, nil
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

// IShellLinkW and IPersistFile keep both the link path and arguments in UTF-16.
// The legacy WScript shortcut writer loses characters outside the system code page.
type shellLinkW struct {
	vtbl *struct {
		queryInterface, addRef, release              uintptr
		getPath, getIDList, setIDList                uintptr
		getDescription, setDescription               uintptr
		getWorkingDirectory, setWorkingDirectory     uintptr
		getArguments, setArguments                   uintptr
		getHotkey, setHotkey, getShowCmd, setShowCmd uintptr
		getIconLocation, setIconLocation             uintptr
		setRelativePath, resolve, setPath            uintptr
	}
}

type persistFile struct {
	vtbl *struct {
		queryInterface, addRef, release uintptr
		getClassID, isDirty, load, save uintptr
	}
}

func shellResult(operation string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s: HRESULT %#x", operation, uint32(hr))
	}
	return nil
}

func (realWindowsShortcutBackend) WriteShortcut(lnkPath, targetExe, args, workDir, iconLocation, description string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		return err
	}
	defer windows.CoUninitialize()
	classID, _ := windows.GUIDFromString("{00021401-0000-0000-C000-000000000046}")
	linkID, _ := windows.GUIDFromString("{000214F9-0000-0000-C000-000000000046}")
	persistID, _ := windows.GUIDFromString("{0000010B-0000-0000-C000-000000000046}")
	var link *shellLinkW
	create := windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	hr, _, _ := create.Call(uintptr(unsafe.Pointer(&classID)), 0, windows.CLSCTX_INPROC_SERVER, uintptr(unsafe.Pointer(&linkID)), uintptr(unsafe.Pointer(&link)))
	if err := shellResult("CoCreateInstance", hr); err != nil {
		return err
	}
	defer syscall.SyscallN(link.vtbl.release, uintptr(unsafe.Pointer(link)))
	for _, field := range []struct {
		name   string
		setter uintptr
		value  string
	}{
		{"SetPath", link.vtbl.setPath, targetExe},
		{"SetArguments", link.vtbl.setArguments, args},
		{"SetWorkingDirectory", link.vtbl.setWorkingDirectory, workDir},
		{"SetDescription", link.vtbl.setDescription, description},
	} {
		value, err := windows.UTF16PtrFromString(field.value)
		if err != nil {
			return err
		}
		hr, _, _ = syscall.SyscallN(field.setter, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(value)))
		if err := shellResult(field.name, hr); err != nil {
			return err
		}
	}
	icon, err := windows.UTF16PtrFromString(strings.TrimSuffix(iconLocation, ",0"))
	if err != nil {
		return err
	}
	hr, _, _ = syscall.SyscallN(link.vtbl.setIconLocation, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(icon)), 0)
	if err := shellResult("SetIconLocation", hr); err != nil {
		return err
	}
	var file *persistFile
	hr, _, _ = syscall.SyscallN(link.vtbl.queryInterface, uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&persistID)), uintptr(unsafe.Pointer(&file)))
	if err := shellResult("IPersistFile", hr); err != nil {
		return err
	}
	defer syscall.SyscallN(file.vtbl.release, uintptr(unsafe.Pointer(file)))
	path, err := windows.UTF16PtrFromString(lnkPath)
	if err != nil {
		return err
	}
	hr, _, _ = syscall.SyscallN(file.vtbl.save, uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(path)), 1)
	return shellResult("Save", hr)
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

func (m *Manager) RefreshManagedShortcut() error {
	manifest, ok := readWinShortcutManifest(m.opts.StateDir)
	if !ok || !manifest.Enabled || manifest.OptedOut || manifest.LaunchArguments != "--launch-kimi" {
		return nil
	}
	_, err := writeWindowsShortcutCore(m.opts.StateDir, m.opts.DesktopExe, realWindowsShortcutBackend{}, true)
	return err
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
