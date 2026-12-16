package main

import (
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	themeModeLight = "light"
	themeModeDark  = "dark"
	themeModeAuto  = "auto"

	skinModeKimi    = "kimi"
	skinModeClassic = "classic"
)

var (
	themeLightBG   = application.NewRGB(0xff, 0xff, 0xff)
	themeDarkBG    = application.NewRGB(0x12, 0x12, 0x12)
	classicLightBG = application.NewRGB(0xf5, 0xf0, 0xe8)
	classicDarkBG  = application.NewRGB(0x17, 0x15, 0x12)
)

func windowBackgroundFor(dark bool, skin string) application.RGBA {
	if skin == skinModeClassic {
		if dark {
			return classicDarkBG
		}
		return classicLightBG
	}
	if dark {
		return themeDarkBG
	}
	return themeLightBG
}

func initialWindowBackground(dark bool) application.RGBA {
	return windowBackgroundFor(dark, skinModeKimi)
}

func normalizeSkinMode(raw string) string {
	if raw == skinModeClassic {
		return skinModeClassic
	}
	return skinModeKimi
}

func normalizeThemeMode(raw string) string {
	switch raw {
	case themeModeLight:
		return themeModeLight
	case themeModeDark:
		return themeModeDark
	default:
		return themeModeAuto
	}
}

type windowAppearanceController struct {
	mu           sync.Mutex
	mode         string
	skin         string
	window       *application.WebviewWindow
	extraWindows []*application.WebviewWindow
}

func (c *windowAppearanceController) addWindow(w *application.WebviewWindow) {
	if c == nil || w == nil {
		return
	}
	c.mu.Lock()
	c.extraWindows = append(c.extraWindows, w)
	c.mu.Unlock()
	c.apply()
}

func attachWindowAppearance(app *application.App, window *application.WebviewWindow, onNavigationComplete func()) *windowAppearanceController {
	ctrl := &windowAppearanceController{
		mode:   themeModeAuto,
		skin:   skinModeKimi,
		window: window,
	}
	ctrl.apply()

	app.Event.On("kwp:theme:light", func(*application.CustomEvent) {
		ctrl.setMode(themeModeLight)
	})
	app.Event.On("kwp:theme:dark", func(*application.CustomEvent) {
		ctrl.setMode(themeModeDark)
	})
	app.Event.On("kwp:theme:auto", func(*application.CustomEvent) {
		ctrl.setMode(themeModeAuto)
	})
	app.Event.On("kwp:skin:kimi", func(*application.CustomEvent) {
		ctrl.setSkin(skinModeKimi)
	})
	app.Event.On("kwp:skin:classic", func(*application.CustomEvent) {
		ctrl.setSkin(skinModeClassic)
	})
	app.Event.On("kwp:win:minimize", func(*application.CustomEvent) {
		if window != nil {
			application.InvokeAsync(func() { window.Minimise() })
		}
	})
	app.Event.On("kwp:win:toggle-maximize", func(*application.CustomEvent) {
		if window != nil {
			application.InvokeAsync(func() { window.ToggleMaximise() })
		}
	})
	app.Event.On("kwp:win:close", func(*application.CustomEvent) {
		if window != nil {
			application.InvokeAsync(func() { window.Close() })
		}
	})
	app.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) {
		ctrl.onSystemThemeChanged()
	})
	attachPlatformWindowHooks(app, window, ctrl, onNavigationComplete)
	return ctrl
}

func (c *windowAppearanceController) setMode(raw string) {
	mode := normalizeThemeMode(raw)
	c.mu.Lock()
	c.mode = mode
	c.mu.Unlock()
	c.apply()
}

func (c *windowAppearanceController) setSkin(raw string) {
	skin := normalizeSkinMode(raw)
	c.mu.Lock()
	c.skin = skin
	c.mu.Unlock()
	c.apply()
}

func (c *windowAppearanceController) currentMode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mode
}

func (c *windowAppearanceController) currentSkin() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.skin
}

func (c *windowAppearanceController) onSystemThemeChanged() {
	if c.currentMode() == themeModeAuto {
		c.apply()
	}
}

func (c *windowAppearanceController) apply() {
	c.mu.Lock()
	mainWin := c.window
	extras := append([]*application.WebviewWindow(nil), c.extraWindows...)
	mode := c.mode
	skin := c.skin
	c.mu.Unlock()
	if mainWin == nil && len(extras) == 0 {
		return
	}
	application.InvokeAsync(func() {
		if mainWin != nil {
			applyPlatformWindowTheme(mainWin, mode, skin)
		}
		for _, w := range extras {
			if w == nil {
				continue
			}
			applyPlatformWindowTheme(w, mode, skin)
			w.ExecJS(`if (window.__kwpTraySyncTheme) window.__kwpTraySyncTheme();`)
		}
	})
}
