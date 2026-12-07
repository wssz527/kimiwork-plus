//go:build !darwin && !linux

package kimi

import "os"

func fileIdentity(os.FileInfo) (device, inode uint64, changed int64) { return 0, 0, 0 }
