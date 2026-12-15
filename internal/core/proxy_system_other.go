//go:build !darwin && !windows

package core

import (
	"context"
	"net/url"
)

func DetectSystemProxy(_ context.Context) SystemProxyInfo {
	return detectEnvProxy()
}

func platformProxyForTarget(_ *url.URL) string { return "" }
