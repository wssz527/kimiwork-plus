package bridge

import (
	"errors"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/launcher"
)

const desktopLauncherCacheTTL = 5 * time.Second

type desktopLauncherCache struct {
	mu      sync.Mutex
	checked time.Time
	value   launcher.Status
}

// AttachDesktopLauncher binds the platform-native managed desktop launcher
// manager (Windows desktop Kimi.lnk takeover / macOS ~/Applications launcher).
func (s *Service) AttachDesktopLauncher(selfExe string, kimiExeFn func() string) *launcher.Manager {
	mgr := launcher.NewManager(launcher.Options{
		StateDir:         s.StateDir,
		DesktopExe:       launcher.DesktopExecutableFromSibling(selfExe),
		KimiExecutableFn: kimiExeFn,
	})
	if err := mgr.RefreshManagedShortcut(); err != nil {
		log.Printf("desktop shortcut refresh failed: %s", core.ErrorCode(err))
	}
	s.mu.Lock()
	s.DesktopLauncher = mgr
	s.mu.Unlock()
	s.invalidateDesktopLauncherCache()
	return mgr
}

func (s *Service) desktopLauncherManager() *launcher.Manager {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.DesktopLauncher
}

func (s *Service) invalidateDesktopLauncherCache() {
	s.launcherCache.mu.Lock()
	s.launcherCache.checked = time.Time{}
	s.launcherCache.mu.Unlock()
}

func (s *Service) desktopLauncherState() launcher.Status {
	mgr := s.desktopLauncherManager()
	if mgr == nil {
		return launcher.Status{
			Platform:  runtime.GOOS,
			Supported: false,
			Kind:      launcher.KindUnsupported,
			State:     launcher.StateUnsupported,
		}
	}
	s.launcherCache.mu.Lock()
	if !s.launcherCache.checked.IsZero() && time.Since(s.launcherCache.checked) < desktopLauncherCacheTTL {
		cached := s.launcherCache.value
		s.launcherCache.mu.Unlock()
		return cached
	}
	s.launcherCache.mu.Unlock()

	fresh := mgr.Inspect()
	s.launcherCache.mu.Lock()
	s.launcherCache.value = fresh
	s.launcherCache.checked = time.Now()
	s.launcherCache.mu.Unlock()
	return fresh
}

func (s *Service) desktopLauncherAction(in core.Document) (any, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()

	mgr := s.desktopLauncherManager()
	if mgr == nil {
		return nil, errors.New("desktop_launcher_unavailable")
	}
	enabled, ok := in["enabled"].(bool)
	if !ok {
		return nil, errors.New("invalid_desktop_launcher_request")
	}
	var (
		st  launcher.Status
		err error
	)
	if enabled {
		st, err = mgr.Enable()
	} else {
		st, err = mgr.Disable()
	}
	s.invalidateDesktopLauncherCache()
	s.InvalidateState("config")
	if err != nil {
		return nil, errors.New(core.ErrorCode(err))
	}
	state, stateErr := s.State()
	if stateErr != nil {
		return core.Document{"ok": true, "desktopLauncher": st}, nil
	}
	return core.Document{"ok": true, "desktopLauncher": st, "state": state}, nil
}

func (s *Service) desktopLauncherRevealAction() (any, error) {
	mgr := s.desktopLauncherManager()
	if mgr == nil {
		return nil, errors.New("desktop_launcher_unavailable")
	}
	if err := mgr.Reveal(); err != nil {
		return nil, errors.New(core.ErrorCode(err))
	}
	return core.Document{"ok": true}, nil
}
