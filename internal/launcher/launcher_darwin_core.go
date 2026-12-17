package launcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	darwinLauncherAppName    = "Kimi（直连）.app"
	darwinLauncherExecName   = "kimi-managed-launcher"
	darwinLauncherMarker     = "# KIMIWORK_PLUS_MANAGED_LAUNCHER_V1"
	darwinLauncherBundleID   = "dev.kimi-work-plus.kimi-launcher"
	darwinLauncherIconTarget = "AppIcon.icns"
)

var plistIconRE = regexp.MustCompile(`<key>CFBundleIconFile</key>\s*<string>([^<]+)</string>`)

func shellSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func darwinLauncherBundlePath(appsDir string) string {
	return filepath.Join(appsDir, darwinLauncherAppName)
}

func darwinLauncherExecPath(appPath string) string {
	return filepath.Join(appPath, "Contents", "MacOS", darwinLauncherExecName)
}

// resolveOfficialDarwinAppRoot maps either ".../Kimi.app" or
// ".../Kimi.app/Contents/MacOS/Kimi" to ".../Kimi.app".
func resolveOfficialDarwinAppRoot(kimiExecutable string) string {
	p := strings.TrimSpace(kimiExecutable)
	if p == "" {
		if _, err := os.Stat("/Applications/Kimi.app"); err == nil {
			return "/Applications/Kimi.app"
		}
		return ""
	}
	clean := filepath.Clean(p)
	if strings.HasSuffix(clean, ".app") {
		return clean
	}
	const marker = ".app/Contents/"
	if idx := strings.Index(clean, marker); idx > 0 {
		return clean[:idx+len(".app")]
	}
	return ""
}

func findOfficialDarwinIcon(officialAppRoot string) string {
	if officialAppRoot == "" {
		return ""
	}
	resDir := filepath.Join(officialAppRoot, "Contents", "Resources")
	if plistRaw, err := os.ReadFile(filepath.Join(officialAppRoot, "Contents", "Info.plist")); err == nil {
		if m := plistIconRE.FindSubmatch(plistRaw); len(m) == 2 {
			name := strings.TrimSpace(string(m[1]))
			if name != "" {
				if !strings.HasSuffix(strings.ToLower(name), ".icns") {
					name += ".icns"
				}
				candidate := filepath.Join(resDir, filepath.Base(name))
				if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
					return candidate
				}
			}
		}
	}
	for _, fallback := range []string{"icon.icns", "electron.icns", "AppIcon.icns"} {
		candidate := filepath.Join(resDir, fallback)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func renderDarwinLauncherPlist(hasIcon bool) string {
	iconEntry := ""
	if hasIcon {
		iconEntry = fmt.Sprintf("  <key>CFBundleIconFile</key>\n  <string>%s</string>\n", darwinLauncherIconTarget)
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>zh_CN</string>
  <key>CFBundleDisplayName</key>
  <string>Kimi（直连）</string>
  <key>CFBundleExecutable</key>
  <string>%s</string>
%s  <key>CFBundleIdentifier</key>
  <string>%s</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>Kimi（直连）</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>1.0</string>
  <key>LSMinimumSystemVersion</key>
  <string>12.0</string>
  <key>LSUIElement</key>
  <true/>
</dict>
</plist>
`, darwinLauncherExecName, iconEntry, darwinLauncherBundleID)
}

func renderDarwinLauncherScript(desktopExe, stateDir, officialAppRoot string) string {
	return fmt.Sprintf(`#!/bin/sh
%s
set -u
KWP_EXE=%s
STATE_DIR=%s
OFFICIAL_APP=%s

pick_bin() {
  for candidate in "$KWP_EXE" "/Applications/Kimi Work+.app/Contents/MacOS/KimiWorkPlus" "$HOME/Applications/Kimi Work+.app/Contents/MacOS/KimiWorkPlus"; do
    if [ -n "$candidate" ] && [ -x "$candidate" ]; then
      printf '%%s' "$candidate"
      return 0
    fi
  done
  return 1
}

BIN="$(pick_bin || true)"
if [ -n "$BIN" ]; then
  if [ -n "$STATE_DIR" ]; then
    "$BIN" --launch-kimi --state-dir "$STATE_DIR" >/dev/null 2>&1 && exit 0
  else
    "$BIN" --launch-kimi >/dev/null 2>&1 && exit 0
  fi
fi

if [ -n "$OFFICIAL_APP" ] && [ -d "$OFFICIAL_APP" ]; then
  exec /usr/bin/open -a "$OFFICIAL_APP"
fi
exec /usr/bin/open -a "Kimi"
`, darwinLauncherMarker, shellSingleQuote(desktopExe), shellSingleQuote(stateDir), shellSingleQuote(officialAppRoot))
}

func isManagedDarwinLauncher(appPath string) (bool, error) {
	info, err := os.Lstat(appPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, errors.New("darwin_launcher_conflict")
	}
	execPath := darwinLauncherExecPath(appPath)
	if err := ensureNotSymlink(execPath); err != nil {
		return false, errors.New("darwin_launcher_conflict")
	}
	raw, err := os.ReadFile(execPath)
	if err != nil {
		return false, errors.New("darwin_launcher_conflict")
	}
	if !strings.Contains(string(raw), darwinLauncherMarker) {
		return false, errors.New("darwin_launcher_conflict")
	}
	return true, nil
}

func inspectDarwinLauncherCore(appsDir, officialKimiExe string) Status {
	st := Status{
		Platform:  "darwin",
		Supported: true,
		Kind:      KindDarwinApp,
	}
	if strings.TrimSpace(appsDir) == "" {
		st.State = StateUnavailable
		st.Detail = "applications_dir_unavailable"
		return st
	}
	appPath := darwinLauncherBundlePath(appsDir)
	st.TargetPath = appPath
	st.KimiExecutable = resolveOfficialDarwinAppRoot(officialKimiExe)

	managed, err := isManagedDarwinLauncher(appPath)
	if err != nil {
		st.State = StateConflict
		st.Detail = "darwin_launcher_conflict"
		return st
	}
	if managed {
		st.Enabled = true
		st.State = StateActive
		st.CanRestore = true
		return st
	}
	st.State = StateAvailable
	st.CanEnable = true
	return st
}

func enableDarwinLauncherCore(appsDir, stateDir, desktopExe, officialKimiExe string) (Status, error) {
	if strings.TrimSpace(appsDir) == "" {
		return Status{}, errors.New("applications_dir_unavailable")
	}
	desktopExe = strings.TrimSpace(desktopExe)
	if desktopExe == "" {
		return Status{}, errors.New("desktop_exe_missing")
	}
	appPath := darwinLauncherBundlePath(appsDir)
	if _, err := isManagedDarwinLauncher(appPath); err != nil {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), err
	}

	officialAppRoot := resolveOfficialDarwinAppRoot(officialKimiExe)
	contentsDir := filepath.Join(appPath, "Contents")
	macOSDir := filepath.Join(contentsDir, "MacOS")
	resDir := filepath.Join(contentsDir, "Resources")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), fmt.Errorf("darwin_launcher_write_failed: %w", err)
	}
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), fmt.Errorf("darwin_launcher_write_failed: %w", err)
	}

	hasIcon := false
	if iconSrc := findOfficialDarwinIcon(officialAppRoot); iconSrc != "" {
		if iconBytes, err := os.ReadFile(iconSrc); err == nil && len(iconBytes) > 0 {
			if err := writeFileAtomic(filepath.Join(resDir, darwinLauncherIconTarget), iconBytes, 0o644); err == nil {
				hasIcon = true
			}
		}
	}

	plist := renderDarwinLauncherPlist(hasIcon)
	if err := writeFileAtomic(filepath.Join(contentsDir, "Info.plist"), []byte(plist), 0o644); err != nil {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), fmt.Errorf("darwin_launcher_write_failed: %w", err)
	}
	script := renderDarwinLauncherScript(desktopExe, stateDir, officialAppRoot)
	if err := writeFileAtomic(darwinLauncherExecPath(appPath), []byte(script), 0o755); err != nil {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), fmt.Errorf("darwin_launcher_write_failed: %w", err)
	}
	return inspectDarwinLauncherCore(appsDir, officialKimiExe), nil
}

func disableDarwinLauncherCore(appsDir, officialKimiExe string) (Status, error) {
	if strings.TrimSpace(appsDir) == "" {
		return Status{}, errors.New("applications_dir_unavailable")
	}
	appPath := darwinLauncherBundlePath(appsDir)
	managed, err := isManagedDarwinLauncher(appPath)
	if err != nil {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), err
	}
	if !managed {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), nil
	}
	if err := os.RemoveAll(appPath); err != nil {
		return inspectDarwinLauncherCore(appsDir, officialKimiExe), fmt.Errorf("darwin_launcher_remove_failed: %w", err)
	}
	return inspectDarwinLauncherCore(appsDir, officialKimiExe), nil
}
