//go:build windows

package extbridge

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
)

var hex40 = regexp.MustCompile(`^[0-9A-Fa-f]{40}$`)

// verifyCertTrusted checks read-only whether our CA is present in the Windows
// CurrentUser Root store. Requires no UAC and shows no console window.
func verifyCertTrusted(ctx context.Context, _ string, _ []byte, sha1Hex string) (bool, error) {
	if !hex40.MatchString(sha1Hex) {
		return false, nil
	}
	cmd := exec.CommandContext(ctx, "certutil.exe", "-user", "-verifystore", "Root", strings.ToUpper(sha1Hex))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}

// installCATrust installs our local CA into the Windows CurrentUser Root store
// (no UAC needed; Windows displays its standard user trust confirmation dialog).
func installCATrust(ctx context.Context, caCertPath string) error {
	if err := ensureRegularFile(caCertPath); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "certutil.exe", "-user", "-addstore", "Root", caCertPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "cancel") || strings.Contains(msg, "1223") {
			return errors.New("cert_install_cancelled")
		}
		if msg != "" {
			return errors.New("cert_install_failed: " + msg)
		}
		return errors.New("cert_install_failed")
	}
	return nil
}

// uninstallCATrust removes our local CA from the Windows CurrentUser Root store.
func uninstallCATrust(ctx context.Context, _ string, sha1Hex string) error {
	if !hex40.MatchString(sha1Hex) {
		return nil
	}
	cmd := exec.CommandContext(ctx, "certutil.exe", "-user", "-delstore", "Root", strings.ToUpper(sha1Hex))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "not found") || strings.Contains(strings.ToLower(msg), "cannot find") {
			return nil
		}
		if msg != "" {
			return errors.New("cert_uninstall_failed: " + msg)
		}
		return errors.New("cert_uninstall_failed")
	}
	return nil
}
