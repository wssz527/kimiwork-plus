//go:build darwin && cgo

package platform

// #include <libproc.h>
import "C"

import "unsafe"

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
