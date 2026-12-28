package launcher

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/platform"
)

type testDesktop struct {
	realWindowsShortcutBackend
	dir string
}

func (d testDesktop) DesktopDir() (string, error) { return d.dir, nil }
func (testDesktop) NotifyShell()                  {}

func TestWindowsShortcutShellLaunch(t *testing.T) {
	root := t.TempDir()
	backend := testDesktop{dir: filepath.Join(root, "测试 Desktop")}
	state := filepath.Join(root, "用户数据 + state")
	app := filepath.Join(root, "Kimi Work+", "KimiWorkPlus.exe")
	official := filepath.Join(root, "Kimi.exe")
	link := filepath.Join(backend.dir, "Kimi.lnk")
	for _, dir := range []string{backend.dir, state, filepath.Dir(app)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(official, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	oldScript := `$ErrorActionPreference = 'Stop'; (New-Object -ComObject WScript.Shell).CreateShortcut(` + platform.PowerShellLiteral(filepath.Join(root, "Kimi.lnk.tmp")) + `)`
	if err := platform.WindowsPowerShellCommand(oldScript).Run(); err == nil {
		t.Fatal("WScript unexpectedly accepted the old .tmp extension")
	}
	if err := backend.WriteShortcut(link, official, "", root, official+",0", "Kimi"); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(link)
	if err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-o", app, "github.com/wssz527/kimiwork-plus/cmd/desktop")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build desktop: %v %s", err, out)
	}
	for range 2 {
		if st, err := enableWindowsShortcutCore(state, app, backend); err != nil || !st.Enabled || !st.CanRestore || st.CanEnable {
			t.Fatalf("enable: %+v %v", st, err)
		}
	}
	key := strings.Repeat("a", 64)
	var opens atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/api/health" {
			fmt.Fprint(w, `{"version":"1.0.0","buildId":"development","pid":1}`)
			return
		}
		var action struct{ Action string }
		if r.Method != "POST" || r.URL.Path != "/api/actions" || json.NewDecoder(r.Body).Decode(&action) != nil || action.Action != "open-work" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		opens.Add(1)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()
	endpoint := fmt.Sprintf(`{"url":%q,"key":%q,"version":"1.0.0","buildId":"development","pid":1}`, server.URL, key)
	if err := os.WriteFile(filepath.Join(state, "desktop-endpoint.json"), []byte(endpoint), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIMI_WORK_PLUS_STATE_DIR", filepath.Join(root, "unused default"))
	q := platform.PowerShellLiteral
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
		$file = %s
		$folder = (New-Object -ComObject Shell.Application).NameSpace([IO.Path]::GetDirectoryName($file))
		$s = $folder.ParseName('Kimi.lnk').GetLink
		if ($s.Path -ne %s) { throw "Unexpected target $($s.Path)" }
		if ($s.WorkingDirectory -ne %s) { throw "Unexpected directory $($s.WorkingDirectory)" }
		if ($s.Arguments -cne %s) { throw "Unexpected arguments $($s.Arguments)" }
		$icon = ''; $index = $s.GetIconLocation([ref]$icon)
		if ("$icon,$index" -ne %s) { throw "Unexpected icon $icon,$index" }
		$p = Start-Process -FilePath $file -PassThru
		if (!$p.WaitForExit(15000) -or $p.ExitCode -ne 0) { throw 'Desktop launch failed' }`,
		q(link), q(app), q(filepath.Dir(app)), q(`--launch-kimi --state-dir "`+state+`"`), q(official+",0"))
	if out, err := platform.WindowsPowerShellCommand(script).CombinedOutput(); err != nil || opens.Load() != 1 {
		t.Fatalf(".lnk launch: %v %s, open-work calls: %d", err, out, opens.Load())
	}
	if st, err := restoreWindowsShortcutCore(state, app, backend, true); err != nil || !st.OptedOut {
		t.Fatalf("restore: %+v %v", st, err)
	}
	if data, err := os.ReadFile(link); err != nil || !bytes.Equal(data, original) {
		t.Fatal("original shortcut was not restored verbatim")
	}
}
