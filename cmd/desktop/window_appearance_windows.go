//go:build windows

package main

import (
	"sync/atomic"
	"syscall"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"github.com/wssz527/kimiwork-plus/assets/icon"
)

const (
	winKimiLightTitleBarBGR    uint32 = 0x00ffffff
	winKimiLightTitleTxtBGR    uint32 = 0x001a1a1a
	winKimiDarkTitleBarBGR     uint32 = 0x00121212
	winKimiDarkTitleTxtBGR     uint32 = 0x00f0f0f0
	winClassicLightTitleBarBGR uint32 = 0x00e8f0f5
	winClassicLightTitleTxtBGR uint32 = 0x00181b1d
	winClassicDarkTitleBarBGR  uint32 = 0x00121517
	winClassicDarkTitleTxtBGR  uint32 = 0x00e5eff5

	winImageIcon = 1
	winLRShared  = 0x00008000
)

var (
	desktopUser32DLL = syscall.NewLazyDLL("user32.dll")
	procLoadImageW   = desktopUser32DLL.NewProc("LoadImageW")
	appliedIconHWND  atomic.Uintptr
)

func platformAppIcon() []byte {
	return icon.WindowsICO
}

func configurePlatformTray(tray *application.SystemTray) {
	tray.SetIcon(icon.WindowsICO)
}

func loadWindowIcon(cx, cy int) w32.HICON {
	h, _, _ := procLoadImageW.Call(
		uintptr(w32.GetModuleHandle("")),
		uintptr(icon.AppIconResourceID),
		winImageIcon,
		uintptr(cx),
		uintptr(cy),
		winLRShared,
	)
	return w32.HICON(h)
}

func applyPlatformWindowIcon(hwnd uintptr) {
	if hwnd == 0 || appliedIconHWND.Swap(hwnd) == hwnd {
		return
	}
	small := loadWindowIcon(w32.GetSystemMetrics(w32.SM_CXSMICON), w32.GetSystemMetrics(w32.SM_CYSMICON))
	if small == 0 {
		small, _ = w32.CreateSmallHIconFromImage(icon.WindowsICO)
	}
	if small != 0 {
		w32.SendMessage(w32.HWND(hwnd), w32.WM_SETICON, w32.ICON_SMALL, uintptr(small))
	}
	big := loadWindowIcon(w32.GetSystemMetrics(w32.SM_CXICON), w32.GetSystemMetrics(w32.SM_CYICON))
	if big == 0 {
		big, _ = w32.CreateLargeHIconFromImage(icon.WindowsICO)
	}
	if big != 0 {
		w32.SendMessage(w32.HWND(hwnd), w32.WM_SETICON, w32.ICON_BIG, uintptr(big))
	}
}

func platformWindowOptions(opts application.WebviewWindowOptions) application.WebviewWindowOptions {
	opts.Frameless = true
	opts.BackgroundColour = initialWindowBackground(w32.IsCurrentlyDarkMode())
	opts.Windows = application.WindowsWindow{
		Theme: application.SystemDefault,
	}
	return opts
}

func platformTrayPopoverOptions(opts application.WebviewWindowOptions) application.WebviewWindowOptions {
	opts.Frameless = true
	opts.AlwaysOnTop = true
	opts.DisableResize = true
	opts.Hidden = true
	opts.BackgroundColour = initialWindowBackground(w32.IsCurrentlyDarkMode())
	opts.Windows = application.WindowsWindow{
		Theme:                             application.SystemDefault,
		HiddenOnTaskbar:                   true,
		DisableFramelessWindowDecorations: false,
		DisableMenu:                       true,
	}
	return opts
}

func applyPlatformWindowTheme(window *application.WebviewWindow, mode, skin string) {
	if window == nil {
		return
	}
	// Wails creates the Chromium object before assigning the native handle.
	hwnd := uintptr(window.NativeWindow())
	if hwnd == 0 {
		return
	}
	dark := false
	switch mode {
	case themeModeDark:
		dark = true
	case themeModeLight:
		dark = false
	default:
		dark = w32.IsCurrentlyDarkMode()
	}
	window.SetBackgroundColour(windowBackgroundFor(dark, skin))
	applyPlatformWindowIcon(hwnd)
	if !w32.SupportsThemes() {
		return
	}
	w32.SetTheme(hwnd, dark)
	if w32.SupportsCustomThemes() {
		switch {
		case skin == skinModeClassic && dark:
			w32.SetTitleBarColour(hwnd, winClassicDarkTitleBarBGR)
			w32.SetTitleTextColour(hwnd, winClassicDarkTitleTxtBGR)
		case skin == skinModeClassic:
			w32.SetTitleBarColour(hwnd, winClassicLightTitleBarBGR)
			w32.SetTitleTextColour(hwnd, winClassicLightTitleTxtBGR)
		case dark:
			w32.SetTitleBarColour(hwnd, winKimiDarkTitleBarBGR)
			w32.SetTitleTextColour(hwnd, winKimiDarkTitleTxtBGR)
		default:
			w32.SetTitleBarColour(hwnd, winKimiLightTitleBarBGR)
			w32.SetTitleTextColour(hwnd, winKimiLightTitleTxtBGR)
		}
	}
}

func attachPlatformWindowHooks(app *application.App, window *application.WebviewWindow, ctrl *windowAppearanceController, onNavigationComplete func()) {
	app.Event.OnApplicationEvent(events.Windows.SystemThemeChanged, func(*application.ApplicationEvent) {
		ctrl.onSystemThemeChanged()
	})
	syncMaximized := func(maximized bool) {
		if maximized {
			window.ExecJS(`document.documentElement.dataset.maximized = "true";`)
		} else {
			window.ExecJS(`document.documentElement.dataset.maximized = "false";`)
		}
	}
	window.OnWindowEvent(events.Common.WindowMaximise, func(*application.WindowEvent) {
		syncMaximized(true)
	})
	window.OnWindowEvent(events.Common.WindowUnMaximise, func(*application.WindowEvent) {
		syncMaximized(false)
	})
	window.OnWindowEvent(events.Common.WindowRestore, func(*application.WindowEvent) {
		syncMaximized(window.IsMaximised())
	})
	window.OnWindowEvent(events.Windows.WebViewNavigationCompleted, func(*application.WindowEvent) {
		ctrl.apply()
		if window.IsMaximised() {
			window.ExecJS(`document.documentElement.dataset.platform = "windows"; document.documentElement.dataset.maximized = "true"; if (window.__kwpSyncTheme) window.__kwpSyncTheme();`)
		} else {
			window.ExecJS(`document.documentElement.dataset.platform = "windows"; document.documentElement.dataset.maximized = "false"; if (window.__kwpSyncTheme) window.__kwpSyncTheme();`)
		}
		if onNavigationComplete != nil {
			onNavigationComplete()
		}
	})
}
