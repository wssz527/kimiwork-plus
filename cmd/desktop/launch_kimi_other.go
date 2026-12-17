//go:build !windows

package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func startOfficialKimiFallback(target string) error {
	if runtime.GOOS == "darwin" {
		appTarget := target
		if idx := strings.Index(target, ".app/Contents/"); idx > 0 {
			appTarget = target[:idx+len(".app")]
		}
		return exec.Command("/usr/bin/open", "-a", appTarget).Start()
	}
	cmd := exec.Command(target)
	cmd.Dir = filepath.Dir(target)
	return cmd.Start()
}
