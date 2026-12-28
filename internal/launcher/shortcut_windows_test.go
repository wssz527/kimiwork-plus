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

func TestMain(m *testing.M) {
	if fixture := os.Getenv("KWP_SHORTCUT_TEST_FIXTURE"); fixture != "" {
		switch filepath.Base(os.Args[0]) {
		case "gateway-daemon.exe":
			if len(os.Args) != 5 || os.Args[1] != "--state-dir" || os.Args[2] != fixture || os.Args[3] != "--port" || os.Args[4] != "" {
				os.Exit(2)
			}
			if err := os.Rename(filepath.Join(fixture, "fixture.json"), filepath.Join(fixture, "desktop-endpoint.json")); err != nil {
				os.Exit(3)
			}
			os.Exit(0)
		case "Kimi.exe":
			if err := os.WriteFile(filepath.Join(fixture, "official-opened"), nil, 0600); err != nil {
				os.Exit(4)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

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
	t.Setenv("KWP_SHORTCUT_TEST_FIXTURE", state)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stub, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{official, filepath.Join(filepath.Dir(app), "gateway-daemon.exe")} {
		if err := os.WriteFile(path, stub, 0700); err != nil {
			t.Fatal(err)
		}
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
	if err := os.WriteFile(filepath.Join(state, "fixture.json"), []byte(endpoint), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIMI_WORK_PLUS_STATE_DIR", filepath.Join(root, "unused default"))
	q := platform.PowerShellLiteral
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
		$file = %s
		$folder = (New-Object -ComObject Shell.Application).NameSpace([IO.Path]::GetDirectoryName($file))
		$s = $folder.ParseName('Kimi.lnk').GetLink
		$icon = ''; $index = $s.GetIconLocation([ref]$icon)
		[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
		@{target=$s.Path; working=$s.WorkingDirectory; arguments=$s.Arguments; icon=$icon; index=$index} | ConvertTo-Json -Compress`, q(link))
	out, err := platform.WindowsPowerShellCommand(script).Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Logf("read shell properties: %s", exit.Stderr)
		}
		t.Fatal(err)
	}
	var props struct {
		Target, Working, Arguments, Icon string
		Index                            int
	}
	if err := json.Unmarshal(out, &props); err != nil || !sameWinPath(props.Target, app) || !sameWinPath(props.Working, filepath.Dir(app)) || props.Arguments != `--launch-kimi --state-dir "`+state+`"` || !sameWinPath(props.Icon, official) || props.Index != 0 {
		t.Fatalf("read shell properties: %v %s", err, out)
	}
	launch := `$ErrorActionPreference = 'Stop'; $p = Start-Process -FilePath ` + q(link) + ` -PassThru; if (!$p.WaitForExit(15000) -or $p.ExitCode -ne 0) { throw 'Desktop launch failed' }`
	for _, mode := range []string{"cold", "warm"} {
		want := opens.Load() + 1
		if out, err := platform.WindowsPowerShellCommand(launch).CombinedOutput(); err != nil || opens.Load() != want {
			t.Fatalf("%s .lnk launch: %v %s, open-work calls: %d", mode, err, out, opens.Load())
		}
		t.Logf("%s launch requested open-work once", mode)
	}
	if _, err := os.Stat(filepath.Join(state, "official-opened")); !os.IsNotExist(err) {
		t.Fatal("managed shortcut unexpectedly invoked the fallback")
	}
	if st, err := restoreWindowsShortcutCore(state, app, backend, true); err != nil || !st.OptedOut {
		t.Fatalf("restore: %+v %v", st, err)
	}
	if data, err := os.ReadFile(link); err != nil || !bytes.Equal(data, original) {
		t.Fatal("original shortcut was not restored verbatim")
	}
	if out, err := platform.WindowsPowerShellCommand(launch).CombinedOutput(); err != nil || opens.Load() != 2 {
		t.Fatalf("restored launch: %v %s, open-work calls: %d", err, out, opens.Load())
	}
	if _, err := os.Stat(filepath.Join(state, "official-opened")); err != nil {
		t.Fatal("restored link did not open the original target")
	}
}
