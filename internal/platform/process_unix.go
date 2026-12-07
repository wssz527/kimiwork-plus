//go:build !windows

package platform

import (
	"errors"
	"syscall"
)

// processAlive reports whether the pid is a running process.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
