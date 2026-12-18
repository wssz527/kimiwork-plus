//go:build windows

package extbridge

import (
	"context"
	"errors"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	winInternetSettingsKey       = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	winInternetOptionRefresh     = 37
	winInternetOptionSettingsChg = 39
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

func readWindowsInternetSettings(selfPort int) (autoURL string, chain SystemProxyChain, readErr error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, winInternetSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return "", SystemProxyChain{}, err
	}
	defer key.Close()

	if u, _, err := key.GetStringValue("AutoConfigURL"); err == nil {
		autoURL = strings.TrimSpace(u)
	} else if !errors.Is(err, registry.ErrNotExist) {
		return "", SystemProxyChain{}, err
	}
	enabled, kind, err := key.GetIntegerValue("ProxyEnable")
	if err == nil && kind == registry.DWORD && enabled == 1 {
		server, _, sErr := key.GetStringValue("ProxyServer")
		if sErr == nil && strings.TrimSpace(server) != "" {
			override, _, _ := key.GetStringValue("ProxyOverride")
			chain = ParseWindowsSystemProxy(enabled, server, override, selfPort)
		}
	}
	return autoURL, chain, nil
}

func detectSystemProxyChain(_ context.Context, selfPort int) SystemProxyChain {
	_, chain, _ := readWindowsInternetSettings(selfPort)
	return chain
}

func inspectSystemProxy(ctx context.Context, profile Profile, port int) SystemProxyStatus {
	st := SystemProxyStatus{
		Supported: true,
		Services:  []string{"Windows"},
	}
	autoURL, chain, readErr := readWindowsInternetSettings(port)
	if readErr != nil {
		st.CheckError = "sysproxy_read_failed"
		return st
	}
	if chain.Active {
		st.ChainedProxy = chain.Summary
	}
	// The manager classifies the single WinINET URL against its shared lease.
	st.ConfiguredURL = autoURL
	return st
}

// applySystemProxy writes HKCU AutoConfigURL (no UAC needed) and broadcasts a
// WinINET refresh so Chrome and Edge adopt the profile's PAC URL immediately.
// Genuine third-party PAC scripts are never overwritten; a sibling Kimi Plus
// app's PAC may be handed over peacefully while preserving originalProxy.
func applySystemProxy(ctx context.Context, profile Profile, stateDir, pacURL string) error {
	leasePath := DefaultSharedLeasePath()
	lease, _ := ReadSharedLease(leasePath)
	curURL, _, readErr := readWindowsInternetSettings(0)
	if readErr != nil {
		return errors.New("sysproxy_read_failed: " + readErr.Error())
	}
	cls := ClassifyPACURLWithProfile(profile, curURL, 0, &lease)
	if cls.Kind == PACOwnerSibling && !handoverAllowed(ctx) {
		return errors.New("sysproxy_owner_changed")
	}
	if cls.Kind == PACOwnerThirdParty {
		return errors.New("sysproxy_conflict_pac")
	}
	if curURL == "" {
		// A user clearing the PAC supersedes any stale pre-takeover backup.
		if writeSysProxyBackup(stateDir, sysProxyBackup{}) != nil || saveOriginalProxy(leasePath, profile, SharedOriginalProxy{}) != nil {
			return errors.New("sysproxy_backup_failed")
		}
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
	_, port, _ := parseLoopbackPACURL(pacURL)
	claimSharedLeaseOwnership(leasePath, profile, port, pacURL)
	return nil
}

// restoreSystemProxy removes this app's HKCU AutoConfigURL (never touching a
// sibling app's or third-party PAC URL) and broadcasts a WinINET refresh.
func restoreSystemProxy(_ context.Context, profile Profile, stateDir string, _ int) error {
	leasePath := DefaultSharedLeasePath()
	lease, _ := ReadSharedLease(leasePath)
	curURL, _, readErr := readWindowsInternetSettings(0)
	if readErr != nil {
		return errors.New("sysproxy_read_failed: " + readErr.Error())
	}
	cls := ClassifyPACURLWithProfile(profile, curURL, 0, &lease)
	if cls.Kind != PACOwnerSelf {
		removeSysProxyBackup(stateDir)
		if cls.Kind != PACOwnerSibling {
			releaseSharedLeaseOwnership(leasePath, profile, false)
		}
		return nil
	}
	backup := readSysProxyBackup(stateDir)
	hadOrig := backup.WinHadURL
	origURL := backup.WinPreviousURL
	if lease.OriginalProxy != nil {
		hadOrig = lease.OriginalProxy.WinHadURL
		origURL = lease.OriginalProxy.WinPreviousURL
	}
	origCls := ClassifyPACURLWithProfile(profile, origURL, 0, &lease)

	key, err := registry.OpenKey(registry.CURRENT_USER, winInternetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return errors.New("sysproxy_restore_failed: " + err.Error())
	}
	defer key.Close()
	if hadOrig && origURL != "" && origCls.Kind == PACOwnerThirdParty {
		if err := key.SetStringValue("AutoConfigURL", origURL); err != nil {
			return errors.New("sysproxy_restore_failed: " + err.Error())
		}
	} else {
		if err := key.DeleteValue("AutoConfigURL"); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return errors.New("sysproxy_restore_failed: " + err.Error())
		}
	}
	notifyWindowsProxyChanged()
	removeSysProxyBackup(stateDir)
	releaseSharedLeaseOwnership(leasePath, profile, true)
	return nil
}

func installCATrustAndApplySystemProxy(ctx context.Context, profile Profile, caCertPath, stateDir, pacURL string) (pacConflict bool, err error) {
	if err := installCATrust(ctx, caCertPath); err != nil {
		return false, err
	}
	if err := applySystemProxy(ctx, profile, stateDir, pacURL); err != nil {
		if err.Error() == "sysproxy_conflict_pac" {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

func restoreSystemProxyAndUninstallCATrust(ctx context.Context, profile Profile, caCertPath, sha1Hex, stateDir string, port int) error {
	if err := restoreSystemProxy(ctx, profile, stateDir, port); err != nil {
		return err
	}
	return uninstallCATrust(ctx, caCertPath, sha1Hex)
}

func systemProxySilentLifecycle() bool {
	return true
}

func tryLockPAC(fd uintptr) error {
	return windows.LockFileEx(windows.Handle(fd), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}
