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
	return fmt.Sprintf(`$dir = %s; $names = @(%s); $procs = @(Get-Process -Name $names -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -and $_.Path.StartsWith($dir, [System.StringComparison]::OrdinalIgnoreCase) } catch { $false } }); if ($procs.Count -gt 0) { $procs | Stop-Process -Force -ErrorAction SilentlyContinue; $deadline = [DateTime]::UtcNow.AddSeconds(3); while ([DateTime]::UtcNow -lt $deadline) { $alive = @(Get-Process -Name $names -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -and $_.Path.StartsWith($dir, [System.StringComparison]::OrdinalIgnoreCase) } catch { $false } }); if ($alive.Count -eq 0) { break }; Start-Sleep -Milliseconds 150 } }`, PowerShellLiteral(prefix), strings.Join(quoted, ","))
}
