package extbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const sysProxyBackupFileName = "sysproxy-backup.json"

type darwinServicePACBackup struct {
	Service         string `json:"service"`
	PreviousURL     string `json:"previousUrl,omitempty"`
	PreviousEnabled bool   `json:"previousEnabled"`
}

type sysProxyBackup struct {
	DarwinServices []darwinServicePACBackup `json:"darwinServices,omitempty"`
	WinHadURL      bool                     `json:"winHadUrl,omitempty"`
	WinPreviousURL string                   `json:"winPreviousUrl,omitempty"`
}

func sysProxyBackupPath(stateDir string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, caDirName, sysProxyBackupFileName)
}

func readSysProxyBackup(stateDir string) sysProxyBackup {
	p := sysProxyBackupPath(stateDir)
	if p == "" {
		return sysProxyBackup{}
	}
	if err := ensureRegularFile(p); err != nil {
		return sysProxyBackup{}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return sysProxyBackup{}
	}
	var out sysProxyBackup
	if err := json.Unmarshal(raw, &out); err != nil {
		return sysProxyBackup{}
	}
	return out
}

func writeSysProxyBackup(stateDir string, b sysProxyBackup) error {
	p := sysProxyBackupPath(stateDir)
	if p == "" {
		return nil
	}
	dir := filepath.Dir(p)
	if err := ensureNotSymlink(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, raw, 0o600)
}

func removeSysProxyBackup(stateDir string) {
	p := sysProxyBackupPath(stateDir)
	if p == "" {
		return
	}
	if err := ensureNotSymlink(p); err == nil {
		_ = os.Remove(p)
	}
}

var darwinOrderHeaderRE = regexp.MustCompile(`^\((\d+|\*)\)\s+(.+)$`)
var darwinOrderDetailRE = regexp.MustCompile(`^\(Hardware Port:\s*(.+?),\s*Device:\s*([^)]*)\)$`)

// ParseDarwinTargetServices selects active physical network services (default
// route interface + active Ethernet/Wi-Fi services) from `networksetup
// -listnetworkserviceorder` output while ignoring disabled, bridge, VPN, and
// virtual USB services.
func ParseDarwinTargetServices(orderOutput, defaultIface string) []string {
	type svc struct {
		name     string
		hwPort   string
		device   string
		disabled bool
	}
	var list []svc
	lines := strings.Split(orderOutput, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		m := darwinOrderHeaderRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		item := svc{
			name:     strings.TrimSpace(m[2]),
			disabled: m[1] == "*",
		}
		if i+1 < len(lines) {
			if dm := darwinOrderDetailRE.FindStringSubmatch(strings.TrimSpace(lines[i+1])); dm != nil {
				item.hwPort = strings.TrimSpace(dm[1])
				item.device = strings.TrimSpace(dm[2])
				i++
			}
		}
		if item.disabled || item.name == "" {
			continue
		}
		list = append(list, item)
	}

	defaultIface = strings.TrimSpace(defaultIface)
	seen := map[string]struct{}{}
	var out []string
	add := func(name string) {
		if name == "" {
			return
		}
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}

	// 1. Always include the exact default-route service first if present.
	if defaultIface != "" {
		for _, item := range list {
			if item.device == defaultIface {
				add(item.name)
			}
		}
	}
	// 2. Include standard Wi-Fi / Ethernet services on en* interfaces so
	// switching between docked Ethernet and Wi-Fi keeps extension routing active.
	for _, item := range list {
		if !isStandardDarwinService(item.name, item.hwPort, item.device) {
			continue
		}
		add(item.name)
	}
	return out
}

func isStandardDarwinService(name, hwPort, device string) bool {
	if !strings.HasPrefix(device, "en") {
		return false
	}
	low := strings.ToLower(name + " " + hwPort)
	for _, skip := range []string{"bridge", "thunderbolt", "bluetooth", "iphone", "ipad", "quest", "tailscale", "vpn", "wireguard", "utun"} {
		if strings.Contains(low, skip) {
			return false
		}
	}
	for _, keep := range []string{"wi-fi", "wifi", "ethernet", "lan", "usb 10/", "usb 2.5g", "ax88"} {
		if strings.Contains(low, keep) {
			return true
		}
	}
	return false
}

// ParseDarwinAutoProxyOutput parses `networksetup -getautoproxyurl <service>`.
func ParseDarwinAutoProxyOutput(output string) (pacURL string, enabled bool) {
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "url":
			if val != "(null)" {
				pacURL = val
			}
		case "enabled":
			enabled = strings.EqualFold(val, "yes")
		}
	}
	return pacURL, enabled
}
