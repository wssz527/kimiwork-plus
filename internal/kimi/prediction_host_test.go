package kimi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/assets/injection"
)

const predictionTestPayload = `(() => { /* fake Work renderer */ })()`

type predictionPage struct {
	*fakePage
	generation      atomic.Uint64
	state           atomic.Value
	untrusted       atomic.Bool
	mounts, retired atomic.Int32
	onMount         func(uint64)
}

func newPredictionPage(t *testing.T) *predictionPage {
	p := &predictionPage{fakePage: &fakePage{surface: "work", chatSurface: "chat"}}
	p.state.Store("active")
	p.evaluatePrediction = func(sessionID string, contextID int, expr string) any {
		if !strings.HasPrefix(sessionID, "session-work-") || contextID != 7 {
			t.Errorf("prediction evaluated outside pinned Work world: %s/%d", sessionID, contextID)
		}
		if strings.HasPrefix(expr, "globalThis===globalThis.top") {
			return !p.untrusted.Load()
		}
		if _, rest, ok := strings.Cut(expr, "globalThis.__kwgPredictionGeneration="); ok && !strings.HasPrefix(rest, "=") {
			var gen uint64
			if _, err := fmt.Sscanf(rest, "%d;", &gen); err != nil || gen == 0 {
				t.Errorf("invalid prediction preamble: %v", err)
			}
			p.generation.Store(gen)
			p.mounts.Add(1)
			if p.onMount != nil {
				p.onMount(gen)
			}
		} else if strings.HasPrefix(expr, "if(globalThis.__kwgPredictionGeneration===") {
			p.retired.Add(1)
			return nil
		}
		result := map[string]any{"state": p.state.Load(), "generation": p.generation.Load()}
		if strings.Contains(expr, "await api.deliver(") {
			result["delivered"] = !strings.Contains(expr, `api.deliver("id4",`)
		}
		return result
	}
	return p
}

func (p *predictionPage) host(t *testing.T, predict func(context.Context, string, string, string) (string, error)) *Host {
	t.Helper()
	h := NewHost(newHarness(t, p.fakePage).pipe, InjectionOptions{PredictionEnabled: true, PredictionPayload: predictionTestPayload, OnPredict: predict})
	t.Cleanup(func() { h.DetachAll(context.Background()) })
	return h
}

func syncPredictionPage(t *testing.T, h *Host) *SurfaceSession {
	t.Helper()
	sessions, err := h.Sync(t.Context())
	if err != nil || len(sessions) != 1 || sessions[0].Surface != "work" {
		t.Fatalf("expected only Work: %v %v", sessions, err)
	}
	return sessions[0]
}

func predictionEvent(gen uint64, action, id string) Event {
	msg := predictionAction{Generation: gen, Action: action, ID: id}
	if action == "predict" {
		msg.Key, msg.SessionID, msg.Model = "conversation", "kernel", "model-name"
	}
	payload, _ := json.Marshal(msg)
	return Event{Method: "Runtime.bindingCalled", SessionID: "session-work-1", Params: map[string]any{
		"name": PredictionBindingName, "executionContextId": 7, "payload": string(payload),
	}}
}

func TestPredictionHostRequiresTrustedMainWorld(t *testing.T) {
	for _, tc := range []struct{ kind, url string }{
		{"page", "https://www.kimi.com/chat/abc"}, {"page", "app://localhost.evil/kimi-agent.html"},
		{"page", "file:///tmp/kimi-agent.html"}, {"page", "app://localhost/kimi-agent.html?token=bad"},
		{"webview", "app://localhost/kimi-agent.html"}, {"iframe", "app://localhost/kimi-agent.html"},
	} {
		if predictionTarget(tc.kind, tc.url) {
			t.Fatalf("accepted %+v", tc)
		}
	}
	page := newPredictionPage(t)
	page.untrusted.Store(true)
	h := page.host(t, nil)
	s := syncPredictionPage(t, h)
	if len(page.predictionBindings) != 0 || page.mounts.Load() != 0 {
		t.Fatal("binding installed after page changed before injection")
	}
	page.untrusted.Store(false)
	for _, aux := range []map[string]any{{"frameId": "main-frame", "isDefault": false}, {"frameId": "iframe", "isDefault": true}} {
		h.trackContext(s, map[string]any{"id": 8, "auxData": aux})
	}
	syncPredictionPage(t, h)
	syncPredictionPage(t, h)
	if page.mounts.Load() != 1 || page.injections != 0 || len(page.predictionBindings) != 1 || page.predictionBindings[0] != "session-work-1/7" {
		t.Fatalf("unexpected prediction registration: %v, mounts=%d, new-document=%d", page.predictionBindings, page.mounts.Load(), page.injections)
	}
	gen := page.generation.Load()
	h.handleEvent(s, predictionEvent(gen-1, "official", ""))
	h.handleEvent(s, predictionEvent(gen+1, "official", ""))
	for _, contextID := range []any{8, 7.5, nil} {
		event := predictionEvent(gen, "official", "")
		event.Params["executionContextId"] = contextID
		h.handleEvent(s, event)
	}
	foreign := predictionEvent(gen, "official", "")
	foreign.SessionID = "session-chat-1"
	h.handleEvent(s, foreign)
	if !h.snapshot().predictionEnabled || s.ContextID() != 7 {
		t.Fatal("foreign context or generation claimed Work")
	}
}

func TestPredictionHostModelAndEmptyReplies(t *testing.T) {
	page := newPredictionPage(t)
	var calls atomic.Int32
	h := page.host(t, func(_ context.Context, key, session, model string) (string, error) {
		if key != "conversation" || session != "kernel" || model != "model-name" {
			t.Errorf("wrong request fields: %q %q %q", key, session, model)
		}
		switch calls.Add(1) {
		case 1:
			return "\"hello\"\n", nil
		case 2:
			return "", nil
		case 4:
			return "expired", nil
		default:
			return "partial answer", errors.New("sensitive diagnostic")
		}
	})
	s := syncPredictionPage(t, h)
	for i, want := range []string{`api.deliver("id1","\"hello\"\n")`, `api.deliver("id2","")`, `api.deliver("id3","")`, `api.deliver("id4","expired")`} {
		h.handleEvent(s, predictionEvent(page.generation.Load(), "predict", fmt.Sprintf("id%d", i+1)))
		eventually(t, want, func() bool { return strings.Contains(strings.Join(page.snapshotEvaluations(), "\n"), want) })
		h.predictionWorkers.Wait()
		if step := h.predictionSnapshot()["lastStep"]; step != []string{"delivered", "empty_suggestion", "predict_error", "deliver_rejected"}[i] {
			t.Fatalf("unexpected step for reply %d: %v", i+1, step)
		}
	}
	if text := strings.Join(page.snapshotEvaluations(), "\n"); strings.Contains(text, "partial answer") || strings.Contains(text, "sensitive diagnostic") {
		t.Fatal("failed prediction leaked to the page")
	}
	page.state.Store("unknown")
	syncPredictionPage(t, h)
	h.handleEvent(s, predictionEvent(page.generation.Load(), "predict", "hidden"))
	eventually(t, "unknown state blocked request", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.prediction != nil && s.prediction.request == nil
	})
	if calls.Load() != 4 {
		t.Fatal("unknown state called prediction provider")
	}
}

func TestPredictionHostCancelsAndDropsLateResults(t *testing.T) {
	for _, event := range []string{"cancel", "disable", "hotpatch", "official", "Page.navigatedWithinDocument", "Page.frameNavigated", "Runtime.executionContextDestroyed", "Runtime.executionContextsCleared", "Target.detachedFromTarget", "target changed", "pipe closed", "withdraw", "detach"} {
		t.Run(event, func(t *testing.T) {
			page := newPredictionPage(t)
			started := make(chan context.Context, 2)
			finished := make(chan struct{}, 2)
			h := page.host(t, func(ctx context.Context, _, _, _ string) (string, error) {
				started <- ctx
				<-ctx.Done()
				finished <- struct{}{}
				return "late result", nil
			})
			s := syncPredictionPage(t, h)
			gen := page.generation.Load()
			h.handleEvent(s, predictionEvent(gen, "predict", "first"))
			var ctx context.Context
			select {
			case ctx = <-started:
			case <-time.After(time.Second):
				t.Fatal("prediction did not start")
			}
			h.handleEvent(s, predictionEvent(gen, "predict", "first"))
			h.handleEvent(s, predictionEvent(gen, "cancel", "wrong-id"))
			h.handleEvent(s, predictionEvent(gen+1, "cancel", "first"))
			h.WithdrawTranslation(t.Context())
			h.WithdrawSidebar(t.Context())
			if ctx.Err() != nil || !h.HasSessions() {
				t.Fatal("unrelated event retired prediction")
			}
			switch event {
			case "cancel", "official":
				h.handleEvent(s, predictionEvent(gen, event, "first"))
			case "disable":
				h.ConfigurePrediction(false, "")
			case "hotpatch":
				if h.refreshPayloads("", "", predictionTestPayload) {
					t.Fatal("same bytes changed prediction")
				}
				if !h.refreshPayloads("", "", predictionTestPayload+"\n// patched") {
					t.Fatal("prediction hotpatch ignored")
				}
				syncPredictionPage(t, h)
				if gen == page.generation.Load() || page.retired.Load() != 1 {
					t.Fatal("hotpatch did not replace old mount")
				}
			case "target changed":
				page.mu.Lock()
				page.replaceWorkTarget = true
				page.mu.Unlock()
				syncPredictionPage(t, h)
			case "pipe closed":
				h.pipe.Dispose()
			case "withdraw":
				h.WithdrawAll(t.Context())
			case "detach":
				h.DetachAll(t.Context())
				if len(finished) != 1 {
					t.Fatal("detach returned before prediction cleanup")
				}
			default:
				params := map[string]any{"frame": map[string]any{"id": "main-frame"}, "executionContextId": 7, "sessionId": s.SessionID}
				h.handleEvent(s, Event{Method: event, SessionID: s.SessionID, Params: params})
			}
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Fatal("pending prediction was not cancelled")
			}
			if event == "official" || event == "disable" || event == "withdraw" || event == "detach" || event == "Page.navigatedWithinDocument" {
				eventually(t, "retire previous renderer", func() bool { return page.retired.Load() == 1 })
			}
			if strings.Contains(strings.Join(page.snapshotEvaluations(), "\n"), "late result") {
				t.Fatal("late result reached page")
			}
		})
	}
}

func TestPredictionHostReusedContextCannotClaimNewDocument(t *testing.T) {
	page := newPredictionPage(t)
	h := page.host(t, nil)
	s := syncPredictionPage(t, h)
	previous := page.generation.Load()
	h.handleEvent(s, Event{Method: "Runtime.executionContextsCleared", SessionID: s.SessionID})
	h.trackContext(s, map[string]any{"id": 7, "auxData": map[string]any{"frameId": "main-frame", "isDefault": true}})
	syncPredictionPage(t, h)
	h.handleEvent(s, predictionEvent(previous, "official", ""))
	if page.generation.Load() == previous || page.retired.Load() != 0 || !h.snapshot().predictionEnabled {
		t.Fatal("old context affected the replacement document")
	}
}

func TestPredictionHostRecoversMissingBinding(t *testing.T) {
	page := newPredictionPage(t)
	c, err := NewController(ControllerSettings{StateDir: t.TempDir(), PromptPrediction: true})
	if err != nil {
		t.Fatal(err)
	}
	c.child = &Child{pipe: newHarness(t, page.fakePage).pipe, exitWait: make(chan struct{})}
	t.Cleanup(func() { c.DetachInjection(context.Background()) })
	c.Tick(t.Context())
	first := page.generation.Load()
	page.state.Store("")
	c.Tick(t.Context())
	page.state.Store("active")
	c.Tick(t.Context())
	c.Tick(t.Context())
	if first == 0 || first == page.generation.Load() || page.mounts.Load() != 2 || page.retired.Load() != 1 || len(page.predictionBindings) != 2 {
		t.Fatalf("expected exactly one remount, mounts=%d retired=%d bindings=%d", page.mounts.Load(), page.retired.Load(), len(page.predictionBindings))
	}
}

func TestPredictionHostRuntimeTogglePreservesOtherScripts(t *testing.T) {
	page := newPredictionPage(t)
	c, err := NewController(ControllerSettings{StateDir: t.TempDir(), SidebarMenu: true,
		Translation: TranslationSettings{Enabled: true, Provider: "bing"}})
	if err != nil {
		t.Fatal(err)
	}
	c.child = &Child{pipe: newHarness(t, page.fakePage).pipe, exitWait: make(chan struct{})}
	t.Cleanup(func() { c.DetachInjection(context.Background()) })
	c.Tick(t.Context())
	if page.mounts.Load() != 0 || len(page.predictionBindings) != 0 {
		t.Fatal("disabled prediction bound the Work page")
	}
	settings := c.Settings()
	settings.PromptPrediction = true
	if err := c.Configure(settings); err != nil {
		t.Fatal(err)
	}
	c.Tick(t.Context())
	before := page.installed()
	settings.PromptPrediction = false
	if err := c.Configure(settings); err != nil {
		t.Fatal(err)
	}
	if page.mounts.Load() != 1 || page.retired.Load() != 1 || page.methodCount("Runtime.removeBinding") != 1 ||
		len(before) != 3 || page.detachCalls != 0 || page.removals != 0 {
		t.Fatal("prediction toggle changed translation or sidebar scripts")
	}
}

func TestPredictionHostControllerClaimAndIndependentToggles(t *testing.T) {
	page := newPredictionPage(t)
	harness := newHarness(t, page.fakePage)
	c, err := NewController(ControllerSettings{StateDir: t.TempDir(), PromptPrediction: true, SidebarMenu: true,
		Translation: TranslationSettings{Enabled: true, Provider: "bing"}})
	if err != nil {
		t.Fatal(err)
	}
	child := &Child{pipe: harness.pipe, exitWait: make(chan struct{})}
	c.child = child
	t.Cleanup(func() { c.DetachInjection(context.Background()) })
	c.Tick(t.Context())
	if page.mounts.Load() != 1 || c.PredictionClaimed() {
		t.Fatal("prediction did not mount with other channels")
	}
	settings := c.Settings()
	settings.Translation.Enabled, settings.SidebarMenu = false, false
	if err := c.Configure(settings); err != nil {
		t.Fatal(err)
	}
	c.Tick(t.Context())
	if page.mounts.Load() != 1 || page.retired.Load() != 0 || !c.host.HasSessions() {
		t.Fatalf("other toggles withdrew prediction: mounts=%d retired=%d attached=%t enabled=%t methods=%v", page.mounts.Load(), page.retired.Load(), c.host.HasSessions(), c.host.snapshot().predictionEnabled, page.methods)
	}
	original, _, err := injection.PredictionRenderer()
	if err != nil {
		t.Fatal(err)
	}
	injection.SetPredictionRendererOverride(func() ([]byte, bool) { return append(original, []byte("\n// patched")...), true })
	t.Cleanup(func() { injection.SetPredictionRendererOverride(nil) })
	if !c.RefreshInjectionPayloads() || c.RefreshInjectionPayloads() {
		t.Fatal("expected only one changed refresh")
	}
	c.Tick(t.Context())
	if page.mounts.Load() != 2 || page.retired.Load() != 1 {
		t.Fatal("prediction hotpatch never reached attached page")
	}
	page.state.Store("official")
	c.Tick(t.Context())
	if !c.PredictionClaimed() {
		t.Fatal("official status was not latched")
	}
	c.DetachInjection(t.Context())
	settings.PromptPrediction = false
	if err := c.Configure(settings); err != nil {
		t.Fatal(err)
	}
	settings.PromptPrediction = true
	if err := c.Configure(settings); err != nil {
		t.Fatal(err)
	}
	c.Tick(t.Context())
	if !c.PredictionClaimed() || page.mounts.Load() != 2 {
		t.Fatal("toggle or detach forgot official claim")
	}
	close(child.exitWait)
	if c.PredictionClaimed() {
		t.Fatal("claim survived managed child exit")
	}
	c.child = &Child{pipe: harness.pipe, exitWait: make(chan struct{})}
	page.state.Store("active")
	c.Tick(t.Context())
	if c.PredictionClaimed() || page.mounts.Load() != 3 {
		t.Fatal("old claim blocked replacement child")
	}
}

func TestPredictionHostPageRetiresAfterLostPipe(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is unavailable")
	}
	p := &predictionMount{generation: 37, url: "app://localhost/kimi-agent.html"}
	payload, _, err := injection.PredictionRenderer()
	if err != nil {
		t.Fatal(err)
	}
	// Run the actual host wrapper and embedded IIFE together. Simulate a lost
	// pipe by advancing the page timer without another CDP call.
	scripts, _ := json.Marshal([]string{p.syncScript(string(payload)), p.syncScript(""), p.retirementScript()})
	cmd := exec.CommandContext(t.Context(), node, "-e", `
		const vm = require('node:vm'), assert = require('node:assert/strict');
		const [mount, sync, retire] = JSON.parse(require('node:fs').readFileSync(0, 'utf8'));
		const timers = new Map(); let count = 0, detached = 0;
		const page = vm.createContext({
			AbortController, MutationObserver: class {}, __kwgPredictionAction() {},
			location: new URL('app://localhost/kimi-agent.html'),
			document: {visibilityState:'hidden', addEventListener() {}},
			kimiAgentAPI: { onEvent() { return () => detached++ }, getStatus: () => new Promise(() => {}) },
			setTimeout(fn, wait) { timers.set(++count, fn); return count }, clearTimeout(id) { timers.delete(id) }
		});
		page.top = page;
		const run = script => vm.runInContext(script, page, {timeout: 1000});
		assert.equal(run(mount).generation, 37);
		const first = page.__kwgPredictionLease;
		assert.equal(run(sync).generation, 37);
		assert.equal(timers.has(first), false);
		timers.get(page.__kwgPredictionLease)();
		run(retire);
		assert.equal(detached, 1);
		assert.equal(timers.size, 0);
		assert.deepEqual(Object.keys(page).filter(k => k.startsWith('__kwgPrediction')), []);
	`)
	cmd.Stdin = strings.NewReader(string(scripts))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("page cleanup: %v\n%s", err, output)
	}
}

func TestPredictionHostSynchronousOfficialDuringInstall(t *testing.T) {
	page := newPredictionPage(t)
	var h *Host
	page.onMount = func(gen uint64) {
		h.mu.Lock()
		s := h.sessions["work-1"]
		h.mu.Unlock()
		h.handleEvent(s, predictionEvent(gen, "official", ""))
	}
	h = page.host(t, nil)
	syncPredictionPage(t, h)
	if h.snapshot().predictionEnabled {
		t.Fatal("synchronous official report during installation was dropped")
	}
	h.ConfigurePrediction(true, predictionTestPayload)
	if sessions, err := h.Sync(t.Context()); err != nil || len(sessions) != 0 || page.mounts.Load() != 1 || page.retired.Load() != 1 {
		t.Fatalf("official takeover left a live page: %v %v", sessions, err)
	}
}

func TestPredictionDiagnosticsSnapshot(t *testing.T) {
	if predictionState(map[string]any{"state": "untrusted", "generation": float64(1)}, &predictionMount{generation: 1}) != "" {
		t.Fatal("unexpected renderer status accepted")
	}
	h := &Host{}
	if got := h.predictionSnapshot(); got["hasSessions"] != false || got["lastStep"] != "" {
		t.Fatalf("zero host snapshot: %v", got)
	}
	older, current := &predictionRequest{}, &predictionRequest{}
	h.notePredictionStep(older, "received")
	h.notePredictionStep(current, "received")
	h.notePredictionStep(current, "delivered")
	h.notePredictionStep(older, "cancelled")
	got := h.predictionSnapshot()
	if got["lastStep"] != "delivered" || got["lastAt"] == 0 || got["pageStates"] == nil {
		t.Fatalf("unexpected snapshot: %v", got)
	}
}
