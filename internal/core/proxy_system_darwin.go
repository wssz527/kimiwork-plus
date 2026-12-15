//go:build darwin

package core

import (
	"context"
	"net/url"
	"os/exec"
	"sync"
	"time"
)

var systemProxyCache struct {
	sync.Mutex
	output string
	until  time.Time
}

func readScutil(ctx context.Context) string {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func DetectSystemProxy(ctx context.Context) SystemProxyInfo {
	if info := parseScutilProxyOutput(readScutil(ctx)); info.Available {
		return info
	}
	return detectEnvProxy()
}

func platformProxyForTarget(target *url.URL) string {
	systemProxyCache.Lock()
	if time.Now().After(systemProxyCache.until) {
		systemProxyCache.output = readScutil(context.Background())
		systemProxyCache.until = time.Now().Add(5 * time.Second)
	}
	output := systemProxyCache.output
	systemProxyCache.Unlock()
	return scutilProxyFor(output, target).URL
}
