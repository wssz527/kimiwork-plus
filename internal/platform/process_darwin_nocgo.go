//go:build darwin && !cgo

package platform

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func BinaryPIDs(paths []string) ([]int, bool) {
	return nil, false
}

func processExecutable(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	body, err := exec.CommandContext(ctx, "/bin/ps", "-ww", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", false
	}
	path := strings.TrimSuffix(string(body), "\n")
	return path, path != ""
}
