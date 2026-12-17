package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/wssz527/kimiwork-plus/internal/bridge"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/launcher"
)

type launchKimiDeps struct {
	ensureDaemon   func(stateDir, daemonExe string) (bridge.Endpoint, error)
	openWork       func(ctx context.Context, stateDir string) error
	detectOfficial func(stateDir, explicitFallback string) string
	startOfficial  func(target string) error
}

func defaultLaunchKimiDeps() launchKimiDeps {
	return launchKimiDeps{
		ensureDaemon: bridge.Ensure,
		openWork: func(ctx context.Context, stateDir string) error {
			client := accountTrayClient{
				dir: stateDir,
				client: &http.Client{
					Timeout: trayOpenWorkTimeout,
					CheckRedirect: func(*http.Request, []*http.Request) error {
						return http.ErrUseLastResponse
					},
				},
			}
			return client.openWork(ctx)
		},
		detectOfficial: resolveOfficialKimiFallback,
		startOfficial:  startOfficialKimiFallback,
	}
}

func resolveOfficialKimiFallback(stateDir, explicitFallback string) string {
	explicitFallback = strings.TrimSpace(explicitFallback)
	if explicitFallback != "" && launcher.ValidateOfficialKimiExecutable(runtime.GOOS, explicitFallback) {
		if _, err := os.Stat(explicitFallback); err == nil {
			return explicitFallback
		}
	}
	if runtime.GOOS == "windows" && stateDir != "" {
		if recorded := launcher.RecordedOriginalKimiExecutable(stateDir); recorded != "" {
			if _, err := os.Stat(recorded); err == nil {
				return recorded
			}
		}
	}
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	if installs := kimi.Detect(runtime.GOOS, env); len(installs) > 0 {
		for _, inst := range installs {
			if launcher.ValidateOfficialKimiExecutable(runtime.GOOS, inst.Application) {
				if _, err := os.Stat(inst.Application); err == nil {
					return inst.Application
				}
			}
		}
	}
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/Applications/Kimi.app"); err == nil {
			return "/Applications/Kimi.app"
		}
	}
	return ""
}

func runLaunchKimiWithDeps(stateDir, desktopExe, fallbackKimi string, deps launchKimiDeps) error {
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	daemonExe := ""
	if strings.TrimSpace(desktopExe) != "" {
		daemonExe = filepath.Join(filepath.Dir(desktopExe), "gateway-daemon"+suffix)
	}
	var managedErr error
	if stateDir != "" && daemonExe != "" && deps.ensureDaemon != nil && deps.openWork != nil {
		if _, err := deps.ensureDaemon(stateDir, daemonExe); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), trayOpenWorkTimeout)
			managedErr = deps.openWork(ctx, stateDir)
			cancel()
			if managedErr == nil {
				return nil
			}
		} else {
			managedErr = err
		}
	}
	// Guarantee clicking the desktop icon always opens or focuses Kimi even if
	// the local daemon is unavailable or an unmanaged Kimi is already running.
	if deps.detectOfficial != nil && deps.startOfficial != nil {
		if target := deps.detectOfficial(stateDir, fallbackKimi); target != "" {
			if err := deps.startOfficial(target); err == nil {
				return nil
			}
		}
	}
	return managedErr
}
