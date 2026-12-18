//go:build !darwin && !windows

package extbridge

import (
	"context"
	"errors"
)

func detectSystemProxyChain(context.Context, int) SystemProxyChain {
	return SystemProxyChain{}
}

func inspectSystemProxy(context.Context, Profile, int) SystemProxyStatus {
	return SystemProxyStatus{Supported: false}
}

func applySystemProxy(context.Context, Profile, string, string) error {
	return errors.New("sysproxy_unsupported_platform")
}

func restoreSystemProxy(context.Context, Profile, string, int) error {
	return nil
}

func installCATrustAndApplySystemProxy(ctx context.Context, _ Profile, caCertPath, _ string, _ string) (bool, error) {
	return false, installCATrust(ctx, caCertPath)
}

func restoreSystemProxyAndUninstallCATrust(ctx context.Context, _ Profile, caCertPath, sha1Hex, _ string, _ int) error {
	return uninstallCATrust(ctx, caCertPath, sha1Hex)
}

func systemProxySilentLifecycle() bool {
	return false
}

func tryLockPAC(fd uintptr) error { return nil }
