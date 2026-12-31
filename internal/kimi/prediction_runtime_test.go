package kimi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPredictionWorkRuntime(t *testing.T) {
	archive := os.Getenv("KWP_TEST_WORK_ASAR")
	if archive == "" {
		t.Skip("set KWP_TEST_WORK_ASAR to the audited Work installation")
	}
	candidates := ExecutableCandidates(archive, runtime.GOOS)
	if len(candidates) == 0 {
		t.Fatal("unsupported Work installation")
	}
	install := Installation{Archive: archive, Application: candidates[0], Platform: runtime.GOOS, Version: InstalledVersion(archive)}
	t.Run("normalized effort", func(t *testing.T) { testPredictionWorkTurn(t, install, "on", false, false) })
	t.Run("late UI metadata", func(t *testing.T) { testPredictionWorkTurn(t, install, "high", true, false) })
	t.Run("undo and continue", func(t *testing.T) { testPredictionWorkTurn(t, install, "low", false, true) })
}

func testPredictionWorkTurn(t *testing.T, install Installation, effort string, lateUI, undo bool) {
	t.Helper()
	store, _, _ := conversationFixture(t)
	profile := t.TempDir()
	conversationTestWrite(t, filepath.Join(profile, storageFileName), fmt.Sprintf(`{"version":1,"shareDir":%q}`, filepath.Dir(store.home)))
	state := t.TempDir()
	model := "kimi-k3-kwp-" + strings.Repeat("b", 64)
	alias := "byok-kth-kimi/" + model
	const suggestion = "用第二个标题写一段开场白。"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if undo && (strings.Contains(string(body), "已撤回") || !strings.Contains(string(body), "保留开头") || !strings.Contains(string(body), "撤销后追问")) {
			t.Error("prediction request did not follow the active branch")
		}
		if !strings.Contains(string(body), `"response_format"`) || !strings.Contains(string(body), `"tools"`) {
			t.Error("missing native prediction request fields")
		}
		if requests.Add(1) != 1 || err != nil || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer prediction-fixture" || !strings.Contains(string(body), "next_prompt_prediction") || !strings.Contains(string(body), "河畔星光") || !strings.Contains(string(body), "露营活动") || !strings.Contains(string(body), model) {
			t.Error("unexpected prediction request")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"id":"fixture","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"{\"show\":\"yes\",\"message\":\"%s\"}"},"finish_reason":null}]}`+"\n\n", model, suggestion)
		fmt.Fprintf(w, `data: {"id":"fixture","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`+"\n\ndata: [DONE]\n\n", model)
	}))
	defer server.Close()
	base := server.URL + "/v1"
	conversationTestWrite(t, filepath.Join(store.home, NativeWorkConfig), fmt.Sprintf(`{"credentials":{"kimiWeb":{"userId":"test-account"},"local":{"apiKey":"prediction-fixture"}},"model":{"current":"k3d1-agent","providers":{"byok-kth-kimi":{"type":"kimi","baseUrl":%q,"credential":"local"}},"models":{%q:{"provider":"byok-kth-kimi","model":%q}}}}`, base, alias, model))
	session := filepath.Join(store.home, "runtime", "kimi-code", "home", "sessions", "wd_fixture", "conv-fixture")
	wire := filepath.Join(session, "agents", "main", "wire.jsonl")
	if err := os.MkdirAll(filepath.Dir(wire), 0700); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, store.home, fmt.Sprintf(`[providers.byok-kth-kimi]
type = "kimi"
base_url = %q
api_key = "prediction-fixture"
[providers.byok-kth-kimi.custom_headers]
R-Timezone = "Asia/Shanghai"
[models.%q]
provider = "byok-kth-kimi"
model = %q
max_context_size = 262144
capabilities = ["tool_use", "thinking", "image_in"]
support_efforts = ["low", "medium", "high"]
default_effort = "high"
`, base, alias, model))
	conversationTestSQL(t, store, fmt.Sprintf(`
		db.exec('ALTER TABLE conversations ADD COLUMN kernel_session_id TEXT; ALTER TABLE conversations ADD COLUMN kernel_session_dir TEXT');
		db.prepare("UPDATE conversations SET kernel_session_id='conv-fixture', kernel_session_dir=?, kernel_records_path=?, extra_json=? WHERE conversation_key='second'").run(%q, %q, JSON.stringify({runtimePreferences:{modelAlias:%q}}));`, session, wire, alias))
	var history strings.Builder
	fmt.Fprintf(&history, `{"type":"profile.bind","agentId":"main","modelAlias":%q}`+"\n", alias)
	for turn := 0; turn <= 6; turn++ {
		question := "给我两个标题"
		if undo {
			switch turn {
			case 0:
				question = "保留开头"
			case 3:
				question = "已撤回"
			case 4:
				n := strings.Count(history.String(), "\n")
				fmt.Fprintf(&history, `{"type":"agent.switched","agentId":"main","branch":"b1","reason":"undo","base":{"branch":"main","line":%d},"turns":1,"legacyUndoLine":%d}
{"type":"context.undo","agentId":"main","count":1}
{"type":"context.undone","agentId":"main","turns":1,"fromTurnId":3}
`, n-14, n+2)
				question = "撤销后追问"
			}
		}
		fmt.Fprintf(&history, `{"type":"config.update","agentId":"main","thinkingEffort":%[5]q}
{"type":"turn.prompt","agentId":"main","turnId":%[1]d,"promptId":"p%[1]d","origin":{"kind":"user"},"input":[{"type":"text","text":%[6]q}]}
{"type":"context.append_message","agentId":"main","message":{"role":"user","content":[{"type":"text","text":%[6]q}]}}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"step.begin","uuid":"a%[1]d","turnId":"%[1]d","step":1}}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"tool.call","stepUuid":"a%[1]d","toolCallId":"call%[1]d","name":"Read","args":{"path":"fixture"},"callIndex":0}}
{"type":"interaction.request","agentId":"main"}
{"type":"interaction.resolved","agentId":"main"}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"tool.result","stepUuid":"a%[1]d","toolCallId":"call%[1]d","result":{"output":[{"type":"text","text":"露营活动"}],"isError":false}},"padding":%[2]q}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"step.end","uuid":"a%[1]d","finishReason":"tool_calls"}}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"step.begin","uuid":"b%[1]d","turnId":"%[1]d","step":2}}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"content.part","stepUuid":"b%[1]d","part":{"type":"text","text":"落日松林，河畔星光。选哪个？"}}}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"step.end","uuid":"b%[1]d","finishReason":"end_turn"}}
{"type":"usage.record","agentId":"main","usageScope":"turn","model":%[3]q}
{"type":"turn.ended","agentId":"main","turnId":%[1]d,"reason":"completed","time":%[4]d}
{"type":"prompt.completed","agentId":"main","reason":"completed","promptId":"p%[1]d","finishedAt":%[7]q}
`, turn, strings.Repeat("大", 122000), alias, time.Now().UnixMilli(), effort, question, time.Now().UTC().Format(time.RFC3339Nano))
	}
	conversationTestWrite(t, wire, history.String())
	c, err := NewController(ControllerSettings{UserDataDir: profile, StateDir: state, ProfileMode: ProfileModeOfficial, PromptPrediction: true, Installation: install})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("KIMI_SHELL_PATH", "")
		t.Setenv("LOCALAPPDATA", t.TempDir())
		rt, ok := resolvePredictionRuntime(install)
		if !ok || !rt.node.electron || !equalPath(rt.node.path, install.Application) {
			t.Fatal("expected Work's Electron executable as the only runtime")
		}
		// The hosted runner has Git in Program Files even with PATH cleared.
		// Restrict the kernel's file probe in this test child to our Work Bash.
		worker := predictionWorker
		t.Cleanup(func() { predictionWorker = worker })
		predictionWorker = `{
		  const fsp = require('node:fs/promises'), access = fsp.access;
		  fsp.access = async (file, ...args) => {
		    if (/[/\\]bash\.exe$/i.test(String(file)) && file !== process.env.KIMI_SHELL_PATH) throw Error('unavailable');
		    return access(file, ...args);
		  };
		  require('node:module').syncBuiltinESMExports();
		}` + "\n" + worker
		if undo {
			testWorkBash(t, install, profile)
			kernel, err := preparePredictionKernel(state, install)
			if err != nil {
				t.Fatal(err)
			}
			rt.kernel = kernel
			route, err := readPredictionRoute(store.home, "", alias)
			if err != nil {
				t.Fatal(err)
			}
			_, err = runPrediction(t.Context(), state, rt, route, predictionFrame{Thinking: effort}, func() bool { return false })
			if err != predictionFailure("shell_missing") || requests.Load() != 0 {
				t.Fatalf("missing-shell control did not reproduce the pre-request failure: %#v", err)
			}
			t.Log("without Work Bash: shell_missing, requests=0")
		}
		t.Log("using Kimi.exe without system Node or Git on PATH")
	}
	if reason := c.PredictionUnavailableReason(); reason != "" {
		t.Fatal(reason)
	}
	if lateUI {
		c.SetPredictionConsent(func() bool {
			history.WriteString(`{"type":"daimon.conversation.inlineUi.versions","turnId":"6"}` + "\n")
			conversationTestWrite(t, wire, history.String())
			return true
		})
	}
	got, err := c.predictPrompt(t.Context(), "second", "conv-fixture", alias)
	if err != nil || got != suggestion || requests.Load() != 1 {
		t.Fatalf("prediction failed: requests=%d, suggestion=%q, err=%v", requests.Load(), got, err)
	}
	if _, err := c.predictPrompt(t.Context(), "second", "conv-fixture", alias); err == nil || requests.Load() != 1 {
		t.Fatal("duplicate prediction accepted")
	}
	if paths, _ := filepath.Glob(filepath.Join(state, ".prediction-*")); len(paths) != 0 {
		t.Fatal("prediction home retained")
	}
}
