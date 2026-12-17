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

func inspectSystemProxy(ctx context.Context, port int) SystemProxyStatus {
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
		lease, _ := ReadSharedLease(DefaultSharedLeasePath())
		cls := ClassifyPACURL(autoURL, port, &lease)
		switch cls.Kind {
		case PACOwnerSelf:
			st.Active = cls.MatchesOwnPort
		case PACOwnerSibling:
			sib := *cls.Sibling
			sib.Alive = ProbeSiblingAlive(ctx, sib.PACURL, sib.Port)
			st.SiblingOwner = &sib
		case PACOwnerThirdParty:
			st.ConflictPAC = true
			st.ConflictPACURL = autoURL
		}
	}
	return st
}

// applySystemProxy writes HKCU AutoConfigURL (no UAC needed) and broadcasts a
// WinINET refresh so Chrome and Edge adopt /kwp-extbridge.pac immediately.
// Genuine third-party PAC scripts are never overwritten; a sibling Kimi Plus
// app's PAC may be handed over peacefully while preserving originalProxy.
func applySystemProxy(_ context.Context, stateDir, pacURL string) error {
	leasePath := DefaultSharedLeasePath()
	lease, _ := ReadSharedLease(leasePath)
	curURL, hasAuto, _ := readWindowsInternetSettings(0)
	cls := ClassifyPACURL(curURL, 0, &lease)
	if hasAuto && cls.Kind == PACOwnerThirdParty {
		return errors.New("sysproxy_conflict_pac")
	}
	backup := readSysProxyBackup(stateDir)
	if !hasAuto {
		if !backup.WinHadURL && backup.WinPreviousURL == "" {
			_ = writeSysProxyBackup(stateDir, sysProxyBackup{
				WinHadURL:      false,
				WinPreviousURL: "",
			})
		}
		ensureSharedOriginalWinBackup(leasePath, false, "")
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
	claimSharedLeaseOwnership(leasePath, port, pacURL)
	return nil
}

// restoreSystemProxy removes KimiWork +'s HKCU AutoConfigURL (never touching a
// sibling app's or third-party PAC URL) and broadcasts a WinINET refresh.
func restoreSystemProxy(_ context.Context, stateDir string, _ int) error {
	leasePath := DefaultSharedLeasePath()
	lease, _ := ReadSharedLease(leasePath)
	curURL, hasAuto, _ := readWindowsInternetSettings(0)
	cls := ClassifyPACURL(curURL, 0, &lease)
	if !hasAuto || cls.Kind != PACOwnerSelf {
		removeSysProxyBackup(stateDir)
		if cls.Kind != PACOwnerSibling {
			releaseSharedLeaseOwnership(leasePath, false)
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
	origCls := ClassifyPACURL(origURL, 0, &lease)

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
	releaseSharedLeaseOwnership(leasePath, true)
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
