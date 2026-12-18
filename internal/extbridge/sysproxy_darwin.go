//go:build darwin

package extbridge

import (
	"context"
	"errors"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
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

type darwinServiceSetting struct {
	url     string
	enabled bool
}

type darwinServiceChange struct {
	service string
	before  darwinServiceSetting
	after   darwinServiceSetting
}

type darwinProxyRuntime struct {
	readScutil     func(context.Context) string
	targetServices func(context.Context) ([]string, error)
	readService    func(context.Context, string) (string, bool, error)
	probeSibling   func(context.Context, string, int) bool
	runTransaction func(context.Context, []string, []string, string, string) error
}

func defaultDarwinProxyRuntime() darwinProxyRuntime {
	return darwinProxyRuntime{
		readScutil:     readDarwinScutilProxy,
		targetServices: darwinTargetServices,
		readService:    darwinServiceAutoProxy,
		probeSibling:   ProbeSiblingAlive,
		runTransaction: runDarwinAdminTransaction,
	}
}

func inspectSystemProxy(ctx context.Context, profile Profile, port int) SystemProxyStatus {
	return inspectSystemProxyWithRuntime(ctx, profile, port, DefaultSharedLeasePath(), defaultDarwinProxyRuntime())
}

func inspectSystemProxyWithRuntime(ctx context.Context, profile Profile, port int, leasePath string, runtime darwinProxyRuntime) SystemProxyStatus {
	st := SystemProxyStatus{Supported: true}
	lease, _ := ReadSharedLease(leasePath)
	scutilOutput := ""
	if runtime.readScutil != nil {
		scutilOutput = runtime.readScutil(ctx)
	}
	pacEnabled, pacURL, chain := ParseScutilSystemProxy(scutilOutput, port)
	if chain.Active {
		st.ChainedProxy = chain.Summary
	}
	// Each service can have a different owner. Keep all signals so a
	// switch is explicit while cleanup remains limited to our own services.
	consider := func(raw string, enabled bool) {
		if raw == "" {
			return
		}
		cls := ClassifyPACURLWithProfile(profile, raw, port, &lease)
		if cls.Kind == PACOwnerSelf {
			if enabled || lease.OriginalProxy != nil {
				st.OwnService = true
				st.ConfiguredURL = raw
				st.Active = st.Active || (enabled && cls.MatchesOwnPort)
			}
			return
		}
		if !enabled {
			return
		}
		if st.ConfiguredURL == "" {
			st.ConfiguredURL = raw
		}
		switch cls.Kind {
		case PACOwnerSibling:
			if st.SiblingOwner == nil {
				st.SiblingOwner = cls.Sibling
				if runtime.probeSibling != nil {
					st.SiblingOwner.Alive = runtime.probeSibling(ctx, raw, cls.Port)
				}
			}
		case PACOwnerThirdParty:
			st.ConflictPAC = true
			st.ConflictPACURL = raw
		}
	}
	consider(pacURL, pacEnabled)
	if runtime.targetServices == nil || runtime.readService == nil {
		st.CheckError = "sysproxy_read_failed"
		return st
	}
	if svcs, err := runtime.targetServices(ctx); err != nil {
		st.CheckError = "sysproxy_read_failed"
	} else if len(svcs) > 0 {
		st.Services = svcs
		for _, svc := range svcs {
			u, en, readErr := runtime.readService(ctx, svc)
			if readErr != nil {
				st.CheckError = "sysproxy_read_failed"
				continue
			}
			consider(u, en)
		}
	}
	return st
}

func darwinSettingCommands(service string, setting darwinServiceSetting) []string {
	quotedService := shellQuote(service)
	if setting.url == "" {
		return []string{"/usr/sbin/networksetup -setautoproxystate " + quotedService + " off"}
	}
	state := "off"
	if setting.enabled {
		state = "on"
	}
	return []string{
		"/usr/sbin/networksetup -setautoproxyurl " + quotedService + " " + shellQuote(setting.url),
		"/usr/sbin/networksetup -setautoproxystate " + quotedService + " " + state,
	}
}

func darwinApplyCommands(changes []darwinServiceChange) []string {
	var lines []string
	for _, change := range changes {
		lines = append(lines, darwinSettingCommands(change.service, change.after)...)
	}
	return lines
}

func darwinRollbackCommands(changes []darwinServiceChange) []string {
	var lines []string
	for i := len(changes) - 1; i >= 0; i-- {
		lines = append(lines, darwinSettingCommands(changes[i].service, changes[i].before)...)
	}
	return lines
}

type darwinProxyPlan struct {
	changes       []darwinServiceChange
	siblingActive bool
}

// An empty target restores our own services. Read all affected interfaces
// before writing backups or launching a single privileged transaction.
func buildDarwinProxyPlan(ctx context.Context, profile Profile, stateDir, target, leasePath string, runtime darwinProxyRuntime) (darwinProxyPlan, error) {
	var plan darwinProxyPlan
	services, err := runtime.targetServices(ctx)
	if err != nil {
		return plan, errors.New("sysproxy_read_failed")
	}
	if target != "" && len(services) == 0 {
		return plan, errors.New("sysproxy_no_network_service")
	}
	lease, _ := ReadSharedLease(leasePath)
	backup := readSysProxyBackup(stateDir)
	original := map[string]darwinServicePACBackup{}
	for _, item := range backup.DarwinServices {
		original[item.Service] = item
	}
	if lease.OriginalProxy != nil {
		for _, item := range lease.OriginalProxy.DarwinServices {
			original[item.Service] = item
		}
	}
	if target == "" {
		// A service may no longer be on the default route.
		for _, svc := range slices.Sorted(maps.Keys(original)) {
			if !slices.Contains(services, svc) {
				services = append(services, svc)
			}
		}
	}
	changed := false
	for _, svc := range services {
		raw, enabled, err := runtime.readService(ctx, svc)
		if err != nil {
			return darwinProxyPlan{}, errors.New("sysproxy_read_failed")
		}
		kind := ClassifyPACURLWithProfile(profile, raw, 0, &lease).Kind
		before := darwinServiceSetting{url: raw, enabled: enabled}
		after := darwinServiceSetting{url: target, enabled: target != ""}
		if target == "" {
			// A failed apply may have left our URL in a disabled service.
			if kind == PACOwnerSibling {
				plan.siblingActive = true
			}
			if kind != PACOwnerSelf {
				continue
			}
			prev := original[svc]
			if ClassifyPACURLWithProfile(profile, prev.PreviousURL, 0, &lease).Kind == PACOwnerThirdParty {
				after = darwinServiceSetting{url: prev.PreviousURL, enabled: prev.PreviousEnabled}
			}
		} else {
			if enabled && kind == PACOwnerSibling && !handoverAllowed(ctx) {
				return darwinProxyPlan{}, errors.New("sysproxy_owner_changed")
			}
			if enabled && kind == PACOwnerThirdParty {
				return darwinProxyPlan{}, errors.New("sysproxy_conflict_pac")
			}
			if kind != PACOwnerSelf && kind != PACOwnerSibling {
				original[svc] = darwinServicePACBackup{Service: svc, PreviousURL: raw, PreviousEnabled: enabled}
				changed = true
			}
		}
		if before != after {
			plan.changes = append(plan.changes, darwinServiceChange{service: svc, before: before, after: after})
		}
	}
	if changed {
		backup.DarwinServices = nil
		for _, svc := range slices.Sorted(maps.Keys(original)) {
			backup.DarwinServices = append(backup.DarwinServices, original[svc])
		}
		if writeSysProxyBackup(stateDir, backup) != nil || saveOriginalProxy(leasePath, profile, SharedOriginalProxy{DarwinServices: backup.DarwinServices}) != nil {
			return darwinProxyPlan{}, errors.New("sysproxy_backup_failed")
		}
	}
	return plan, nil
}

func runDarwinAdminScript(ctx context.Context, script, cancelCode, failCode string) error {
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

func darwinTransactionScript(commands, rollback []string) string {
	var script strings.Builder
	script.WriteString("set -u\nstatus=0\n")
	for _, command := range commands {
		script.WriteString("if [ \"$status\" -eq 0 ]; then\n  ")
		script.WriteString(command)
		script.WriteString(" || status=$?\nfi\n")
	}
	if len(rollback) > 0 {
		script.WriteString("if [ \"$status\" -ne 0 ]; then\n")
		for _, command := range rollback {
			script.WriteString("  ")
			script.WriteString(command)
			script.WriteString(" || true\n")
		}
		script.WriteString("fi\n")
	}
	script.WriteString("exit \"$status\"\n")
	return script.String()
}

func runDarwinAdminTransaction(ctx context.Context, commands, rollback []string, cancelCode, failCode string) error {
	if len(commands) == 0 {
		return nil
	}
	return runDarwinAdminScript(ctx, darwinTransactionScript(commands, rollback), cancelCode, failCode)
}

func executeDarwinChanges(ctx context.Context, runtime darwinProxyRuntime, changes []darwinServiceChange, cancelCode, failCode string) error {
	if len(changes) == 0 {
		return nil
	}
	if runtime.runTransaction == nil {
		return runDarwinAdminTransaction(ctx, darwinApplyCommands(changes), darwinRollbackCommands(changes), cancelCode, failCode)
	}
	return runtime.runTransaction(ctx, darwinApplyCommands(changes), darwinRollbackCommands(changes), cancelCode, failCode)
}

func applySystemProxyAt(ctx context.Context, profile Profile, stateDir, pacURL, leasePath string, runtime darwinProxyRuntime) error {
	plan, err := buildDarwinProxyPlan(ctx, profile, stateDir, pacURL, leasePath, runtime)
	if err != nil {
		return err
	}
	if err := executeDarwinChanges(ctx, runtime, plan.changes, "sysproxy_apply_cancelled", "sysproxy_apply_failed"); err != nil {
		return err
	}
	_, port, _ := parseLoopbackPACURL(pacURL)
	claimSharedLeaseOwnership(leasePath, profile, port, pacURL)
	return nil
}

func applySystemProxy(ctx context.Context, profile Profile, stateDir, pacURL string) error {
	return applySystemProxyAt(ctx, profile, stateDir, pacURL, DefaultSharedLeasePath(), defaultDarwinProxyRuntime())
}

func restoreSystemProxyAt(ctx context.Context, profile Profile, stateDir, leasePath string, runtime darwinProxyRuntime) error {
	plan, err := buildDarwinProxyPlan(ctx, profile, stateDir, "", leasePath, runtime)
	if err != nil {
		return err
	}
	if err := executeDarwinChanges(ctx, runtime, plan.changes, "sysproxy_restore_cancelled", "sysproxy_restore_failed"); err != nil {
		return err
	}
	removeSysProxyBackup(stateDir)
	releaseSharedLeaseOwnership(leasePath, profile, !plan.siblingActive)
	return nil
}

func restoreSystemProxy(ctx context.Context, profile Profile, stateDir string, _ int) error {
	return restoreSystemProxyAt(ctx, profile, stateDir, DefaultSharedLeasePath(), defaultDarwinProxyRuntime())
}

// installCATrustAndApplySystemProxy installs the local CA and configures
// macOS automatic proxy PAC in ONE single administrator authorization dialog.
func installCATrustAndApplySystemProxy(ctx context.Context, profile Profile, caCertPath, stateDir, pacURL string) (pacConflict bool, err error) {
	if err := ensureRegularFile(caCertPath); err != nil {
		return false, err
	}
	commands := []string{
		"test ! -L " + shellQuote(caCertPath),
		"/usr/bin/security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain " + shellQuote(caCertPath),
	}
	plan, planErr := buildDarwinProxyPlan(ctx, profile, stateDir, pacURL, DefaultSharedLeasePath(), defaultDarwinProxyRuntime())
	if planErr != nil {
		if planErr.Error() != "sysproxy_conflict_pac" {
			return false, planErr
		}
		pacConflict = true
	} else {
		commands = append(commands, darwinApplyCommands(plan.changes)...)
	}
	if err := runDarwinAdminTransaction(ctx, commands, darwinRollbackCommands(plan.changes), "cert_install_cancelled", "cert_install_failed"); err != nil {
		return pacConflict, err
	}
	if !pacConflict {
		_, port, _ := parseLoopbackPACURL(pacURL)
		claimSharedLeaseOwnership(DefaultSharedLeasePath(), profile, port, pacURL)
	}
	return pacConflict, nil
}

// restoreSystemProxyAndUninstallCATrust clears any active PAC owned by this app
// (never touching a sibling app's PAC) and deletes our local CA in ONE dialog.
func restoreSystemProxyAndUninstallCATrust(ctx context.Context, profile Profile, caCertPath, sha1Hex, stateDir string, _ int) error {
	plan, err := buildDarwinProxyPlan(ctx, profile, stateDir, "", DefaultSharedLeasePath(), defaultDarwinProxyRuntime())
	if err != nil {
		return err
	}
	commands := darwinApplyCommands(plan.changes)
	if caCertPath != "" {
		if err := ensureRegularFile(caCertPath); err == nil {
			commands = append(commands, "/usr/bin/security remove-trusted-cert -d "+shellQuote(caCertPath)+" || true")
		}
	}
	if hex40.MatchString(sha1Hex) {
		commands = append(commands, "/usr/bin/security delete-certificate -Z "+strings.ToUpper(sha1Hex)+" /Library/Keychains/System.keychain || true")
	}
	if err := runDarwinAdminTransaction(ctx, commands, darwinRollbackCommands(plan.changes), "cert_uninstall_cancelled", "cert_uninstall_failed"); err != nil {
		return err
	}
	removeSysProxyBackup(stateDir)
	releaseSharedLeaseOwnership(DefaultSharedLeasePath(), profile, !plan.siblingActive)
	return nil
}

func systemProxySilentLifecycle() bool {
	return false
}

func tryLockPAC(fd uintptr) error { return unix.Flock(int(fd), unix.LOCK_EX|unix.LOCK_NB) }
