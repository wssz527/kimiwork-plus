//go:build !darwin && !windows

package platform

import (
	"os"
	"strconv"
)

// processExecutable reads the executable a pid runs. A process this user may not
// inspect answers false, which keeps it out of the termination path: the
// alternative is ending a process this build cannot identify.
func processExecutable(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	path, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return "", false
	}
	return path, true
}
