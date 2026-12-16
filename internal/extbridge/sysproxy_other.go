//go:build !darwin && !windows

package extbridge

import (
	"context"
	"errors"
)

func detectSystemProxyChain(context.Context, int) SystemProxyChain {
	return SystemProxyChain{}
}

func inspectSystemProxy(context.Context, int) SystemProxyStatus {
	return SystemProxyStatus{Supported: false}
}

func applySystemProxy(context.Context, string, string) error {
	return errors.New("sysproxy_unsupported_platform")
}

func restoreSystemProxy(context.Context, string, int) error {
	return nil
}

func installCATrustAndApplySystemProxy(ctx context.Context, caCertPath, _ string, _ string) (bool, error) {
	return false, installCATrust(ctx, caCertPath)
}

func restoreSystemProxyAndUninstallCATrust(ctx context.Context, caCertPath, sha1Hex, _ string, _ int) error {
	return uninstallCATrust(ctx, caCertPath, sha1Hex)
}

func systemProxySilentLifecycle() bool {
	return false
}
