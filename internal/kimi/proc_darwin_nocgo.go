//go:build darwin && !cgo

package kimi

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func darwinPIDs(ctx context.Context, application string) ([]int, bool, string) {
	command := execCommandContext(ctx, "/bin/ps", "-ww", "-axo", "pid=,comm=")
	command.Env = append(command.Environ(), "LC_ALL=C")
	out, err := command.Output()
	if err != nil {
		return nil, false, "process_query_failed"
	}
	return darwinPIDsFromPS(string(out), application), true, ""
}

func darwinPIDsFromPS(out, application string) []int {
	var pids []int
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimLeft(line, " \t")
		split := strings.IndexAny(line, " \t")
		if split < 0 {
			continue
		}
		pid, err := parseSmallInt(line[:split])
		if err == nil && samePath(strings.TrimLeft(line[split:], " \t"), application, "darwin") {
			pids = append(pids, pid)
		}
	}
	return pids
}

func residentBytesDarwin(pid int) (int64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, false
	}
	kib, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return kib * 1024, err == nil
}
