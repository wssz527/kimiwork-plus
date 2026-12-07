//go:build !darwin

package kimi

import "context"

func darwinPIDs(context.Context, string) ([]int, bool, string) {
	return nil, false, "unsupported_platform"
}

func residentBytesDarwin(int) (int64, bool) { return 0, false }
