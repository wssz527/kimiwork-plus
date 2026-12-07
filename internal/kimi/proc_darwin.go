//go:build darwin && cgo

package kimi

// #include <libproc.h>
import "C"

import (
	"context"
	"unsafe"
)

func darwinPIDs(ctx context.Context, application string) ([]int, bool, string) {
	count := int(C.proc_listallpids(nil, 0))
	for count > 0 && ctx.Err() == nil {
		listed := make([]C.int, count+32)
		capacity := C.int(len(listed)) * C.int(unsafe.Sizeof(listed[0]))
		n := int(C.proc_listallpids(unsafe.Pointer(&listed[0]), capacity))
		if n < 0 {
			break
		}
		if n == len(listed) {
			count = len(listed) * 2
			continue
		}
		var pids []int
		var path [C.PROC_PIDPATHINFO_MAXSIZE]C.char
		for _, pid := range listed[:n] {
			if ctx.Err() != nil {
				return nil, false, "process_query_failed"
			}
			if pid > 0 && C.proc_pidpath(pid, unsafe.Pointer(&path[0]), C.uint(len(path))) > 0 &&
				samePath(C.GoString(&path[0]), application, "darwin") {
				pids = append(pids, int(pid))
			}
		}
		return pids, true, ""
	}
	return nil, false, "process_query_failed"
}

func residentBytesDarwin(pid int) (int64, bool) {
	var info C.struct_proc_taskinfo
	size := C.int(unsafe.Sizeof(info))
	if C.proc_pidinfo(C.int(pid), C.PROC_PIDTASKINFO, 0, unsafe.Pointer(&info), size) != size {
		return 0, false
	}
	return int64(info.pti_resident_size), true
}
