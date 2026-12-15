package bridge

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

const (
	maxRecentAlerts           = 20
	alertNotifyCooldown       = 10 * time.Second
	maxNotificationsPerWindow = 3
	alertNotifyExecTimeout    = 3 * time.Second
)

type alertStore struct {
	mu           sync.Mutex
	recent       []protocol.GatewayAlert
	lastNotified map[string]time.Time
	now          func() time.Time
	notifyFn     func(title, body string)
}

func newAlertStore() *alertStore {
	return &alertStore{
		lastNotified: map[string]time.Time{},
		now:          time.Now,
		notifyFn:     sendDesktopNotification,
	}
}

func (a *alertStore) Record(alert protocol.GatewayAlert, notifyEnabled bool) {
	if a == nil {
		return
	}
	nowFn := a.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	if alert.At == "" {
		alert.At = now.UTC().Format(time.RFC3339)
	}

	shouldNotify := false
	a.mu.Lock()
	a.recent = append(a.recent, alert)
	if len(a.recent) > maxRecentAlerts {
		a.recent = append([]protocol.GatewayAlert(nil), a.recent[len(a.recent)-maxRecentAlerts:]...)
	}
	if notifyEnabled && !alert.Recovered && strings.TrimSpace(alert.Message) != "" {
		key := alert.Code + "|" + alert.ConnectionID + "|" + alert.Model
		for k, ts := range a.lastNotified {
			if now.Sub(ts) >= alertNotifyCooldown {
				delete(a.lastNotified, k)
			}
		}
		if _, ok := a.lastNotified[key]; !ok && len(a.lastNotified) < maxNotificationsPerWindow {
			a.lastNotified[key] = now
			shouldNotify = true
		}
	}
	fn := a.notifyFn
	a.mu.Unlock()

	if shouldNotify && fn != nil {
		title := strings.TrimSpace(alert.Title)
		if title == "" {
			title = "KimiWork + 网关提醒"
		}
		go fn(title, alert.Message)
	}
}

func (a *alertStore) Recent() []protocol.GatewayAlert {
	if a == nil {
		return []protocol.GatewayAlert{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.recent) == 0 {
		return []protocol.GatewayAlert{}
	}
	out := make([]protocol.GatewayAlert, len(a.recent))
	copy(out, a.recent)
	return out
}

func sanitizeNotifyText(raw string, maxRunes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(raw))
	runes := []rune(cleaned)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return cleaned
}

func sendDesktopNotification(title, body string) {
	if testing.Testing() {
		return
	}
	t := sanitizeNotifyText(title, 80)
	b := sanitizeNotifyText(body, 200)
	if t == "" || b == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), alertNotifyExecTimeout)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		script := `on run argv
display notification (item 2 of argv) with title (item 1 of argv)
end run`
		_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, "--", t, b).Run()
	case "windows":
		// Keep notification lightweight and strictly non-interactive via balloon tip;
		// pass title/body via environment variables to avoid script injection.
		cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command",
			`Add-Type -AssemblyName System.Windows.Forms; $n = New-Object System.Windows.Forms.NotifyIcon; $n.Icon = [System.Drawing.SystemIcons]::Information; $n.Visible = $true; $n.ShowBalloonTip(4000, $env:KWP_NOTIFY_TITLE, $env:KWP_NOTIFY_BODY, [System.Windows.Forms.ToolTipIcon]::Warning); Start-Sleep -Milliseconds 300; $n.Dispose()`)
		cmd.Env = append(cmd.Environ(), "KWP_NOTIFY_TITLE="+t, "KWP_NOTIFY_BODY="+b)
		_ = cmd.Run()
	}
}
