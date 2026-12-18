//go:build darwin

package extbridge

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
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

func isDarwinSecurityCancel(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "user canceled") ||
		strings.Contains(lower, "canceled by the user") ||
		strings.Contains(lower, "cancelled by the user") ||
		strings.Contains(msg, "-128")
}

func isDarwinSecurityNotFound(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "could not be found") ||
		strings.Contains(lower, "was not found") ||
		strings.Contains(msg, "-25263") ||
		strings.Contains(msg, "-25300")
}

func parseDarwinKeychainPath(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.Trim(strings.TrimSpace(line), `"`)
		if trimmed != "" && !strings.EqualFold(trimmed, "/Library/Keychains/System.keychain") {
			return trimmed
		}
	}
	return ""
}

func darwinLoginKeychainPath(ctx context.Context) string {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(runCtx, "/usr/bin/security", "login-keychain").Output(); err == nil {
		if kc := parseDarwinKeychainPath(string(out)); kc != "" {
			return kc
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	}
	return ""
}

func darwinSystemKeychainHasCert(ctx context.Context, sha1Hex string) bool {
	if !hex40.MatchString(sha1Hex) {
		return false
	}
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/bin/security", "find-certificate", "-a", "-Z", "/Library/Keychains/System.keychain").Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToUpper(string(out)), strings.ToUpper(sha1Hex))
}

func darwinCertCommonName(caCertPath string) string {
	if caCertPath == "" {
		return ""
	}
	raw, err := os.ReadFile(caCertPath)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return ""
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cert.Subject.CommonName)
}

func darwinAdminTrustHasCert(ctx context.Context, caCertPath string) bool {
	cn := darwinCertCommonName(caCertPath)
	if cn == "" {
		return false
	}
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/bin/security", "dump-trust-settings", "-d").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), cn)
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

// installCATrust installs our local CA into the current user's Login keychain
// as a trusted root directly in the active GUI session.
//
// Do NOT run `security add-trusted-cert` inside `osascript ... with
// administrator privileges`: authtrampoline switches into a non-GUI root audit
// session, which causes macOS trustd/authd to reject SecTrustSettingsXPCWrite
// with -60007 (interaction not allowed: session has no ui access).
func installCATrust(ctx context.Context, caCertPath string) error {
	if err := ensureRegularFile(caCertPath); err != nil {
		return err
	}
	args := []string{"add-trusted-cert", "-r", "trustRoot"}
	if kc := darwinLoginKeychainPath(ctx); kc != "" {
		args = append(args, "-k", kc)
	}
	args = append(args, caCertPath)
	cmd := exec.CommandContext(ctx, "/usr/bin/security", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if isDarwinSecurityCancel(msg) {
			return errors.New("cert_install_cancelled")
		}
		if msg != "" {
			return errors.New("cert_install_failed: " + msg)
		}
		return errors.New("cert_install_failed")
	}
	return nil
}

// uninstallCATrust removes our local CA trust entry and certificate from the
// user's Login keychain, and cleans up any legacy System.keychain copy if found.
func uninstallCATrust(ctx context.Context, caCertPath, sha1Hex string) error {
	hasFile := caCertPath != "" && ensureRegularFile(caCertPath) == nil
	if hasFile {
		out, err := exec.CommandContext(ctx, "/usr/bin/security", "remove-trusted-cert", caCertPath).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if isDarwinSecurityCancel(msg) {
				return errors.New("cert_uninstall_cancelled")
			}
			if !isDarwinSecurityNotFound(msg) {
				if msg != "" {
					return errors.New("cert_uninstall_failed: " + msg)
				}
				return errors.New("cert_uninstall_failed")
			}
		}
	}
	if hex40.MatchString(sha1Hex) {
		if kc := darwinLoginKeychainPath(ctx); kc != "" {
			out, err := exec.CommandContext(ctx, "/usr/bin/security", "delete-certificate", "-Z", strings.ToUpper(sha1Hex), kc).CombinedOutput()
			if err != nil {
				msg := strings.TrimSpace(string(out))
				if isDarwinSecurityCancel(msg) {
					return errors.New("cert_uninstall_cancelled")
				}
				if !isDarwinSecurityNotFound(msg) {
					if msg != "" {
						return errors.New("cert_uninstall_failed: " + msg)
					}
					return errors.New("cert_uninstall_failed")
				}
			}
		}
	}

	// Clean up legacy admin trust / System.keychain leftovers if present.
	if hasFile && darwinAdminTrustHasCert(ctx, caCertPath) {
		out, err := exec.CommandContext(ctx, "/usr/bin/security", "remove-trusted-cert", "-d", caCertPath).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if isDarwinSecurityCancel(msg) {
				return errors.New("cert_uninstall_cancelled")
			}
			if !isDarwinSecurityNotFound(msg) {
				if msg != "" {
					return errors.New("cert_uninstall_failed: " + msg)
				}
				return errors.New("cert_uninstall_failed")
			}
		}
	}
	if hex40.MatchString(sha1Hex) && darwinSystemKeychainHasCert(ctx, sha1Hex) {
		script := "set -eu\n/usr/bin/security delete-certificate -Z " + strings.ToUpper(sha1Hex) + " /Library/Keychains/System.keychain || true\n"
		if err := runDarwinAdminScript(ctx, script, "cert_uninstall_cancelled", "cert_uninstall_failed"); err != nil {
			return err
		}
	}
	return nil
}
