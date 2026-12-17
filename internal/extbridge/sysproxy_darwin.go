//go:build darwin

package extbridge

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

func readDarwinScutilProxy(ctx context.Context) string {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func detectSystemProxyChain(ctx context.Context, selfPort int) SystemProxyChain {
	_, _, chain := ParseScutilSystemProxy(readDarwinScutilProxy(ctx), selfPort)
	return chain
}

func darwinDefaultInterface(ctx context.Context) string {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/sbin/route", "-n", "get", "default").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "interface") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func darwinTargetServices(ctx context.Context) ([]string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/sbin/networksetup", "-listnetworkserviceorder").Output()
	if err != nil {
		return nil, err
	}
	svcs := ParseDarwinTargetServices(string(out), darwinDefaultInterface(ctx))
	return svcs, nil
}

func darwinServiceAutoProxy(ctx context.Context, service string) (string, bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/sbin/networksetup", "-getautoproxyurl", service).Output()
	if err != nil {
		return "", false, err
	}
	u, enabled := ParseDarwinAutoProxyOutput(string(out))
	return u, enabled, nil
}

func inspectSystemProxy(ctx context.Context, port int) SystemProxyStatus {
	st := SystemProxyStatus{Supported: true}
	lease, _ := ReadSharedLease(DefaultSharedLeasePath())
	pacEnabled, pacURL, chain := ParseScutilSystemProxy(readDarwinScutilProxy(ctx), port)
	if chain.Active {
		st.ChainedProxy = chain.Summary
	}
	if pacEnabled && pacURL != "" {
		st.ConfiguredURL = pacURL
		cls := ClassifyPACURL(pacURL, port, &lease)
		switch cls.Kind {
		case PACOwnerSelf:
			st.Active = cls.MatchesOwnPort
		case PACOwnerSibling:
			sib := *cls.Sibling
			sib.Alive = ProbeSiblingAlive(ctx, sib.PACURL, sib.Port)
			st.SiblingOwner = &sib
		case PACOwnerThirdParty:
			st.ConflictPAC = true
			st.ConflictPACURL = pacURL
		}
	}
	if svcs, err := darwinTargetServices(ctx); err == nil && len(svcs) > 0 {
		st.Services = svcs
		// If scutil didn't report PAC (e.g. inactive secondary interface), double-check
		// the primary service directly so port mismatches, sibling ownership, or conflicts are accurate.
		if !st.Active && !st.ConflictPAC && st.SiblingOwner == nil {
			for _, svc := range svcs {
				u, en, gErr := darwinServiceAutoProxy(ctx, svc)
				if gErr != nil || !en || u == "" {
					continue
				}
				cls := ClassifyPACURL(u, port, &lease)
				switch cls.Kind {
				case PACOwnerSelf:
					st.ConfiguredURL = u
					if cls.MatchesOwnPort {
						st.Active = true
					}
				case PACOwnerSibling:
					st.ConfiguredURL = u
					sib := *cls.Sibling
					sib.Alive = ProbeSiblingAlive(ctx, sib.PACURL, sib.Port)
					st.SiblingOwner = &sib
				case PACOwnerThirdParty:
					st.ConflictPAC = true
					st.ConflictPACURL = u
				}
				if st.Active || st.ConflictPAC || st.SiblingOwner != nil {
					break
				}
			}
		}
	}
	return st
}

func prepareDarwinApplyPACCommands(ctx context.Context, stateDir, pacURL string) ([]string, error) {
	svcs, err := darwinTargetServices(ctx)
	if err != nil || len(svcs) == 0 {
		return nil, errors.New("sysproxy_no_network_service")
	}
	leasePath := DefaultSharedLeasePath()
	lease, _ := ReadSharedLease(leasePath)
	backup := readSysProxyBackup(stateDir)
	existingBySvc := map[string]darwinServicePACBackup{}
	if lease.OriginalProxy != nil {
		for _, b := range lease.OriginalProxy.DarwinServices {
			existingBySvc[b.Service] = b
		}
	}
	for _, b := range backup.DarwinServices {
		if _, has := existingBySvc[b.Service]; !has {
			existingBySvc[b.Service] = b
		}
	}

	var cmds []string
	backupChanged := false
	for _, svc := range svcs {
		curURL, curEn, gErr := darwinServiceAutoProxy(ctx, svc)
		if gErr != nil {
			continue
		}
		cls := ClassifyPACURL(curURL, 0, &lease)
		if curEn && curURL != "" && cls.Kind == PACOwnerThirdParty {
			return nil, errors.New("sysproxy_conflict_pac")
		}
		// Never record a Kimi-family PAC URL (self or sibling) as the original
		// pre-takeover user PAC backup.
		if _, has := existingBySvc[svc]; !has && cls.Kind != PACOwnerSelf && cls.Kind != PACOwnerSibling {
			existingBySvc[svc] = darwinServicePACBackup{
				Service:         svc,
				PreviousURL:     curURL,
				PreviousEnabled: curEn,
			}
			backupChanged = true
		}
		cmds = append(cmds,
			"/usr/sbin/networksetup -setautoproxyurl "+shellQuote(svc)+" "+shellQuote(pacURL),
			"/usr/sbin/networksetup -setautoproxystate "+shellQuote(svc)+" on",
		)
	}
	if len(cmds) == 0 {
		return nil, errors.New("sysproxy_no_network_service")
	}
	if backupChanged {
		backup.DarwinServices = make([]darwinServicePACBackup, 0, len(existingBySvc))
		for _, svc := range svcs {
			if b, ok := existingBySvc[svc]; ok {
				backup.DarwinServices = append(backup.DarwinServices, b)
			}
		}
		for svc, b := range existingBySvc {
			found := false
			for _, cur := range backup.DarwinServices {
				if cur.Service == svc {
					found = true
					break
				}
			}
			if !found {
				backup.DarwinServices = append(backup.DarwinServices, b)
			}
		}
		_ = writeSysProxyBackup(stateDir, backup)
		ensureSharedOriginalDarwinBackup(leasePath, backup.DarwinServices)
	}
	return cmds, nil
}

func prepareDarwinRestorePACCommands(ctx context.Context, stateDir string) ([]string, bool) {
	leasePath := DefaultSharedLeasePath()
	lease, _ := ReadSharedLease(leasePath)
	backup := readSysProxyBackup(stateDir)
	bySvc := map[string]darwinServicePACBackup{}
	seen := map[string]struct{}{}
	var candidates []string
	if lease.OriginalProxy != nil {
		for _, b := range lease.OriginalProxy.DarwinServices {
			bySvc[b.Service] = b
			if _, dup := seen[b.Service]; !dup {
				seen[b.Service] = struct{}{}
				candidates = append(candidates, b.Service)
			}
		}
	}
	for _, b := range backup.DarwinServices {
		if _, has := bySvc[b.Service]; !has {
			bySvc[b.Service] = b
		}
		if _, dup := seen[b.Service]; !dup {
			seen[b.Service] = struct{}{}
			candidates = append(candidates, b.Service)
		}
	}
	if svcs, err := darwinTargetServices(ctx); err == nil {
		for _, svc := range svcs {
			if _, dup := seen[svc]; !dup {
				seen[svc] = struct{}{}
				candidates = append(candidates, svc)
			}
		}
	}
	var cmds []string
	siblingActive := false
	for _, svc := range candidates {
		curURL, curEn, err := darwinServiceAutoProxy(ctx, svc)
		if err != nil {
			continue
		}
		cls := ClassifyPACURL(curURL, 0, &lease)
		if cls.Kind == PACOwnerSibling {
			siblingActive = true
			continue
		}
		// Never touch a service whose PAC no longer points to KimiWork +.
		if cls.Kind != PACOwnerSelf {
			continue
		}
		prev, hasPrev := bySvc[svc]
		prevCls := ClassifyPACURL(prev.PreviousURL, 0, &lease)
		if hasPrev && prev.PreviousURL != "" && prevCls.Kind == PACOwnerThirdParty {
			cmds = append(cmds, "/usr/sbin/networksetup -setautoproxyurl "+shellQuote(svc)+" "+shellQuote(prev.PreviousURL))
			if prev.PreviousEnabled {
				cmds = append(cmds, "/usr/sbin/networksetup -setautoproxystate "+shellQuote(svc)+" on")
			} else {
				cmds = append(cmds, "/usr/sbin/networksetup -setautoproxystate "+shellQuote(svc)+" off")
			}
		} else if curEn || curURL != "" {
			cmds = append(cmds, "/usr/sbin/networksetup -setautoproxystate "+shellQuote(svc)+" off")
		}
	}
	return cmds, siblingActive
}

func runDarwinAdminLines(ctx context.Context, lines []string, cancelCode, failCode string) error {
	if len(lines) == 0 {
		return nil
	}
	script := "set -eu\n" + strings.Join(lines, "\n") + "\n"
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", darwinAdminScript(script))
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "user canceled") || strings.Contains(msg, "-128") {
			return errors.New(cancelCode)
		}
		if msg != "" {
			return errors.New(failCode + ": " + msg)
		}
		return errors.New(failCode)
	}
	return nil
}

func applySystemProxy(ctx context.Context, stateDir, pacURL string) error {
	cmds, err := prepareDarwinApplyPACCommands(ctx, stateDir, pacURL)
	if err != nil {
		return err
	}
	if err := runDarwinAdminLines(ctx, cmds, "sysproxy_apply_cancelled", "sysproxy_apply_failed"); err != nil {
		return err
	}
	_, port, _ := parseLoopbackPACURL(pacURL)
	claimSharedLeaseOwnership(DefaultSharedLeasePath(), port, pacURL)
	return nil
}

func restoreSystemProxy(ctx context.Context, stateDir string, _ int) error {
	cmds, siblingActive := prepareDarwinRestorePACCommands(ctx, stateDir)
	if len(cmds) == 0 {
		removeSysProxyBackup(stateDir)
		if !siblingActive {
			releaseSharedLeaseOwnership(DefaultSharedLeasePath(), false)
		}
		return nil
	}
	if err := runDarwinAdminLines(ctx, cmds, "sysproxy_restore_cancelled", "sysproxy_restore_failed"); err != nil {
		return err
	}
	removeSysProxyBackup(stateDir)
	if !siblingActive {
		releaseSharedLeaseOwnership(DefaultSharedLeasePath(), true)
	}
	return nil
}

// installCATrustAndApplySystemProxy installs the local CA and configures
// macOS automatic proxy PAC in ONE single administrator authorization dialog.
func installCATrustAndApplySystemProxy(ctx context.Context, caCertPath, stateDir, pacURL string) (pacConflict bool, err error) {
	if err := ensureRegularFile(caCertPath); err != nil {
		return false, err
	}
	lines := []string{
		"test ! -L " + shellQuote(caCertPath),
		"/usr/bin/security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain " + shellQuote(caCertPath),
	}
	pacCmds, pacErr := prepareDarwinApplyPACCommands(ctx, stateDir, pacURL)
	pacApplied := false
	if pacErr != nil {
		if pacErr.Error() == "sysproxy_conflict_pac" {
			pacConflict = true
		}
	} else {
		lines = append(lines, pacCmds...)
		pacApplied = len(pacCmds) > 0
	}
	if err := runDarwinAdminLines(ctx, lines, "cert_install_cancelled", "cert_install_failed"); err != nil {
		return pacConflict, err
	}
	if pacApplied {
		_, port, _ := parseLoopbackPACURL(pacURL)
		claimSharedLeaseOwnership(DefaultSharedLeasePath(), port, pacURL)
	}
	return pacConflict, nil
}

// restoreSystemProxyAndUninstallCATrust clears any active KimiWork+ PAC and
// deletes our local CA in ONE single administrator authorization dialog.
func restoreSystemProxyAndUninstallCATrust(ctx context.Context, caCertPath, sha1Hex, stateDir string, _ int) error {
	var lines []string
	pacCmds, siblingActive := prepareDarwinRestorePACCommands(ctx, stateDir)
	lines = append(lines, pacCmds...)
	if caCertPath != "" {
		if err := ensureRegularFile(caCertPath); err == nil {
			lines = append(lines, "/usr/bin/security remove-trusted-cert -d "+shellQuote(caCertPath)+" || true")
		}
	}
	if hex40.MatchString(sha1Hex) {
		lines = append(lines, "/usr/bin/security delete-certificate -Z "+strings.ToUpper(sha1Hex)+" /Library/Keychains/System.keychain || true")
	}
	if len(lines) == 0 {
		removeSysProxyBackup(stateDir)
		if !siblingActive {
			releaseSharedLeaseOwnership(DefaultSharedLeasePath(), false)
		}
		return nil
	}
	if err := runDarwinAdminLines(ctx, lines, "cert_uninstall_cancelled", "cert_uninstall_failed"); err != nil {
		return err
	}
	removeSysProxyBackup(stateDir)
	if !siblingActive {
		releaseSharedLeaseOwnership(DefaultSharedLeasePath(), len(pacCmds) > 0)
	}
	return nil
}

// systemProxySilentLifecycle reports whether startup/shutdown can apply or
// restore OS PAC silently without an interactive OS authorization prompt.
func systemProxySilentLifecycle() bool {
	return false
}
