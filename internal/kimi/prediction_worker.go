package kimi

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

//go:embed prediction_worker.cjs
var predictionWorker string

func predictionEnv(dir string, rt predictionRuntime) []string {
	env := []string{"DO_NOT_TRACK=1", "KIMI_CODE_EXPERIMENTAL_PROMPT_PREDICTION=1"}
	for _, name := range []string{"HOME", "CFFIXED_USER_HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TMPDIR", "TEMP", "TMP", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "KIMI_HOME", "KIMI_CODE_HOME", "KIMI_SHARE_DIR"} {
		env = append(env, name+"="+dir)
	}
	if runtime.GOOS == "windows" {
		system := os.Getenv("SystemRoot")
		env = append(env, "SystemRoot="+system, "WINDIR="+system, "ComSpec="+filepath.Join(system, "System32", "cmd.exe"), "PATH="+filepath.Join(system, "System32"))
		if shell := predictionWindowsShell(rt.profile, rt.home, rt.resources, dir); shell != "" {
			env = append(env, "KIMI_SHELL_PATH="+shell)
		}
	} else {
		env = append(env, "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	}
	return rt.node.environment(env)
}

func runPrediction(ctx context.Context, stateDir string, rt predictionRuntime, route predictionRoute, frame predictionFrame, current func() bool) (string, error) {
	if !filepath.IsAbs(stateDir) || ctx.Err() != nil {
		return "", errPredictionUnavailable
	}
	dir, err := os.MkdirTemp(stateDir, ".prediction-"+strconv.Itoa(os.Getpid())+"-")
	if err != nil {
		return "", errPredictionUnavailable
	}
	marker := filepath.Join(dir, ".kwp-prediction-owner")
	if os.WriteFile(marker, []byte("1"), 0o600) != nil {
		_ = os.RemoveAll(dir)
		return "", errPredictionUnavailable
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, rt.node.path, "-e", predictionWorker)
	hideBackgroundCommand(cmd)
	cmd.Dir = dir
	cmd.Env = predictionEnv(dir, rt)
	// stdin is a private, cross-platform control pipe. EOF cancels the
	// native request first. Kill only if the child fails to close promptly.
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", errPredictionUnavailable
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", errPredictionUnavailable
	}
	defer out.Close()
	cmd.Cancel = in.Close
	cmd.WaitDelay = time.Second
	if cmd.Start() != nil {
		log.Print("prediction: worker failed stage=launch")
		return "", predictionFailure("runtime_error")
	}
	input := struct {
		predictionRoute
		predictionFrame
		Kernel  string `json:"kernel"`
		Version string `json:"version"`
	}{route, frame, rt.kernel, firstNonEmpty(rt.version, "1.0.0")}
	lines := bufio.NewScanner(io.LimitReader(out, 32<<10))
	var answer string
	stage := "handshake"
	ok := json.NewEncoder(in).Encode(input) == nil && lines.Scan() && lines.Text() == "ready"
	if ok {
		stage = "recheck"
		ok = current()
	}
	if ok {
		stage = "response"
		_, err = io.WriteString(in, "start\n")
		ok = err == nil && lines.Scan() && json.Unmarshal(lines.Bytes(), &answer) == nil
	}
	_ = in.Close()
	if cmd.Wait() != nil || !ok || ctx.Err() != nil {
		if ctx.Err() == nil {
			switch lines.Text() {
			case "input", "import", "client", "create", "shell_missing", "bind", "replay", "resume", "status", "service", "predict":
				stage = lines.Text()
			}
			log.Printf("prediction: worker failed stage=%s exit=%d", stage, cmd.ProcessState.ExitCode())
			switch stage {
			case "replay", "resume":
				return "", predictionFailure("replay_error")
			case "shell_missing":
				return "", predictionFailure("shell_missing")
			case "bind", "status":
				return "", predictionFailure("model_error")
			case "recheck":
				return "", predictionFailure("cancelled")
			case "input", "import", "client", "create", "service", "handshake":
				return "", predictionFailure("runtime_error")
			}
		}
		return "", errPredictionUnavailable
	}
	return answer, nil
}

func CleanupPredictionHomes(stateDir string) {
	if stateDir == "" || !filepath.IsAbs(stateDir) {
		return
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 && strings.HasPrefix(name, ".prediction-") {
			rest := strings.TrimPrefix(name, ".prediction-")
			parts := strings.SplitN(rest, "-", 2)
			if len(parts) != 2 {
				continue
			}
			pid, err := strconv.Atoi(parts[0])
			if err != nil || processAlive(pid) {
				continue
			}
			dir := filepath.Join(stateDir, name)
			info, err := os.Lstat(filepath.Join(dir, ".kwp-prediction-owner"))
			if err == nil && info.Mode().IsRegular() {
				_ = os.RemoveAll(dir)
			}
		}
	}
}
