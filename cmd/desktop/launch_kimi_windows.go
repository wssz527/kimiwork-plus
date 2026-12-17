//go:build windows

package main

import (
	"os/exec"
	"path/filepath"
	"syscall"
)

func startOfficialKimiFallback(target string) error {
	const detachedProcess = 0x00000008
	cmd := exec.Command(target)
	cmd.Dir = filepath.Dir(target)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
