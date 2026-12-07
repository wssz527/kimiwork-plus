package kimi

import (
	"os"
	"syscall"
)

func fileIdentity(info os.FileInfo) (device, inode uint64, changed int64) {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Dev), uint64(stat.Ino), stat.Ctimespec.Nano()
	}
	return 0, 0, 0
}
