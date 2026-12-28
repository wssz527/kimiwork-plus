package launcher

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildTestLnk synthesizes a valid minimal Windows Shell Link (.lnk) with a
// LocalBasePath so ParseWindowsShortcutTarget extracts target verbatim.
func buildTestLnk(target string) []byte {
	var buf bytes.Buffer
	header := make([]byte, 0x4c)
	binary.LittleEndian.PutUint32(header[0:4], 0x4c)
	// ShellLink CLSID {00021401-0000-0000-C000-000000000046}
	copy(header[4:20], []byte{0x01, 0x14, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46})
	// LinkFlags: HasLinkInfo (1 << 1)
	binary.LittleEndian.PutUint32(header[20:24], 1<<1)
	buf.Write(header)

	// LinkInfo: HeaderSize=0x1c, Flags=VolumeIDAndLocalBasePath(1)
	localBytes := append([]byte(target), 0)
	suffixBytes := []byte{0}
	headerSize := uint32(0x1c)
	localOffset := headerSize
	suffixOffset := localOffset + uint32(len(localBytes))
	infoSize := suffixOffset + uint32(len(suffixBytes))

	info := make([]byte, infoSize)
	binary.LittleEndian.PutUint32(info[0:4], infoSize)
	binary.LittleEndian.PutUint32(info[4:8], headerSize)
	binary.LittleEndian.PutUint32(info[8:12], 1) // VolumeIDAndLocalBasePath
	binary.LittleEndian.PutUint32(info[16:20], localOffset)
	binary.LittleEndian.PutUint32(info[24:28], suffixOffset)
	copy(info[localOffset:], localBytes)
	copy(info[suffixOffset:], suffixBytes)
	buf.Write(info)
	return buf.Bytes()
}

type fakeWinBackend struct {
	desktopDir string
	notified   int
	lastArgs   string
	lastIcon   string
	env        map[string]string
}

func (f *fakeWinBackend) DesktopDir() (string, error) { return f.desktopDir, nil }
func (f *fakeWinBackend) NotifyShell()                { f.notified++ }
func (f *fakeWinBackend) EnvMap() map[string]string   { return f.env }
func (f *fakeWinBackend) WriteShortcut(lnkPath, targetExe, args, workDir, iconLocation, description string) error {
	if filepath.Ext(lnkPath) != ".lnk" {
		return os.ErrInvalid
	}
	f.lastArgs = args
	f.lastIcon = iconLocation
	return os.WriteFile(lnkPath, buildTestLnk(targetExe), 0o644)
}

func TestWindowsShortcutTakeoverAndRestoreLifecycle(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	desktopDir := filepath.Join(root, "Desktop")
	if err := os.MkdirAll(desktopDir, 0o755); err != nil {
		t.Fatal(err)
	}
	desktopExe := filepath.Join(root, "KimiWorkPlus.exe")
	if err := os.WriteFile(desktopExe, []byte("exe"), 0o755); err != nil {
		t.Fatal(err)
	}

	backend := &fakeWinBackend{desktopDir: desktopDir}

	// 1. Absent shortcut must not be created.
	st := inspectWindowsShortcutCore(stateDir, desktopExe, backend)
	if st.State != StateAbsent || st.CanEnable || st.Enabled {
		t.Fatalf("expected absent state, got %+v", st)
	}
	if _, err := enableWindowsShortcutCore(stateDir, desktopExe, backend); err == nil {
		t.Fatal("expected error when shortcut is absent")
	}

	// 2. Foreign shortcut pointing to notepad.exe must not be touched.
	lnkPath := filepath.Join(desktopDir, "Kimi.lnk")
	foreignBytes := buildTestLnk(`C:\Windows\System32\notepad.exe`)
	if err := os.WriteFile(lnkPath, foreignBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	st = inspectWindowsShortcutCore(stateDir, desktopExe, backend)
	if st.State != StateForeign || st.CanEnable {
		t.Fatalf("expected foreign state, got %+v", st)
	}

	// 3. Legitimate Kimi.exe shortcut -> take over cleanly, preserve original bytes & icon.
	origTarget := `C:\Users\tester\AppData\Local\Programs\Kimi\Kimi.exe`
	origBytes := buildTestLnk(origTarget)
	if err := os.WriteFile(lnkPath, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	st = inspectWindowsShortcutCore(stateDir, desktopExe, backend)
	if st.State != StateAvailable || !st.CanEnable || st.KimiExecutable != origTarget {
		t.Fatalf("expected available state, got %+v", st)
	}

	st, err := enableWindowsShortcutCore(stateDir, desktopExe, backend)
	if err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if !st.Enabled || st.State != StateActive || !st.CanRestore {
		t.Fatalf("expected active state after enable, got %+v", st)
	}
	if backend.lastArgs != `--launch-kimi --state-dir "`+stateDir+`"` || backend.lastIcon != origTarget+",0" {
		t.Fatalf("unexpected shortcut args/icon: args=%q icon=%q", backend.lastArgs, backend.lastIcon)
	}
	if RecordedOriginalKimiExecutable(stateDir) != origTarget {
		t.Fatalf("recorded original target mismatch: %q", RecordedOriginalKimiExecutable(stateDir))
	}

	// Idempotent re-enable does not corrupt backup.
	if _, err := enableWindowsShortcutCore(stateDir, desktopExe, backend); err != nil {
		t.Fatalf("idempotent enable failed: %v", err)
	}

	manifest, ok := readWinShortcutManifest(stateDir)
	if !ok || backend.notified != 1 {
		t.Fatal("unchanged shortcut was rewritten")
	}
	manifest.LaunchArguments = "--launch-kimi"
	if err := writeWinShortcutManifest(stateDir, manifest); err != nil {
		t.Fatal(err)
	}
	if st := inspectWindowsShortcutCore(stateDir, desktopExe, backend); !st.Enabled || !st.CanEnable || !st.CanRestore {
		t.Fatalf("legacy managed link cannot refresh: %+v", st)
	}
	if st := inspectWindowsShortcutCore(stateDir, "", backend); st.CanEnable || !st.CanRestore {
		t.Fatal("restore-only operation offered an upgrade")
	}
	if st, err := writeWindowsShortcutCore(stateDir, desktopExe, backend, true); err != nil || !st.Enabled || st.CanEnable || backend.notified != 2 {
		t.Fatalf("legacy refresh failed: %+v %v", st, err)
	}

	// 4. User disables -> restores verbatim original bytes & records opt-out.
	st, err = restoreWindowsShortcutCore(stateDir, desktopExe, backend, true)
	if err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if st.Enabled || st.State != StateAvailable || !st.OptedOut || !IsWindowsShortcutOptedOut(stateDir) {
		t.Fatalf("expected restored available+optedOut state, got %+v", st)
	}
	restoredBytes, err := os.ReadFile(lnkPath)
	if err != nil || !bytes.Equal(restoredBytes, origBytes) {
		t.Fatalf("restored bytes do not match original .lnk")
	}

	if st, err := writeWindowsShortcutCore(stateDir, desktopExe, backend, true); err != nil || st.Enabled || !st.OptedOut {
		t.Fatalf("automatic refresh reverted user opt-out: %+v %v", st, err)
	}

	// 5. Re-enable, then simulate user manually modifying Kimi.lnk -> conflict, refuse overwrite!
	if _, err := enableWindowsShortcutCore(stateDir, desktopExe, backend); err != nil {
		t.Fatalf("re-enable failed: %v", err)
	}
	if IsWindowsShortcutOptedOut(stateDir) {
		t.Fatal("opt-out should clear after explicit re-enable")
	}
	customBytes := buildTestLnk(`C:\Tools\CustomLauncher.exe`)
	if err := os.WriteFile(lnkPath, customBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	st = inspectWindowsShortcutCore(stateDir, desktopExe, backend)
	if st.State != StateConflict || st.Enabled || st.CanEnable || st.CanRestore {
		t.Fatalf("expected conflict state for user-modified shortcut, got %+v", st)
	}
	if _, err := restoreWindowsShortcutCore(stateDir, desktopExe, backend, true); err == nil {
		t.Fatal("expected conflict error when restoring user-modified shortcut")
	}
	afterBytes, _ := os.ReadFile(lnkPath)
	if !bytes.Equal(afterBytes, customBytes) {
		t.Fatal("user-modified shortcut must never be overwritten")
	}
}

func TestWindowsShortcutAmbiguousAndOfficialOverwrite(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	desktopDir := filepath.Join(root, "Desktop")
	if err := os.MkdirAll(filepath.Join(desktopDir, "Kimi"), 0o755); err != nil {
		t.Fatal(err)
	}
	desktopExe := filepath.Join(root, "KimiWorkPlus.exe")
	_ = os.WriteFile(desktopExe, []byte("exe"), 0o755)
	origTarget := `C:\Users\tester\AppData\Local\Programs\Kimi\Kimi.exe`
	_ = os.WriteFile(filepath.Join(desktopDir, "Kimi.lnk"), buildTestLnk(origTarget), 0o644)
	_ = os.WriteFile(filepath.Join(desktopDir, "Kimi", "Kimi.lnk"), buildTestLnk(origTarget), 0o644)

	backend := &fakeWinBackend{desktopDir: desktopDir}
	st := inspectWindowsShortcutCore(stateDir, desktopExe, backend)
	if st.State != StateAmbiguous || st.CanEnable {
		t.Fatalf("expected ambiguous state, got %+v", st)
	}

	// Remove duplicate so only one remains; enable then simulate official Kimi updater overwriting Kimi.lnk.
	_ = os.RemoveAll(filepath.Join(desktopDir, "Kimi"))
	if _, err := enableWindowsShortcutCore(stateDir, desktopExe, backend); err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	newOfficialTarget := `C:\Users\tester\AppData\Local\Programs\Kimi\Kimi.exe`
	freshOfficialBytes := append(buildTestLnk(newOfficialTarget), 0x00, 0x00)
	_ = os.WriteFile(filepath.Join(desktopDir, "Kimi.lnk"), freshOfficialBytes, 0o644)

	st, err := writeWindowsShortcutCore(stateDir, desktopExe, backend, true)
	if err != nil || st.State != StateAvailable || !st.CanEnable || st.Detail != "overwritten_by_official" || backend.notified != 1 {
		t.Fatalf("expected available/overwritten_by_official after official update, got %+v", st)
	}
}

func TestDarwinManagedLauncherLifecycleAndMarkerGuard(t *testing.T) {
	root := t.TempDir()
	appsDir := filepath.Join(root, "Applications")
	stateDir := filepath.Join(root, "state")
	desktopExe := filepath.Join(root, "Kimi Work+.app", "Contents", "MacOS", "KimiWorkPlus")
	officialApp := filepath.Join(root, "Official", "Kimi.app")
	if err := os.MkdirAll(filepath.Join(officialApp, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(officialApp, "Contents", "Info.plist"), []byte(`<plist><dict><key>CFBundleIconFile</key><string>icon.icns</string></dict></plist>`), 0o644)
	iconData := []byte("icns-fake-payload")
	_ = os.WriteFile(filepath.Join(officialApp, "Contents", "Resources", "icon.icns"), iconData, 0o644)

	st := inspectDarwinLauncherCore(appsDir, filepath.Join(officialApp, "Contents", "MacOS", "Kimi"))
	if st.State != StateAvailable || !st.CanEnable || st.Enabled {
		t.Fatalf("expected available darwin launcher, got %+v", st)
	}

	st, err := enableDarwinLauncherCore(appsDir, stateDir, desktopExe, filepath.Join(officialApp, "Contents", "MacOS", "Kimi"))
	if err != nil {
		t.Fatalf("enable darwin launcher failed: %v", err)
	}
	if !st.Enabled || st.State != StateActive || !st.CanRestore {
		t.Fatalf("expected active darwin launcher, got %+v", st)
	}
	copiedIcon, err := os.ReadFile(filepath.Join(st.TargetPath, "Contents", "Resources", darwinLauncherIconTarget))
	if err != nil || !bytes.Equal(copiedIcon, iconData) {
		t.Fatalf("expected official icon copied into managed launcher")
	}
	scriptRaw, err := os.ReadFile(darwinLauncherExecPath(st.TargetPath))
	if err != nil || !strings.Contains(string(scriptRaw), darwinLauncherMarker) || !strings.Contains(string(scriptRaw), "--launch-kimi") {
		t.Fatalf("unexpected launcher script: %v %s", err, string(scriptRaw))
	}

	// Disable cleanly removes owned bundle.
	st, err = disableDarwinLauncherCore(appsDir, officialApp)
	if err != nil || st.Enabled || st.State != StateAvailable {
		t.Fatalf("disable failed: st=%+v err=%v", st, err)
	}
	if _, err := os.Stat(st.TargetPath); !os.IsNotExist(err) {
		t.Fatalf("expected managed launcher removed, stat err=%v", err)
	}

	// Foreign bundle at same name without ownership marker -> conflict, never deleted!
	foreignApp := darwinLauncherBundlePath(appsDir)
	_ = os.MkdirAll(filepath.Join(foreignApp, "Contents", "MacOS"), 0o755)
	_ = os.WriteFile(darwinLauncherExecPath(foreignApp), []byte("#!/bin/sh\necho user-app\n"), 0o755)
	st = inspectDarwinLauncherCore(appsDir, officialApp)
	if st.State != StateConflict || st.CanEnable || st.CanRestore {
		t.Fatalf("expected conflict on foreign app, got %+v", st)
	}
	if _, err := disableDarwinLauncherCore(appsDir, officialApp); err == nil {
		t.Fatal("expected error refusing to delete non-owned bundle")
	}
	if _, err := os.Stat(foreignApp); err != nil {
		t.Fatalf("foreign app must remain untouched: %v", err)
	}
}
