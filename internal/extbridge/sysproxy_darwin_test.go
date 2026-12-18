//go:build darwin

package extbridge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type fakeDarwinProxy struct {
	services         []string
	state            map[string]darwinServiceSetting
	readErrs         map[string]error
	listErr          error
	failCommand      string
	transactionCalls int
	commands         []string
	rollback         []string
}

func newFakeDarwinProxy(services []string, state map[string]darwinServiceSetting) *fakeDarwinProxy {
	return &fakeDarwinProxy{
		services: append([]string(nil), services...),
		state:    state,
		readErrs: map[string]error{},
	}
}

func (f *fakeDarwinProxy) runtime() darwinProxyRuntime {
	return darwinProxyRuntime{
		targetServices: func(context.Context) ([]string, error) {
			if f.listErr != nil {
				return nil, f.listErr
			}
			return append([]string(nil), f.services...), nil
		},
		readService: func(_ context.Context, service string) (string, bool, error) {
			if err := f.readErrs[service]; err != nil {
				return "", false, err
			}
			setting, ok := f.state[service]
			if !ok {
				return "", false, errors.New("unknown service")
			}
			return setting.url, setting.enabled, nil
		},
		probeSibling: func(context.Context, string, int) bool { return true },
		runTransaction: func(_ context.Context, commands, rollback []string, _, failCode string) error {
			return f.runTransaction(commands, rollback, failCode)
		},
	}
}

func (f *fakeDarwinProxy) runTransaction(commands, rollback []string, failCode string) error {
	f.transactionCalls++
	f.commands = append([]string(nil), commands...)
	f.rollback = append([]string(nil), rollback...)
	status := 0
	for _, command := range commands {
		if command == f.failCommand {
			status = 1
			break
		}
		if err := f.applyCommand(command); err != nil {
			status = 1
			break
		}
	}
	if status != 0 {
		for _, command := range rollback {
			_ = f.applyCommand(command)
		}
		return errors.New(failCode)
	}
	return nil
}

func (f *fakeDarwinProxy) applyCommand(command string) error {
	for _, service := range f.services {
		quoted := shellQuote(service)
		if prefix := "/usr/sbin/networksetup -setautoproxyurl " + quoted + " "; strings.HasPrefix(command, prefix) {
			raw := strings.TrimPrefix(command, prefix)
			url, ok := unquoteDarwinTestArg(raw)
			if !ok {
				return errors.New("invalid test URL argument")
			}
			setting := f.state[service]
			setting.url = url
			setting.enabled = url != ""
			f.state[service] = setting
			return nil
		}
		if prefix := "/usr/sbin/networksetup -setautoproxystate " + quoted + " "; strings.HasPrefix(command, prefix) {
			switch strings.TrimPrefix(command, prefix) {
			case "on":
				setting := f.state[service]
				setting.enabled = true
				f.state[service] = setting
				return nil
			case "off":
				setting := f.state[service]
				setting.enabled = false
				f.state[service] = setting
				return nil
			}
		}
	}
	return errors.New("unexpected test command: " + command)
}

func unquoteDarwinTestArg(raw string) (string, bool) {
	if len(raw) < 2 || raw[0] != '\'' || raw[len(raw)-1] != '\'' {
		return "", false
	}
	return strings.ReplaceAll(raw[1:len(raw)-1], "'\\''", "'"), true
}

func assertDarwinState(t *testing.T, world *fakeDarwinProxy, want map[string]darwinServiceSetting) {
	t.Helper()
	if !reflect.DeepEqual(world.state, want) {
		t.Fatalf("network state = %#v, want %#v", world.state, want)
	}
}

func TestDarwinReadFailureDoesNotWrite(t *testing.T) {
	profile := KimiCodeProfile()
	pacURL := "http://127.0.0.1:28767" + profile.CanonicalPACPath
	services := []string{"Wi-Fi", "Ethernet"}
	initial := map[string]darwinServiceSetting{
		"Wi-Fi":    {url: "https://corp.example/office.pac", enabled: false},
		"Ethernet": {url: "https://corp.example/ethernet.pac", enabled: false},
	}

	t.Run("apply", func(t *testing.T) {
		world := newFakeDarwinProxy(services, cloneDarwinState(initial))
		world.readErrs["Ethernet"] = errors.New("networksetup failed")
		dir := t.TempDir()
		leasePath := filepath.Join(dir, "extbridge-lease.json")

		err := applySystemProxyAt(context.Background(), profile, filepath.Join(dir, "state"), pacURL, leasePath, world.runtime())
		if err == nil || !strings.Contains(err.Error(), "sysproxy_read_failed") {
			t.Fatalf("apply error = %v, want sysproxy_read_failed", err)
		}
		if world.transactionCalls != 0 {
			t.Fatalf("transaction calls = %d, want 0", world.transactionCalls)
		}
		status := inspectSystemProxyWithRuntime(context.Background(), profile, 28767, leasePath, world.runtime())
		if status.CheckError != "sysproxy_read_failed" {
			t.Fatalf("inspect CheckError = %q, want sysproxy_read_failed", status.CheckError)
		}
		assertDarwinState(t, world, initial)
		if _, err := os.Stat(sysProxyBackupPath(filepath.Join(dir, "state"))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup should not be written after read failure: %v", err)
		}
		if _, err := os.Stat(leasePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("lease should not be written after read failure: %v", err)
		}
	})

	t.Run("service list", func(t *testing.T) {
		world := newFakeDarwinProxy(services, cloneDarwinState(initial))
		world.listErr = errors.New("network service order failed")
		dir := t.TempDir()

		err := applySystemProxyAt(context.Background(), profile, filepath.Join(dir, "state"), pacURL, filepath.Join(dir, "extbridge-lease.json"), world.runtime())
		if err == nil || !strings.Contains(err.Error(), "sysproxy_read_failed") {
			t.Fatalf("apply error = %v, want sysproxy_read_failed", err)
		}
		status := inspectSystemProxyWithRuntime(context.Background(), profile, 28767, filepath.Join(dir, "extbridge-lease.json"), world.runtime())
		if status.CheckError != "sysproxy_read_failed" {
			t.Fatalf("inspect CheckError = %q, want sysproxy_read_failed", status.CheckError)
		}
		if world.transactionCalls != 0 {
			t.Fatalf("transaction calls = %d, want 0", world.transactionCalls)
		}
	})

	t.Run("restore", func(t *testing.T) {
		world := newFakeDarwinProxy(services, map[string]darwinServiceSetting{
			"Wi-Fi":    {url: pacURL, enabled: true},
			"Ethernet": {url: "https://corp.example/ethernet.pac", enabled: true},
		})
		world.readErrs["Ethernet"] = errors.New("networksetup failed")
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		leasePath := filepath.Join(dir, "extbridge-lease.json")
		backup := sysProxyBackup{DarwinServices: []darwinServicePACBackup{
			{Service: "Wi-Fi", PreviousURL: initial["Wi-Fi"].url, PreviousEnabled: true},
			{Service: "Ethernet", PreviousURL: initial["Ethernet"].url, PreviousEnabled: false},
		}}
		if err := writeSysProxyBackup(stateDir, backup); err != nil {
			t.Fatalf("writeSysProxyBackup: %v", err)
		}

		err := restoreSystemProxyAt(context.Background(), profile, stateDir, leasePath, world.runtime())
		if err == nil || !strings.Contains(err.Error(), "sysproxy_read_failed") {
			t.Fatalf("restore error = %v, want sysproxy_read_failed", err)
		}
		if world.transactionCalls != 0 {
			t.Fatalf("transaction calls = %d, want 0", world.transactionCalls)
		}
		if _, err := os.Stat(sysProxyBackupPath(stateDir)); err != nil {
			t.Fatalf("backup should remain after failed restore: %v", err)
		}
	})
}

func TestDarwinApplyPartialFailureRollsBackEveryInterface(t *testing.T) {
	profile := KimiCodeProfile()
	pacURL := "http://127.0.0.1:28767" + profile.CanonicalPACPath
	services := []string{"Wi-Fi", "Ethernet"}
	thirdParty := map[string]darwinServiceSetting{
		"Wi-Fi":    {url: "https://corp.example/office.pac", enabled: false},
		"Ethernet": {url: "https://corp.example/ethernet.pac", enabled: false},
	}
	wantBackup := []darwinServicePACBackup{
		{Service: "Ethernet", PreviousURL: thirdParty["Ethernet"].url, PreviousEnabled: false},
		{Service: "Wi-Fi", PreviousURL: thirdParty["Wi-Fi"].url, PreviousEnabled: false},
	}
	failCommand := "/usr/sbin/networksetup -setautoproxystate " + shellQuote("Ethernet") + " on"

	t.Run("third party", func(t *testing.T) {
		world := newFakeDarwinProxy(services, cloneDarwinState(thirdParty))
		world.failCommand = failCommand
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		leasePath := filepath.Join(dir, "extbridge-lease.json")

		err := applySystemProxyAt(context.Background(), profile, stateDir, pacURL, leasePath, world.runtime())
		if err == nil || !strings.Contains(err.Error(), "sysproxy_apply_failed") {
			t.Fatalf("apply error = %v, want sysproxy_apply_failed", err)
		}
		if world.transactionCalls != 1 {
			t.Fatalf("transaction calls = %d, want 1", world.transactionCalls)
		}
		if len(world.commands) != 4 || len(world.rollback) != 4 {
			t.Fatalf("commands=%d rollback=%d, want 4 each", len(world.commands), len(world.rollback))
		}
		assertDarwinState(t, world, thirdParty)
		backup := readSysProxyBackup(stateDir)
		if !reflect.DeepEqual(backup.DarwinServices, wantBackup) {
			t.Fatalf("backup = %#v, want %#v", backup.DarwinServices, wantBackup)
		}
		lease, ok := ReadSharedLease(leasePath)
		if !ok || lease.Owner != nil || lease.OriginalProxy == nil || !reflect.DeepEqual(lease.OriginalProxy.DarwinServices, wantBackup) {
			t.Fatalf("lease after rollback = %+v (exists=%v)", lease, ok)
		}
	})

	t.Run("explicit handover", func(t *testing.T) {
		selfProfile := KimiCodeProfile()
		siblingProfile := KimiWorkProfile()
		siblingPAC := "http://127.0.0.1:28766" + siblingProfile.CanonicalPACPath
		initial := map[string]darwinServiceSetting{
			"Wi-Fi":    {url: siblingPAC, enabled: true},
			"Ethernet": thirdParty["Ethernet"],
		}
		world := newFakeDarwinProxy(services, cloneDarwinState(initial))
		world.failCommand = failCommand
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		leasePath := filepath.Join(dir, "extbridge-lease.json")
		if err := writeSysProxyBackup(stateDir, sysProxyBackup{DarwinServices: wantBackup}); err != nil {
			t.Fatalf("writeSysProxyBackup: %v", err)
		}
		if err := WriteSharedLease(leasePath, SharedLease{
			SchemaVersion: LeaseSchemaVersion,
			Owner:         &LeaseOwner{AppID: siblingProfile.AppID, AppName: siblingProfile.AppName, Port: 28766, PACURL: siblingPAC},
			OriginalProxy: &SharedOriginalProxy{DarwinServices: wantBackup},
		}); err != nil {
			t.Fatalf("WriteSharedLease: %v", err)
		}

		ctx := context.WithValue(context.Background(), handoverKey{}, true)
		err := applySystemProxyAt(ctx, selfProfile, stateDir, pacURL, leasePath, world.runtime())
		if err == nil || !strings.Contains(err.Error(), "sysproxy_apply_failed") {
			t.Fatalf("apply error = %v, want sysproxy_apply_failed", err)
		}
		assertDarwinState(t, world, initial)
		lease, ok := ReadSharedLease(leasePath)
		if !ok || lease.Owner == nil || lease.Owner.AppID != siblingProfile.AppID {
			t.Fatalf("failed handover changed lease owner: %+v", lease)
		}
		if lease.OriginalProxy == nil || !reflect.DeepEqual(lease.OriginalProxy.DarwinServices, wantBackup) {
			t.Fatalf("failed handover changed original settings: %+v", lease.OriginalProxy)
		}
	})
}

func TestDarwinTransactionScriptRollsBackAfterFailure(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "actions.log")
	appendCmd := func(value string) string {
		return "printf " + shellQuote(value+"\\n") + " >> " + shellQuote(logPath)
	}
	commands := []string{appendCmd("first"), appendCmd("second"), "false", appendCmd("skipped")}
	rollback := []string{appendCmd("rollback-2"), appendCmd("rollback-1")}

	err := exec.Command("/bin/sh", "-c", darwinTransactionScript(commands, rollback)).Run()
	if err == nil {
		t.Fatal("transaction script should fail")
	}
	raw, readErr := os.ReadFile(logPath)
	if readErr != nil {
		t.Fatalf("ReadFile: %v", readErr)
	}
	if got, want := string(raw), "first\nsecond\nrollback-2\nrollback-1\n"; got != want {
		t.Fatalf("executed actions = %q, want %q", got, want)
	}

	successLog := filepath.Join(t.TempDir(), "success.log")
	successCommands := []string{"printf 'ok\\n' >> " + shellQuote(successLog)}
	neverRollback := []string{"printf 'bad\\n' >> " + shellQuote(successLog)}
	if err := exec.Command("/bin/sh", "-c", darwinTransactionScript(successCommands, neverRollback)).Run(); err != nil {
		t.Fatalf("successful transaction failed: %v", err)
	}
	raw, readErr = os.ReadFile(successLog)
	if readErr != nil {
		t.Fatalf("ReadFile: %v", readErr)
	}
	if got, want := string(raw), "ok\n"; got != want {
		t.Fatalf("successful actions = %q, want %q", got, want)
	}
}

func TestDarwinRestoreDisabledSelfAndPreservesSibling(t *testing.T) {
	selfProfile := KimiCodeProfile()
	siblingProfile := KimiWorkProfile()
	selfPAC := "http://127.0.0.1:28767" + selfProfile.CanonicalPACPath
	siblingPAC := "http://127.0.0.1:28766" + siblingProfile.CanonicalPACPath
	services := []string{"Wi-Fi", "Ethernet"}
	initial := map[string]darwinServiceSetting{
		"Wi-Fi":    {url: selfPAC, enabled: false},
		"Ethernet": {url: siblingPAC, enabled: true},
	}
	world := newFakeDarwinProxy(services, cloneDarwinState(initial))
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	leasePath := filepath.Join(dir, "extbridge-lease.json")
	original := []darwinServicePACBackup{
		{Service: "Wi-Fi", PreviousURL: "https://corp.example/office.pac", PreviousEnabled: false},
		{Service: "Ethernet", PreviousURL: "https://corp.example/ethernet.pac", PreviousEnabled: true},
	}
	if err := writeSysProxyBackup(stateDir, sysProxyBackup{DarwinServices: original}); err != nil {
		t.Fatalf("writeSysProxyBackup: %v", err)
	}
	if err := WriteSharedLease(leasePath, SharedLease{
		SchemaVersion: LeaseSchemaVersion,
		Owner:         &LeaseOwner{AppID: selfProfile.AppID, AppName: selfProfile.AppName, Port: 28767, PACURL: selfPAC},
		OriginalProxy: &SharedOriginalProxy{DarwinServices: original},
	}); err != nil {
		t.Fatalf("WriteSharedLease: %v", err)
	}

	if err := restoreSystemProxyAt(context.Background(), selfProfile, stateDir, leasePath, world.runtime()); err != nil {
		t.Fatalf("restoreSystemProxyAt: %v", err)
	}
	want := map[string]darwinServiceSetting{
		"Wi-Fi":    {url: "https://corp.example/office.pac", enabled: false},
		"Ethernet": {url: siblingPAC, enabled: true},
	}
	assertDarwinState(t, world, want)
	if len(world.commands) != 2 {
		t.Fatalf("restore commands = %#v, want 2 commands for Wi-Fi only", world.commands)
	}
	for _, command := range world.commands {
		if strings.Contains(command, shellQuote("Ethernet")) {
			t.Fatalf("restore touched sibling interface: %s", command)
		}
	}
	lease, ok := ReadSharedLease(leasePath)
	if !ok || lease.Owner != nil || lease.OriginalProxy == nil {
		t.Fatalf("lease after mixed restore = %+v (exists=%v), want original backup retained", lease, ok)
	}
}

func TestDarwinMixedOwnershipNeedsExplicitHandover(t *testing.T) {
	selfProfile := KimiCodeProfile()
	siblingProfile := KimiWorkProfile()
	selfPAC := "http://127.0.0.1:28767" + selfProfile.CanonicalPACPath
	siblingPAC := "http://127.0.0.1:28766" + siblingProfile.CanonicalPACPath
	services := []string{"Wi-Fi", "Ethernet"}
	initial := map[string]darwinServiceSetting{
		"Wi-Fi":    {url: selfPAC, enabled: true},
		"Ethernet": {url: siblingPAC, enabled: true},
	}
	original := []darwinServicePACBackup{
		{Service: "Wi-Fi", PreviousURL: "https://corp.example/office.pac", PreviousEnabled: true},
		{Service: "Ethernet", PreviousURL: "https://corp.example/ethernet.pac", PreviousEnabled: false},
	}
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	leasePath := filepath.Join(dir, "extbridge-lease.json")
	if err := writeSysProxyBackup(stateDir, sysProxyBackup{DarwinServices: original}); err != nil {
		t.Fatalf("writeSysProxyBackup: %v", err)
	}
	if err := WriteSharedLease(leasePath, SharedLease{
		SchemaVersion: LeaseSchemaVersion,
		Owner:         &LeaseOwner{AppID: siblingProfile.AppID, AppName: siblingProfile.AppName, Port: 28766, PACURL: siblingPAC},
		OriginalProxy: &SharedOriginalProxy{DarwinServices: original},
	}); err != nil {
		t.Fatalf("WriteSharedLease: %v", err)
	}
	world := newFakeDarwinProxy(services, cloneDarwinState(initial))

	st := inspectSystemProxyWithRuntime(context.Background(), selfProfile, 28767, leasePath, world.runtime())
	if !st.Active || st.SiblingOwner == nil || !st.OwnService {
		t.Fatalf("mixed service ownership lost: %+v", st)
	}
	err := applySystemProxyAt(context.Background(), selfProfile, stateDir, selfPAC, leasePath, world.runtime())
	if err == nil || !strings.Contains(err.Error(), "sysproxy_owner_changed") {
		t.Fatalf("ordinary apply error = %v, want sysproxy_owner_changed", err)
	}
	if world.transactionCalls != 0 {
		t.Fatalf("ordinary apply transaction calls = %d, want 0", world.transactionCalls)
	}
	assertDarwinState(t, world, initial)
	if lease, _ := ReadSharedLease(leasePath); lease.Owner == nil || lease.Owner.AppID != siblingProfile.AppID {
		t.Fatalf("ordinary apply changed sibling lease: %+v", lease)
	}

	explicit := context.WithValue(context.Background(), handoverKey{}, true)
	if err := applySystemProxyAt(explicit, selfProfile, stateDir, selfPAC, leasePath, world.runtime()); err != nil {
		t.Fatalf("explicit handover apply: %v", err)
	}
	assertDarwinState(t, world, map[string]darwinServiceSetting{
		"Wi-Fi":    {url: selfPAC, enabled: true},
		"Ethernet": {url: selfPAC, enabled: true},
	})
	lease, ok := ReadSharedLease(leasePath)
	if !ok || lease.Owner == nil || lease.Owner.AppID != selfProfile.AppID {
		t.Fatalf("lease owner after handover = %+v (exists=%v)", lease, ok)
	}
	if lease.OriginalProxy == nil || !reflect.DeepEqual(lease.OriginalProxy.DarwinServices, original) {
		t.Fatalf("handover lost user original settings: %+v", lease.OriginalProxy)
	}
	if err := restoreSystemProxyAt(context.Background(), selfProfile, stateDir, leasePath, world.runtime()); err != nil {
		t.Fatalf("restore after handover: %v", err)
	}
	assertDarwinState(t, world, map[string]darwinServiceSetting{
		"Wi-Fi":    {url: original[0].PreviousURL, enabled: original[0].PreviousEnabled},
		"Ethernet": {url: original[1].PreviousURL, enabled: original[1].PreviousEnabled},
	})
}

func TestDarwinTrustHelpers(t *testing.T) {
	if got := parseDarwinKeychainPath("    \"/Users/demo/Library/Keychains/login.keychain-db\"\n"); got != "/Users/demo/Library/Keychains/login.keychain-db" {
		t.Fatalf("parseDarwinKeychainPath = %q", got)
	}
	if got := parseDarwinKeychainPath("\"/Library/Keychains/System.keychain\"\n"); got != "" {
		t.Fatalf("expected System.keychain to be ignored, got %q", got)
	}
	if !isDarwinSecurityCancel("SecTrustSettingsSetTrustSettings: The authorization was canceled by the user.") {
		t.Fatalf("expected macOS user cancel text to be classified as cancel")
	}
	if !isDarwinSecurityCancel("execution error: User canceled. (-128)") {
		t.Fatalf("expected -128 cancel to be classified as cancel")
	}
	if isDarwinSecurityCancel("SecTrustSettingsSetTrustSettings: The authorization was denied since no user interaction was possible.") {
		t.Fatalf("expected -60007 interaction denied NOT to be classified as user cancel")
	}
	if !isDarwinSecurityNotFound("SecTrustSettingsRemoveTrustSettings: The specified Trust Settings Record was not found.") {
		t.Fatalf("expected missing trust record to be classified as not found")
	}
}

func cloneDarwinState(in map[string]darwinServiceSetting) map[string]darwinServiceSetting {
	out := make(map[string]darwinServiceSetting, len(in))
	for service, setting := range in {
		out[service] = setting
	}
	return out
}
