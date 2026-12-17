package main

import (
	"context"
	"errors"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/bridge"
)

func TestRunLaunchKimiPrefersManagedAndFallsBackSafely(t *testing.T) {
	// 1. Managed launch succeeds -> never invokes fallback.
	fallbackCalls := 0
	managedCalls := 0
	err := runLaunchKimiWithDeps("/tmp/state", "/app/KimiWorkPlus", "", launchKimiDeps{
		ensureDaemon: func(stateDir, daemonExe string) (bridge.Endpoint, error) {
			return bridge.Endpoint{URL: "http://127.0.0.1:28765", Key: "k"}, nil
		},
		openWork: func(ctx context.Context, stateDir string) error {
			managedCalls++
			return nil
		},
		detectOfficial: func(stateDir, explicit string) string { return "/Applications/Kimi.app" },
		startOfficial: func(target string) error {
			fallbackCalls++
			return nil
		},
	})
	if err != nil || managedCalls != 1 || fallbackCalls != 0 {
		t.Fatalf("managed path failed: err=%v managed=%d fallback=%d", err, managedCalls, fallbackCalls)
	}

	// 2. Managed launch fails (e.g., unmanaged Kimi already running or daemon down) -> launches official Kimi fallback!
	started := ""
	err = runLaunchKimiWithDeps("/tmp/state", "/app/KimiWorkPlus", "", launchKimiDeps{
		ensureDaemon: func(stateDir, daemonExe string) (bridge.Endpoint, error) {
			return bridge.Endpoint{}, errors.New("daemon_down")
		},
		openWork: func(ctx context.Context, stateDir string) error {
			return nil
		},
		detectOfficial: func(stateDir, explicit string) string { return "/Applications/Kimi.app" },
		startOfficial: func(target string) error {
			started = target
			return nil
		},
	})
	if err != nil || started != "/Applications/Kimi.app" {
		t.Fatalf("fallback path failed: err=%v started=%q", err, started)
	}
}
