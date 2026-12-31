package kimi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Work's UI metadata uses strings for both time and turnId, unlike kernel
// events. The first live fixture included this between turn.prompt and usage.
const predictionLog = `{"type":"profile.bind","agentId":"main","modelAlias":"provider/m","thinkingEffort":"max"}
{"type":"turn.prompt","agentId":"main","turnId":0,"promptId":"p0","origin":{"kind":"user"}}
{"type":"context.append_message","agentId":"main","message":{"role":"user","content":[{"type":"text","text":"go"}]}}
{"type":"daimon.conversation.inlineUi.versions","time":"2026-12-27T13:21:43.487Z","turnId":"0"}
{"type":"usage.record","agentId":"main","usageScope":"turn","model":"provider/m"}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"content.part"}}
{"type":"turn.ended","agentId":"main","turnId":0,"reason":"completed","time":1000000}
{"type":"prompt.completed","agentId":"main","reason":"completed","promptId":"p0"}
`

func TestPredictionRequiresCurrentCompletedMainTurn(t *testing.T) {
	now := time.UnixMilli(1000001)
	frame, err := predictionHistory([]byte(predictionLog), "provider/m", now)
	if err != nil || frame.Turn != 0 || frame.Thinking != "max" || len(frame.Records) != 5 {
		t.Fatal("valid first turn rejected")
	}
	for _, bad := range []string{
		strings.Replace(predictionLog, "completed", "cancelled", 1),
		strings.Replace(predictionLog, "provider/m", "different", 1),
		strings.Replace(predictionLog, "p0", "p1", 1),
		strings.Replace(predictionLog, `"user"`, `"system"`, 1),
		strings.Replace(predictionLog, `"agentId":"main","turnId"`, `"agentId":"sub","turnId"`, 1),
		strings.Replace(predictionLog, `"time":1000000`, `"time":1`, 1),
		predictionLog + `{"type":"context.undo"}` + "\n",
		predictionLog + `{"type":"usage.record","usageScope":"prediction"}` + "\n",
		predictionLog + `{"type":"turn.prompt","agentId":"main","turnId":1}` + "\n",
		predictionLog + `{"type":"`,
		strings.Repeat(" ", conversationMaxLineBytes+1) + predictionLog,
	} {
		if _, err := predictionHistory([]byte(bad), "provider/m", now); err == nil {
			t.Fatal("accepted stale or incomplete input")
		}
	}
	if _, err := predictionHistory([]byte(predictionLog), "different", now); err == nil {
		t.Fatal("model mismatch")
	}
}

func TestPredictionHistoryUndo(t *testing.T) {
	const edge = `{"type":"agent.switched","agentId":"main","branch":"b1","reason":"undo","base":{"branch":"main","line":1},"turns":1,"legacyUndoLine":10}` + "\n"
	const pair = `{"type":"context.undo","agentId":"main","count":1}
{"type":"context.undone","agentId":"main","turns":1,"fromTurnId":0}
`
	read := func(wire string) (predictionFrame, error) {
		return predictionHistory([]byte(wire), "provider/m", time.UnixMilli(1000001))
	}
	next := strings.NewReplacer(`"turnId":0`, `"turnId":1`, `"p0"`, `"p1"`, `"go"`, `"active"`).Replace(predictionLog)
	for _, undo := range []string{edge + pair, pair} {
		wire := predictionLog + undo + next
		f, err := read(wire)
		if err != nil || f.Turn != 1 || f.prompt != "p1" || len(f.Records) != 5 || !strings.Contains(string(f.Records[1]), "active") {
			t.Fatalf("failed to isolate the surviving turn: records=%d err=%v", len(f.Records), err)
		}
		changed, err := read(strings.Replace(wire, `"go"`, `"changed"`, 1))
		if err != nil || f.digest == changed.digest {
			t.Fatal("source digest lost the original undo history")
		}
	}
	for _, bad := range []string{
		edge, pair[:strings.IndexByte(pair, '\n')+1], pair[strings.IndexByte(pair, '\n')+1:],
		strings.Replace(edge, `"line":1`, `"line":5`, 1) + pair,
		strings.Replace(edge, `"legacyUndoLine":10`, `"legacyUndoLine":8`, 1) + pair,
		strings.Replace(edge, `"branch":"main"`, `"branch":"missing"`, 1) + pair,
		strings.Replace(pair, `"count":1`, `"count":2`, 1),
		strings.Replace(pair, `"fromTurnId":0`, `"fromTurnId":3`, 1),
		strings.Replace(pair, `"main"`, `"sub"`, 1),
		`{"type":"context.clear","agentId":"main"}` + "\n" + pair,
		`{"type":"context.apply_compaction","agentId":"main"}` + "\n" + pair,
		`{"type":"context.future","agentId":"main"}` + "\n",
	} {
		if _, err := read(predictionLog + bad + next); err == nil {
			t.Fatalf("unsafe undo accepted: %s", bad)
		}
	}
	if _, err := read(predictionLog + edge + pair); err == nil {
		t.Fatal("predicted without a newly completed user turn")
	}
}

func TestPredictionHistoryUndoOwnedMessages(t *testing.T) {
	wire := predictionLog + `{"type":"context.append_message","agentId":"main","message":{"role":"user","origin":{"kind":"injection","ownerPromptId":"p1"}}}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"step.begin"}}
{"type":"context.append_message","agentId":"main","message":{"role":"user","id":"p1"}}
{"type":"turn.prompt","agentId":"main","turnId":1,"promptId":"p1","origin":{"kind":"user"}}
{"type":"agent.switched","agentId":"main","branch":"b1","reason":"undo","base":{"branch":"main","line":8},"turns":1,"legacyUndoLine":14}
{"type":"context.undo","agentId":"main","count":1}
{"type":"context.undone","agentId":"main","turns":1,"fromTurnId":1}
` + strings.NewReplacer(`"turnId":0`, `"turnId":2`, `"p0"`, `"p2"`).Replace(predictionLog)
	f, err := predictionHistory([]byte(wire), "provider/m", time.UnixMilli(1000001))
	if err != nil || len(f.Records) != 10 || f.prompt != "p2" {
		t.Fatal("did not remove pre-prompt records owned by a retracted turn")
	}
}

func TestPredictionHistoryUndoRestoresPreferences(t *testing.T) {
	before := strings.Replace(predictionLog, `"max"`, `"high"`, 1)
	next := strings.NewReplacer(`"turnId":0`, `"turnId":3`, `"p0"`, `"p3"`).Replace(before[strings.IndexByte(before, '\n')+1:])
	for _, change := range []string{`"thinkingLevel":"low"`, `"modelAlias":"other/m"`} {
		log := before + `{"type":"turn.prompt","agentId":"main","turnId":1,"promptId":"p1","origin":{"kind":"user"}}
{"type":"context.append_message","agentId":"main","message":{"role":"user"}}
{"type":"config.update","agentId":"main",` + change + `}
{"type":"agent.switched","agentId":"main","branch":"b1","reason":"undo","base":{"branch":"main","line":8},"turns":1,"legacyUndoLine":13}
{"type":"context.undo","agentId":"main","count":1}
{"type":"context.undone","agentId":"main","turns":1,"fromTurnId":1}
` + next
		f, err := predictionHistory([]byte(log), "provider/m", time.UnixMilli(1000001))
		if err != nil || f.Thinking != "high" || f.Turn != 3 {
			t.Errorf("retained a reverted setting: %s, thinking=%s err=%v", change, f.Thinking, err)
		}
	}
}

func TestPredictionHistoryRepeatedUndo(t *testing.T) {
	turn := func(n int) string {
		return strings.NewReplacer(`"turnId":0`, fmt.Sprintf(`"turnId":%d`, n), `"p0"`, fmt.Sprintf(`"p%d"`, n)).Replace(predictionLog)
	}
	undo := func(branch, base, line, id int) string {
		return fmt.Sprintf(`{"type":"agent.switched","agentId":"main","branch":"b%d","reason":"undo","base":{"branch":"main","line":%d},"turns":1,"legacyUndoLine":%d}
{"type":"context.undo","agentId":"main","count":1}
{"type":"context.undone","agentId":"main","turns":1,"fromTurnId":%d}
`, branch, base, line, id)
	}
	wire := turn(0) + turn(1) + turn(2) + undo(1, 17, 26, 2) + undo(2, 9, 29, 1) + turn(3)
	f, err := predictionHistory([]byte(wire), "provider/m", time.UnixMilli(1000001))
	if err != nil || f.Turn != 3 || f.prompt != "p3" || len(f.Records) != 10 || !strings.Contains(string(f.Records[5]), `"p3"`) {
		t.Fatal("failed to return to an earlier branch")
	}
}

func TestPredictionHistoryIgnoresOnlyLateDisplayMetadata(t *testing.T) {
	digest := func(log string) [32]byte {
		t.Helper()
		frame, err := predictionHistory([]byte(log), "provider/m", time.UnixMilli(1000001))
		if err != nil {
			t.Fatal(err)
		}
		return frame.digest
	}
	initial := digest(predictionLog)
	if digest(predictionLog+`{"type":"daimon.conversation.inlineUi.versions","turnId":"0"}`+"\n") != initial {
		t.Fatal("display metadata cancelled a completed turn")
	}
	for _, changed := range []string{
		strings.Replace(predictionLog, `"go"`, `"stop"`, 1),
		predictionLog + `{"type":"config.update","thinkingEffort":"off"}` + "\n",
		predictionLog + `{"type":"daimon.conversation.unknown"}` + "\n",
	} {
		if digest(changed) == initial {
			t.Fatal("missed a change to the source conversation")
		}
	}
}

func TestPredictionReservesOnceEvenWhenEmptyOrCancelled(t *testing.T) {
	var turns predictionAttempts
	var wg sync.WaitGroup
	var n atomic.Int32
	now := time.Now()
	for range 20 {
		wg.Go(func() {
			if turns.reserve("account", "s", "p", now) {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 || !turns.reserve("account", "s", "p2", now) || !turns.reserve("account", "s2", "p", now) {
		t.Fatal("wrong duplicate boundary")
	}
}

func TestPredictionRouteMatchesCurrentWorkOnly(t *testing.T) {
	key := "test-" + "ephemeral-only"
	raw := fmt.Sprintf(`[providers.other]
api_key = "not-selected"
[providers.test]
type = "openai"
base_url = "https://example.invalid/v1"
api_key = %q
[providers.test.custom_headers]
R-Timezone = "Asia/Shanghai"
User-Agent = "Desktop Kimi Work"
X-Msh-Version = "3.2.35"
[models."test/m"]
model = "m"
provider = "test"
max_context_size = 234567
capabilities = ["tool_use", "image_in"]
`, key)
	d := map[string]any{"credentials": map[string]any{"kimiWeb": map[string]any{"userId": "acct"}, "current": map[string]any{"apiKey": key}}, "model": map[string]any{"providers": map[string]any{"test": map[string]any{"type": "openai", "credential": "current", "baseUrl": "https://example.invalid/v1"}}, "models": map[string]any{"test/m": map[string]any{"model": "m", "provider": "test"}}}}
	route, err := predictionModelConfig(raw, d, sha256Hex("acct"), "test/m")
	if err != nil || strings.Contains(route.Config, key) || strings.Contains(route.Config, "not-selected") || !strings.Contains(route.Config, "234567") || !strings.Contains(route.Config, "api_key_env") || !strings.Contains(route.Config, "image_in") {
		t.Fatal("unexpected worker configuration")
	}
	for _, bad := range []string{strings.Replace(raw, key, "mismatch", 1), strings.Replace(raw, "example.invalid", "other.invalid", 1), raw + "api_key = 'unsafe'\n", raw + "[experimental]\nprompt_prediction = false\n", strings.Replace(raw, "R-Timezone", "Authorization", 1), strings.Replace(raw, "R-Timezone", "X-Custom-Token", 1), strings.Replace(raw, `R-Timezone = "Asia/Shanghai"`, `R-Timezone = "bad\nvalue"`, 1)} {
		if _, err := predictionModelConfig(bad, d, "", "test/m"); err == nil {
			t.Fatal("ambiguous route accepted")
		}
	}
	if _, err := predictionModelConfig(raw, d, "other", "test/m"); err == nil {
		t.Fatal("wrong account")
	}
	d["features"] = map[string]any{"promptPrediction": false}
	if _, err := predictionModelConfig(raw, d, "", "test/m"); err == nil {
		t.Fatal("official off must win")
	}
	if _, ok := resolvePredictionRuntime(Installation{Version: "3.2.36"}); ok {
		t.Fatal("unaudited host enabled")
	}
}

func TestPredictionWorkerHandshakeAndCancellation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	kernel := filepath.Join(dir, "fixture.mjs")
	// Stub only the kernel boundary. The real worker remains embedded and
	// receives its sole permission to start over the private control pipe.
	source := `import fs from 'node:fs';
const record=(n)=>fs.writeFileSync(new URL(n,import.meta.url),'ok');
export const appendKernelSessionRecord=()=>{},flushKernelSessionRecords=()=>{};
export function createKernelClient({configPath}) {
 let effort;
 const key=process.env.KWP_PREDICTION_KEY;
 if (!key || fs.readFileSync(configPath,'utf8').includes(key) || process.argv.includes(key)) throw Error();
 if (key==='probe') { Promise.reject(Object.assign(Error('private'), {code:'shell.git_bash_not_found'}));return {modelReady:new Promise(()=>{})} }
 const svc={predict(){record('started');return new Promise(resolve=>{this.finish=resolve})},cancel(){record('cancelled');this.finish(null)}};
 return {createSession:({thinking})=>{if(thinking==='missing')throw Object.assign(Error('private'),{code:'shell.git_bash_not_found'});effort=thinking==='on'?'high':thinking;return {id:'copy'}},closeSession(){},resumeSession:({id})=>{if(effort==='medium') effort='high';return {id}},checkSessionFreshness(){},getStatus:()=>({model:'test',thinkingEffort:effort}),app:{instantiation:{_children:[{debugLabel:'copy',_services:['sessionPromptPredictionService']}]}},requireLiveSession(){return {accessor:{get:()=>svc}}},close(){}};
}`
	if err := os.WriteFile(kernel, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	rt := predictionRuntime{node: conversationNodeCandidate{path: node}, kernel: kernel}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	call := func(effort string, allow bool) {
		_, err := runPrediction(ctx, dir, rt, predictionRoute{Model: "test", Key: "only-" + "fixture"}, predictionFrame{Thinking: effort, Records: []json.RawMessage{}}, func() bool {
			if effort == "medium" {
				t.Error("effort changed during replay")
			}
			return allow
		})
		if effort == "medium" && err != predictionFailure("model_error") || effort == "" && err != predictionFailure("cancelled") || effort == "missing" && err != predictionFailure("shell_missing") {
			t.Errorf("unexpected failure for %q: %#v", effort, err)
		}
	}
	_, err = runPrediction(ctx, dir, rt, predictionRoute{Model: "test", Key: "probe"}, predictionFrame{}, func() bool { return false })
	if err != predictionFailure("shell_missing") {
		t.Fatalf("lost early Git Bash probe failure: %#v", err)
	}
	call("missing", false)
	call("medium", false)
	call("", false)
	if _, err := os.Stat(filepath.Join(dir, "started")); !os.IsNotExist(err) {
		t.Fatal("billed stale request")
	}
	done := make(chan struct{})
	go func() { defer close(done); call("on", true) }()
	for {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			break
		}
		select {
		case <-done:
			t.Fatal("worker never started")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done
	if _, err := os.Stat(filepath.Join(dir, "cancelled")); err != nil {
		t.Fatal("native cancel not invoked")
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, ".prediction-*")); len(matches) > 0 {
		t.Fatal("worker home retained")
	}
}

func TestPredictionAvailabilitySeparateFromConsent(t *testing.T) {
	c, err := NewController(ControllerSettings{StateDir: t.TempDir(), PromptPrediction: false})
	if err != nil {
		t.Fatal(err)
	}
	allowed := false
	c.SetPredictionConsent(func() bool { return allowed })
	if predictionConsentAllows(c) {
		t.Fatal("consent hook must gate prompt requests")
	}
	allowed = true
	if !predictionConsentAllows(c) {
		t.Fatal("enabled preference must allow prompt requests")
	}
	if c.PredictionAvailable() {
		t.Fatal("unknown installation must stay unavailable")
	}
	if reason := c.PredictionUnavailableReason(); reason == "" {
		t.Fatal("unavailable controller must explain reason")
	}
}

func TestPredictionFrameRetryWaitsForDiskFlush(t *testing.T) {
	calls := 0
	_, _, undoErr := readPredictionFrameWithRetry(t.Context(), time.Second, func() (string, predictionFrame, error) {
		calls++
		return "", predictionFrame{}, predictionFailure("undo_error")
	})
	if calls != 1 || undoErr != predictionFailure("undo_error") {
		t.Fatal("retried a contradictory undo record")
	}
	calls = 0
	start := time.Now()
	_, frame, err := readPredictionFrameWithRetry(context.Background(), 2*time.Second, func() (string, predictionFrame, error) {
		calls++
		if calls < 4 {
			return "", predictionFrame{}, errPredictionUnavailable
		}
		return "/tmp/wire.jsonl", predictionFrame{prompt: "done"}, nil
	})
	if err != nil || calls != 4 || frame.prompt != "done" {
		t.Fatalf("calls=%d frame=%+v err=%v", calls, frame, err)
	}
	if time.Since(start) < 600*time.Millisecond {
		t.Fatal("retry loop did not wait for pending flush")
	}
	fast := 0
	if _, _, err := readPredictionFrameWithRetry(context.Background(), time.Second, func() (string, predictionFrame, error) {
		fast++
		return "p", predictionFrame{}, nil
	}); err != nil || fast != 1 {
		t.Fatalf("already flushed frame must not be delayed: fast=%d err=%v", fast, err)
	}
	_, _, err = readPredictionFrameWithRetry(context.Background(), 450*time.Millisecond, func() (string, predictionFrame, error) {
		return "", predictionFrame{}, errPredictionUnavailable
	})
	if err == nil {
		t.Fatal("persistent read failure must return error after budget")
	}
}

func TestPredictionUnavailableReasonContract(t *testing.T) {
	c, err := NewController(ControllerSettings{StateDir: t.TempDir(), Installation: Installation{Version: "3.2.40", Archive: "/nonexistent/app.asar"}})
	if err != nil {
		t.Fatal(err)
	}
	reason := c.PredictionUnavailableReason()
	if !strings.Contains(reason, "兼容性校验") {
		t.Fatalf("unreadable archive must report failed compatibility check, got %q", reason)
	}
	cNone, err := NewController(ControllerSettings{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if r := cNone.PredictionUnavailableReason(); r == "" {
		t.Fatal("missing installation must report a reason")
	}
	c2, err := NewController(ControllerSettings{StateDir: t.TempDir(), ProfileMode: ProfileModeExistingAuthorized})
	if err != nil {
		t.Fatal(err)
	}
	if r := c2.PredictionUnavailableReason(); r == "" {
		t.Fatal("existing-authorized mode must report reason")
	}
}
