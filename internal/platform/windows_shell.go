package platform

import (
	"fmt"
	"strings"
)

func PowerShellLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func WindowsDirectoryPrefix(dir string) string {
	value := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(dir), "/", `\`), `\`)
	if value == "" {
		return ""
	}
	return value + `\`
}

func WindowsStopProcessScript(dir string, names ...string) string {
	prefix := WindowsDirectoryPrefix(dir)
	if prefix == "" || len(names) == 0 {
		return ""
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = PowerShellLiteral(name)
	}
	return fmt.Sprintf(`$dir = %s; Get-Process -Name %s -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -and $_.Path.StartsWith($dir, [System.StringComparison]::OrdinalIgnoreCase) } catch { $false } } | Stop-Process -Force -ErrorAction SilentlyContinue`, PowerShellLiteral(prefix), strings.Join(quoted, ","))
}
