package extbridge

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCommitSettingsProtectsPACAndLiveListener(t *testing.T) {
	for _, profile := range []Profile{KimiCodeProfile(), KimiWorkProfile()} {
		t.Run(profile.AppID, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			silent := false
			var pac string
			var restoreErr error
			var mixed bool
			changes := 0
			m := NewManager(Options{
				Profile: profile, StateDir: dir, SharedLeasePath: filepath.Join(dir, "lease.json"), SilentSysProxy: &silent,
				VerifyTrust: func(context.Context, string, []byte, string) (bool, error) { return true, nil },
				InspectSysProxy: func(context.Context, int) SystemProxyStatus {
					if mixed {
						return SystemProxyStatus{Supported: true, Active: true, OwnService: true, ConfiguredURL: pac, SiblingOwner: &SiblingOwnerStatus{AppID: profile.Siblings[0].AppID}}
					}
					return SystemProxyStatus{Supported: true, ConfiguredURL: pac}
				},
				ProbeSiblingAlive: func(context.Context, string, int) bool { return true },
				ApplySysProxy:     func(_ context.Context, _, u string) error { changes++; pac = u; return nil },
				RestoreSysProxy: func(context.Context, string, int) error {
					changes++
					if restoreErr == nil {
						pac = ""
					}
					return restoreErr
				},
			})
			defer m.Close()
			stored := profile.DefaultConfig()
			cfg := stored
			cfg.Enabled = true
			cfg.Port = pickFreePort(t)
			edit := func(c Config) error {
				_, err := m.CommitSettings(ctx, c, SaveSettings, func() (func() error, error) {
					before := stored
					stored = c
					return func() error { stored = before; return nil }, nil
				})
				return err
			}
			if err := edit(cfg); err != nil || !profile.IsOurPACURL(pac, cfg.Port) {
				t.Fatalf("enable: %v %q", err, pac)
			}
			prev := cfg
			cfg.Port = pickFreePort(t)
			mixed = true
			if err := edit(cfg); err == nil || err.Error() != "sysproxy_owner_changed" || stored != prev || m.ListenPort() != prev.Port || changes != 1 {
				t.Fatalf("mixed port edit: err=%v stored=%+v listener=%d", err, stored, m.ListenPort())
			}
			mixed = false
			writeErr := errors.New("store conflict")
			_, err := m.CommitSettings(ctx, cfg, EnableOrDisable, func() (func() error, error) { return nil, writeErr })
			if !errors.Is(err, writeErr) || changes != 1 || m.ListenPort() != prev.Port || !profile.IsOurPACURL(pac, prev.Port) {
				t.Fatalf("failed write changed live state: %v %q %d", err, pac, m.ListenPort())
			}
			if err := edit(cfg); err != nil || !profile.IsOurPACURL(pac, cfg.Port) {
				t.Fatalf("port edit: %v %q", err, pac)
			}
			prev = cfg
			cfg.AutoSystemProxy = false
			restoreErr = errors.New("sysproxy_restore_cancelled")
			if err := edit(cfg); !errors.Is(err, restoreErr) || stored != prev || m.currentConfig() != prev || !profile.IsOurPACURL(pac, prev.Port) {
				t.Fatalf("cancel failed: %v %q", err, pac)
			}
			off := prev
			off.Enabled = false
			if _, err := m.OneClickTakeover(ctx, off); !errors.Is(err, restoreErr) || m.ListenPort() != prev.Port || m.currentConfig() != prev {
				t.Fatalf("cancelled shutdown broke live PAC: %v %q", err, pac)
			}
			restoreErr = nil
			if err := edit(cfg); err != nil || pac != "" {
				t.Fatalf("restore: %v %q", err, pac)
			}
			sibling := KimiWorkProfile()
			if profile.AppID == sibling.AppID {
				sibling = KimiCodeProfile()
			}
			for _, other := range []string{fmt.Sprintf("http://127.0.0.1:%d%s", sibling.DefaultPort, sibling.CanonicalPACPath), "https://example.org/proxy.pac"} {
				pac = other
				before := changes
				cfg.AutoSystemProxy = true
				if err := edit(cfg); err != nil {
					t.Fatal(err)
				}
				cfg.AutoSystemProxy = false
				if err := edit(cfg); err != nil || pac != other || changes != before {
					t.Fatalf("disturbed %s: %v %s", other, err, pac)
				}
			}
		})
	}
}

func TestConcurrentPACChangeDoesNotStealLease(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("no native system proxy")
	}
	opts := Options{SharedLeasePath: filepath.Join(t.TempDir(), "lease.json")}
	a, b := NewManager(opts), NewManager(opts)
	release, err := a.lockPAC()
	if err != nil {
		t.Fatal(err)
	}
	if unlock, err := b.lockPAC(); err == nil {
		unlock()
		release()
		t.Fatal("second writer entered while first owned the lease")
	}
	release()
	unlock, err := b.lockPAC()
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

// Both apps listen on real loopback ports but share only a simulated system
// proxy. Startup, stale views and teardown must leave the other owner intact.
func TestTwoManagersShareOneProxy(t *testing.T) {
	for _, first := range []Profile{KimiCodeProfile(), KimiWorkProfile()} {
		t.Run(first.AppID, func(t *testing.T) {
			second := KimiWorkProfile()
			if first.AppID == second.AppID {
				second = KimiCodeProfile()
			}
			ctx := context.Background()
			lease := filepath.Join(t.TempDir(), "lease.json")
			silent := true
			pac := ""
			writes := 0
			start := func(profile Profile) *Manager {
				m := NewManager(Options{
					StateDir: t.TempDir(), Profile: profile, SharedLeasePath: lease, SilentSysProxy: &silent,
					InspectSysProxy: func(context.Context, int) SystemProxyStatus {
						return SystemProxyStatus{Supported: true, ConfiguredURL: pac}
					},
					ApplySysProxy:     func(_ context.Context, _, u string) error { writes++; pac = u; return nil },
					RestoreSysProxy:   func(context.Context, string, int) error { writes++; pac = ""; return nil },
					VerifyTrust:       func(context.Context, string, []byte, string) (bool, error) { return true, nil },
					ProbeSiblingAlive: func(context.Context, string, int) bool { return true },
				})
				t.Cleanup(func() { _ = m.Close() })
				cfg := profile.DefaultConfig()
				cfg.Port = pickFreePort(t)
				cfg.Enabled = true
				if err := m.Configure(cfg); err != nil {
					t.Fatal(err)
				}
				m.SyncSilentSystemProxy(ctx)
				return m
			}
			a, b := start(first), start(second)
			if writes != 1 || !first.IsOurPACURL(pac, a.ListenPort()) {
				t.Fatalf("startup contention: %q writes=%d", pac, writes)
			}
			if _, err := b.ApplySystemProxy(ctx); err == nil {
				t.Fatal("stale recovery seized proxy")
			}
			if _, err := b.CommitSettings(ctx, b.currentConfig(), EnableOrDisable, func() (func() error, error) { t.Fatal("stale edit persisted"); return nil, nil }); err == nil {
				t.Fatal("stale edit succeeded")
			}
			if _, err := b.OneClickTakeover(ctx, b.currentConfig()); err != nil {
				t.Fatal(err)
			}
			a.SyncSilentSystemProxy(ctx)
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			current, ok := ReadSharedLease(lease)
			if writes != 2 || !second.IsOurPACURL(pac, b.ListenPort()) || !ok || current.Owner == nil || current.Owner.AppID != second.AppID {
				t.Fatalf("old owner disturbed handover: %q %+v", pac, current)
			}
			if err := b.Close(); err != nil || writes != 3 || pac != "" {
				t.Fatalf("final restore %q %d %v", pac, writes, err)
			}
		})
	}
}
