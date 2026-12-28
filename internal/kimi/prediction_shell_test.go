package kimi

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestPredictionWindowsShell(t *testing.T) {
	root := t.TempDir()
	file := func(rel string) string {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		conversationTestWrite(t, path, "fixture")
		return path
	}
	t.Setenv("KIMI_SHELL_PATH", file("System32/bash.exe"))
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("PATH", filepath.Join(root, "System32"))
	check := func(want string) {
		t.Helper()
		if got := predictionWindowsShell(root, root, root, t.TempDir()); got != want {
			t.Fatalf("unexpected shell: got %q want %q", got, want)
		}
	}
	file("daimon-bundle/runtime/git/usr/bin/bash.exe")
	file("daimon-bundle/runtime/git/usr/bin/msys-2.0.dll")
	check("")
	portable := file("Portable Git/bin/bash.exe")
	cmd := filepath.Dir(file("Portable Git/cmd/git.exe"))
	t.Setenv("PATH", cmd)
	check(portable)
	local := file("Programs/Git/usr/bin/bash.exe")
	check(local)
	t.Setenv("KIMI_SHELL_PATH", portable)
	check(portable)
	if runtime.GOOS == "windows" {
		dir := t.TempDir()
		t.Setenv("NODE_OPTIONS", "--bad-flag")
		env := predictionEnv(dir, predictionRuntime{})
		for _, expected := range []string{"KIMI_SHELL_PATH=" + portable, "LOCALAPPDATA=" + dir, "PATH=" + filepath.Join(os.Getenv("SystemRoot"), "System32")} {
			if !slices.Contains(env, expected) {
				t.Fatal("worker lost its isolated environment or selected shell")
			}
		}
		if slices.Contains(env, "NODE_OPTIONS=--bad-flag") || slices.Contains(env, "PATH="+cmd) {
			t.Fatal("worker inherited parent environment")
		}
	}
}

func testWorkBash(t *testing.T, install Installation, profile string) {
	t.Helper()
	dir := t.TempDir()
	rt := predictionRuntime{resources: filepath.Join(filepath.Dir(install.Archive), "resources"), profile: profile}
	env := predictionEnv(dir, rt)
	bin := filepath.Join(dir, "git", "usr", "bin")
	bash := predictionBundledBash(bin)
	if bash == "" || !slices.Contains(env, "KIMI_SHELL_PATH="+bash) {
		t.Fatal("no verified Work shell in the isolated environment")
	}
	cmd := exec.CommandContext(t.Context(), bash, "--noprofile", "--norc", "-c", "printf work-bash")
	cmd.Dir, cmd.Env = dir, env
	if out, err := cmd.Output(); err != nil || string(out) != "work-bash" {
		t.Fatalf("Work shell failed its isolated startup check: %v", err)
	}
	target := filepath.Join(profile, "daimon-bundle", "runtime", "git")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "git"), target); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(predictionEnv(dir, rt), "KIMI_SHELL_PATH="+filepath.Join(target, "usr", "bin", "bash.exe")) {
		t.Fatal("did not reuse Work's verified installed shell")
	}
	t.Log("verified Work Git Bash from both package and profile without Git on PATH")
}
