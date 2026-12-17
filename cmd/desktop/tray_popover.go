package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wssz527/kimiwork-plus/internal/bridge"
)

const (
	trayPopoverWidth    = 316
	trayPopoverHeight   = 350
	trayPopoverMinH     = 260
	trayPopoverMaxH     = 480
	trayPopoverStepH    = 20
	trayPopoverOffset   = 8
	trayBlurDebounceMS  = 280
)

type trayPopoverController struct {
	mu           sync.Mutex
	app          *application.App
	tray         *application.SystemTray
	window       *application.WebviewWindow
	client       accountTrayClient
	openMain     func()
	nav          *windowNavController
	fallbackMenu func()
	currentURL   string
	currentH     atomic.Int32
	failed       atomic.Bool
	lastHiddenMS atomic.Int64
}

func trayPopoverURL(ep bridge.Endpoint) string {
	return ep.URL + "/tray.html#key=" + ep.Key
}

func installTrayPopover(
	app *application.App,
	tray *application.SystemTray,
	ep bridge.Endpoint,
	dir string,
	appearance *windowAppearanceController,
	openMain func(),
	nav *windowNavController,
	fallbackMenu func(),
) *trayPopoverController {
	initialURL := trayPopoverURL(ep)
	win := app.Window.NewWithOptions(platformTrayPopoverOptions(application.WebviewWindowOptions{
		Title:                "KimiWork + 托盘概览",
		Width:                trayPopoverWidth,
		Height:               trayPopoverHeight,
		URL:                  initialURL,
		AllowSimpleEventEmit: true,
	}))
	if win == nil {
		return nil
	}
	p := &trayPopoverController{
		app:          app,
		tray:         tray,
		window:       win,
		client:       accountTrayClient{dir: dir, client: &http.Client{Timeout: trayHTTPTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}},
		openMain:     openMain,
		nav:          nav,
		fallbackMenu: fallbackMenu,
		currentURL:   initialURL,
	}
	p.currentH.Store(trayPopoverHeight)
	if appearance != nil {
		appearance.addWindow(win)
	}

	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		p.hide()
		e.Cancel()
	})
	win.OnWindowEvent(events.Common.WindowLostFocus, func(*application.WindowEvent) {
		p.hide()
	})
	win.OnWindowEvent(events.Mac.WebViewWebContentProcessDidTerminate, func(*application.WindowEvent) {
		p.failed.Store(true)
		p.hide()
	})

	tray.AttachWindow(win).WindowOffset(trayPopoverOffset).WindowDebounce(250 * time.Millisecond)
	tray.OnClick(p.toggle)
	tray.OnRightClick(p.toggle)

	openView := func(target string) {
		p.hide()
		if p.openMain != nil {
			p.openMain()
		}
		if target != "" && p.nav != nil {
			application.InvokeAsync(func() { p.nav.RequestNavigate(target) })
		}
	}
	app.Event.On("kwp:tray:hide", func(*application.CustomEvent) { p.hide() })
	app.Event.On("kwp:tray:open-main", func(*application.CustomEvent) { openView("") })
	app.Event.On("kwp:tray:open-usage", func(*application.CustomEvent) { openView("usage") })
	app.Event.On("kwp:tray:open-conversations", func(*application.CustomEvent) { openView("conversations") })
	app.Event.On("kwp:tray:open-enhancements", func(*application.CustomEvent) { openView("enhancements") })
	app.Event.On("kwp:tray:open-accounts", func(*application.CustomEvent) { openView("accounts") })
	app.Event.On("kwp:tray:open-updates", func(*application.CustomEvent) { openView("updates") })
	app.Event.On("kwp:tray:open-kimi", func(*application.CustomEvent) {
		p.hide()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), trayOpenWorkTimeout)
			defer cancel()
			if err := p.client.openWork(ctx); err != nil {
				application.InvokeAsync(func() {
					app.Dialog.Error().SetTitle("无法打开 Kimi").SetMessage(trayOpenWorkFailureMessage(err)).Show()
				})
			}
		}()
	})
	app.Event.On("kwp:tray:quit", func(*application.CustomEvent) {
		p.hide()
		app.Quit()
	})
	for h := trayPopoverMinH; h <= trayPopoverMaxH; h += trayPopoverStepH {
		targetH := h
		app.Event.On(fmt.Sprintf("kwp:tray:size:%d", targetH), func(*application.CustomEvent) {
			p.resize(targetH)
		})
	}
	return p
}

func (p *trayPopoverController) resize(height int) {
	if p == nil || p.window == nil {
		return
	}
	if height < trayPopoverMinH {
		height = trayPopoverMinH
	}
	if height > trayPopoverMaxH {
		height = trayPopoverMaxH
	}
	if int(p.currentH.Load()) == height {
		return
	}
	p.currentH.Store(int32(height))
	application.InvokeAsync(func() {
		p.window.SetSize(trayPopoverWidth, height)
		if p.window.IsVisible() && p.tray != nil {
			_ = p.tray.PositionWindow(p.window, trayPopoverOffset)
		}
	})
}

func (p *trayPopoverController) hide() {
	if p == nil || p.window == nil {
		return
	}
	application.InvokeAsync(func() {
		if p.window.IsVisible() {
			p.lastHiddenMS.Store(time.Now().UnixMilli())
			p.window.Hide()
		}
	})
}

func (p *trayPopoverController) toggle() {
	if p == nil || p.window == nil || p.failed.Load() {
		if p != nil && p.fallbackMenu != nil {
			p.fallbackMenu()
		}
		return
	}
	application.InvokeAsync(func() {
		if p.window.IsVisible() {
			p.lastHiddenMS.Store(time.Now().UnixMilli())
			p.window.Hide()
			return
		}
		// Prevent blur-then-click bounce when clicking the tray icon while popover was open.
		if time.Now().UnixMilli()-p.lastHiddenMS.Load() < trayBlurDebounceMS {
			return
		}
		_ = p.tray.PositionWindow(p.window, trayPopoverOffset)
		p.window.Show()
		p.window.Focus()
		p.window.ExecJS(`if (window.__kwpTraySyncTheme) window.__kwpTraySyncTheme(); if (window.__kwpTrayRefresh) window.__kwpTrayRefresh();`)
	})
}

func (p *trayPopoverController) setEndpoint(next bridge.Endpoint) {
	if p == nil || p.window == nil {
		return
	}
	target := trayPopoverURL(next)
	p.mu.Lock()
	if target == p.currentURL {
		p.mu.Unlock()
		return
	}
	p.currentURL = target
	p.mu.Unlock()
	p.failed.Store(false)
	application.InvokeAsync(func() {
		p.window.SetURL(target)
	})
}
