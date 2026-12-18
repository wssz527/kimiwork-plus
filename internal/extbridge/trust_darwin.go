//go:build darwin

package extbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

var hex40 = regexp.MustCompile(`^[0-9A-Fa-f]{40}$`)

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func darwinAdminScript(script string) string {
	var encoded strings.Builder
	enc := json.NewEncoder(&encoded)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(script)
	return "do shell script " + strings.TrimSuffix(encoded.String(), "\n") + " with administrator privileges"
}

// verifyCertTrusted checks read-only against the live macOS System/Login
// keychains whether a leaf certificate signed by our CA for TargetHost is
// trusted for SSL. Requires zero prompts.
func verifyCertTrusted(ctx context.Context, profile Profile, _ string, leafPEM []byte, _ string) (bool, error) {
	if len(leafPEM) == 0 {
		return false, nil
	}
	prefix := strings.TrimSpace(profile.Normalize().TempPrefix)
	tmp, err := os.CreateTemp("", prefix+"extbridge-leaf-*.crt")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(leafPEM); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "verify-cert", "-c", tmpPath, "-p", "ssl", "-s", TargetHost, "-L")
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}

// installCATrust installs our local CA into macOS System.keychain as a trusted
// root via the standard macOS administrator authorization dialog.
func installCATrust(ctx context.Context, caCertPath string) error {
	if err := ensureRegularFile(caCertPath); err != nil {
		return err
	}
	script := "set -eu\n" +
		"test ! -L " + shellQuote(caCertPath) + "\n" +
		"/usr/bin/security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain " + shellQuote(caCertPath) + "\n"
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", darwinAdminScript(script))
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "user canceled") || strings.Contains(msg, "-128") {
			return errors.New("cert_install_cancelled")
		}
		if msg != "" {
			return errors.New("cert_install_failed: " + msg)
		}
		return errors.New("cert_install_failed")
	}
	return nil
}

// uninstallCATrust removes our local CA trust entry and certificate from macOS
// System.keychain.
func uninstallCATrust(ctx context.Context, caCertPath, sha1Hex string) error {
	var lines []string
	lines = append(lines, "set -eu")
	if caCertPath != "" {
		if err := ensureRegularFile(caCertPath); err == nil {
			lines = append(lines, "/usr/bin/security remove-trusted-cert -d "+shellQuote(caCertPath)+" || true")
		}
	}
	if hex40.MatchString(sha1Hex) {
		lines = append(lines, "/usr/bin/security delete-certificate -Z "+strings.ToUpper(sha1Hex)+" /Library/Keychains/System.keychain || true")
	}
	if len(lines) <= 1 {
		return nil
	}
	script := strings.Join(lines, "\n") + "\n"
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", darwinAdminScript(script))
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "user canceled") || strings.Contains(msg, "-128") {
			return errors.New("cert_uninstall_cancelled")
		}
		if msg != "" {
			return errors.New("cert_uninstall_failed: " + msg)
		}
		return errors.New("cert_uninstall_failed")
	}
	return nil
}
