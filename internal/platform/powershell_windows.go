package platform

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unicode/utf16"
)

func WindowsPowerShellCommand(script string) *exec.Cmd {
	units := utf16.Encode([]rune(script))
	raw := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		raw = binary.LittleEndian.AppendUint16(raw, unit)
	}
	executable := "powershell.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		executable = filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	}
	command := exec.Command(executable, "-NoProfile", "-NonInteractive", "-InputFormat", "None", "-ExecutionPolicy", "Bypass", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw))
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return command
}
