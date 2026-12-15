//go:build windows

package core

import (
	"context"
	"net/url"

	"golang.org/x/sys/windows/registry"
)

func DetectSystemProxy(_ context.Context) SystemProxyInfo {
	if info := detectWindowsRegistryProxy(); info.Available {
		return info
	}
	return detectEnvProxy()
}

func detectWindowsRegistryProxy() SystemProxyInfo {
	return windowsProxyFor(&url.URL{Scheme: "https", Host: "api.example.com"}, false)
}

func platformProxyForTarget(target *url.URL) string {
	return windowsProxyFor(target, true).URL
}

func windowsProxyFor(target *url.URL, respectOverride bool) SystemProxyInfo {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return SystemProxyInfo{}
	}
	defer key.Close()
	enabled, kind, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || kind != registry.DWORD || enabled != 1 {
		return SystemProxyInfo{}
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return SystemProxyInfo{}
	}
	var override string
	if respectOverride {
		override, _, _ = key.GetStringValue("ProxyOverride")
	}
	proxy, err := parseWindowsProxyConfig(server, override, target)
	if err != nil || proxy == nil {
		return SystemProxyInfo{}
	}
	clean, err := ValidateProxyURL(proxy.String())
	if err != nil || clean == "" {
		return SystemProxyInfo{}
	}
	return SystemProxyInfo{URL: clean, Source: "windows_registry", Available: true}
}
