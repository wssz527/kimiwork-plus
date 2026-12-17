package kimi

import (
	"strings"

	"github.com/wssz527/kimiwork-plus/internal/winlnk"
)

var shellLinkCLSID = [16]byte{
	0x01, 0x14, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00,
	0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46,
}

const (
	lnkHeaderSize         = 0x4c
	lnkHasTargetIDList    = 1 << 0
	lnkHasLinkInfo        = 1 << 1
	lnkHasName            = 1 << 2
	lnkHasRelativePath    = 1 << 3
	lnkHasWorkingDir      = 1 << 4
	lnkHasArguments       = 1 << 5
	lnkHasIconLocation    = 1 << 6
	lnkIsUnicode          = 1 << 7
	lnkVolumeAndLocalPath = 1 << 0
	lnkEnvVarBlockSig     = 0xa0000001
	lnkEnvVarBlockSize    = 0x00000314
)

// windowsShortcutFolders is where the installer puts its shortcut and where a
// user's copy would be. These are the physical folder names, which stay English
// on every display language; only the names Explorer shows are localized.
func windowsShortcutFolders(env map[string]string) []string {
	var folders []string
	if profile, ok := lookupCaseInsensitive(env, "USERPROFILE"); ok && profile != "" {
		folders = append(folders, winJoin(profile, "Desktop"))
	}
	if publicDir, ok := lookupCaseInsensitive(env, "PUBLIC"); ok && publicDir != "" {
		folders = append(folders, winJoin(publicDir, "Desktop"))
	}
	// Desktop backup moves the per-user Desktop under OneDrive; the profile
	// folder itself then has no Desktop at all.
	if oneDrive, ok := lookupCaseInsensitive(env, "ONEDRIVE"); ok && oneDrive != "" {
		folders = append(folders, winJoin(oneDrive, "Desktop"))
	}
	if appData, ok := lookupCaseInsensitive(env, "APPDATA"); ok && appData != "" {
		folders = append(folders, winJoin(appData, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if progData, ok := lookupCaseInsensitive(env, "PROGRAMDATA"); ok && progData != "" {
		folders = append(folders, winJoin(progData, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	return folders
}

// parseWindowsShortcutTarget extracts the local target executable path from a
// Windows Shell Link (.lnk) binary without invoking COM or PowerShell.
func parseWindowsShortcutTarget(data []byte, env map[string]string) string {
	return winlnk.ParseTarget(data, env)
}

func expandWindowsEnv(path string, env map[string]string) string {
	return winlnk.ExpandEnv(path, env)
}

func lookupCaseInsensitive(env map[string]string, wanted string) (string, bool) {
	if val, ok := env[wanted]; ok {
		return val, true
	}
	for k, v := range env {
		if strings.EqualFold(k, wanted) {
			return v, true
		}
	}
	return "", false
}
