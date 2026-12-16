//go:build !darwin && !windows

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func platformAppIcon() []byte {
	return nil
}

func configurePlatformTray(tray *application.SystemTray) {
	tray.SetLabel("K+")
}

func platformWindowOptions(opts application.WebviewWindowOptions) application.WebviewWindowOptions {
	opts.BackgroundColour = themeLightBG
	return opts
}

func platformTrayPopoverOptions(opts application.WebviewWindowOptions) application.WebviewWindowOptions {
	opts.Frameless = true
	opts.AlwaysOnTop = true
	opts.DisableResize = true
	opts.Hidden = true
	opts.BackgroundColour = themeLightBG
	return opts
}

func applyPlatformWindowTheme(window *application.WebviewWindow, mode, skin string) {
	if window == nil {
		return
	}
	window.SetBackgroundColour(windowBackgroundFor(mode == themeModeDark, skin))
}

func attachPlatformWindowHooks(_ *application.App, _ *application.WebviewWindow, _ *windowAppearanceController, _ func()) {}
