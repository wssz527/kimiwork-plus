//go:build windows

package extbridge

import (
	"context"
	"errors"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

const (
	winInternetSettingsKey         = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	winInternetOptionRefresh       = 37
	winInternetOptionSettingsChg   = 39
)

var (
	modWininet            = syscall.NewLazyDLL("wininet.dll")
	procInternetSetOption = modWininet.NewProc("InternetSetOptionW")
)

func notifyWindowsProxyChanged() {
	if procInternetSetOption.Find() != nil {
		return
	}
	_, _, _ = procInternetSetOption.Call(0, uintptr(winInternetOptionSettingsChg), 0, 0)
	_, _, _ = procInternetSetOption.Call(0, uintptr(winInternetOptionRefresh), 0, 0)
}

func readWindowsInternetSettings(selfPort int) (autoURL string, hasAutoURL bool, chain SystemProxyChain) {
	key, err := registry.OpenKey(registry.CURRENT_USER, winInternetSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return "", false, SystemProxyChain{}
	}
	defer key.Close()

	if u, _, err := key.GetStringValue("AutoConfigURL"); err == nil {
		autoURL = strings.TrimSpace(u)
		hasAutoURL = autoURL != ""
	}
	enabled, kind, err := key.GetIntegerValue("ProxyEnable")
	if err == nil && kind == registry.DWORD && enabled == 1 {
		server, _, sErr := key.GetStringValue("ProxyServer")
		if sErr == nil && strings.TrimSpace(server) != "" {
			override, _, _ := key.GetStringValue("ProxyOverride")
			chain = ParseWindowsSystemProxy(enabled, server, override, selfPort)
		}
	}
	return autoURL, hasAutoURL, chain
}

func detectSystemProxyChain(_ context.Context, selfPort int) SystemProxyChain {
	_, _, chain := readWindowsInternetSettings(selfPort)
	return chain
}

func inspectSystemProxy(_ context.Context, port int) SystemProxyStatus {
	st := SystemProxyStatus{
		Supported: true,
		Services:  []string{"Windows"},
	}
	autoURL, hasAuto, chain := readWindowsInternetSettings(port)
	if chain.Active {
		st.ChainedProxy = chain.Summary
	}
	if hasAuto {
		st.ConfiguredURL = autoURL
		if IsOurPACURL(autoURL, port) {
			st.Active = true
		} else if !IsOurPACURL(autoURL, 0) {
			st.ConflictPAC = true
			st.ConflictPACURL = autoURL
		}
	}
	return st
}

// applySystemProxy writes HKCU AutoConfigURL (no UAC needed) and broadcasts a
// WinINET refresh so Chrome and Edge adopt extbridge.pac immediately.
func applySystemProxy(_ context.Context, stateDir, pacURL string) error {
	curURL, hasAuto, _ := readWindowsInternetSettings(0)
	if hasAuto && !IsOurPACURL(curURL, 0) {
		return errors.New("sysproxy_conflict_pac")
	}
	backup := readSysProxyBackup(stateDir)
	if !hasAuto && !backup.WinHadURL && backup.WinPreviousURL == "" {
		_ = writeSysProxyBackup(stateDir, sysProxyBackup{
			WinHadURL:      false,
			WinPreviousURL: "",
		})
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, winInternetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return errors.New("sysproxy_apply_failed: " + err.Error())
	}
	defer key.Close()
	if err := key.SetStringValue("AutoConfigURL", pacURL); err != nil {
		return errors.New("sysproxy_apply_failed: " + err.Error())
	}
	notifyWindowsProxyChanged()
	return nil
}

// restoreSystemProxy removes KimiWork +'s HKCU AutoConfigURL (never touching a
// third-party PAC URL) and broadcasts a WinINET refresh.
func restoreSystemProxy(_ context.Context, stateDir string, _ int) error {
	curURL, hasAuto, _ := readWindowsInternetSettings(0)
	if !hasAuto || !IsOurPACURL(curURL, 0) {
		removeSysProxyBackup(stateDir)
		return nil
	}
	backup := readSysProxyBackup(stateDir)
	key, err := registry.OpenKey(registry.CURRENT_USER, winInternetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return errors.New("sysproxy_restore_failed: " + err.Error())
	}
	defer key.Close()
	if backup.WinHadURL && backup.WinPreviousURL != "" && !IsOurPACURL(backup.WinPreviousURL, 0) {
		if err := key.SetStringValue("AutoConfigURL", backup.WinPreviousURL); err != nil {
			return errors.New("sysproxy_restore_failed: " + err.Error())
		}
	} else {
		if err := key.DeleteValue("AutoConfigURL"); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return errors.New("sysproxy_restore_failed: " + err.Error())
		}
	}
	notifyWindowsProxyChanged()
	removeSysProxyBackup(stateDir)
	return nil
}

func installCATrustAndApplySystemProxy(ctx context.Context, caCertPath, stateDir, pacURL string) (pacConflict bool, err error) {
	if err := installCATrust(ctx, caCertPath); err != nil {
		return false, err
	}
	if err := applySystemProxy(ctx, stateDir, pacURL); err != nil {
		if err.Error() == "sysproxy_conflict_pac" {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

func restoreSystemProxyAndUninstallCATrust(ctx context.Context, caCertPath, sha1Hex, stateDir string, port int) error {
	_ = restoreSystemProxy(ctx, stateDir, port)
	return uninstallCATrust(ctx, caCertPath, sha1Hex)
}

func systemProxySilentLifecycle() bool {
	return true
}
