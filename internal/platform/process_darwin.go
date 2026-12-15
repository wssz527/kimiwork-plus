//go:build darwin && cgo

package platform

// #include <libproc.h>
import "C"

import (
	"os"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

// BinaryPIDs matches executable images, independent of argv[0] and process titles.
func BinaryPIDs(paths []string) ([]int, bool) {
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil, false
	}
	var matches []int
	for _, proc := range processes {
		pid := int(proc.Proc.P_pid)
		if pid <= 0 || pid == os.Getpid() {
			continue
		}
		if path, ok := processExecutable(pid); ok && slices.Contains(paths, path) {
			matches = append(matches, pid)
		}
	}
	return matches, true
}

func processExecutable(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	var path [C.PROC_PIDPATHINFO_MAXSIZE]C.char
	if C.proc_pidpath(C.int(pid), unsafe.Pointer(&path[0]), C.uint(len(path))) <= 0 {
		return "", false
	}
	return C.GoString(&path[0]), true
}
