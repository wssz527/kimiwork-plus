package kimi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"sync/atomic"
	"time"
)

const PredictionBindingName = "__kwgPredictionAction"

// A claim survives disabling the enhancement and rebuilding the CDP host, but
// never follows a replacement process (even if the OS reuses its PID).
func (c *Controller) PredictionClaimed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.child == nil || c.predictionClaimedBy != c.child {
		return false
	}
	select {
	case <-c.child.Exit():
		return false
	default:
		return true
	}
}

func (c *Controller) predictionEnabledLocked() bool {
	return c.settings.PromptPrediction && (c.child == nil || c.predictionClaimedBy != c.child)
}

func (c *Controller) newInjectionHostLocked(child *Child, translation, sidebar, prediction []byte) *Host {
	return NewHost(child.Pipe(), InjectionOptions{
		Payload: string(translation), Revision: c.settings.Translation.Revision(),
		Settings: translationPublic(c.settings.Translation), OnReply: c.onReply,
		SidebarEnabled: c.settings.SidebarMenu, SidebarPayload: string(sidebar), OnSidebarAction: c.onSidebarAction,
		PredictionEnabled: c.predictionEnabledLocked(), PredictionPayload: string(prediction), OnPredict: c.predictPrompt,
		OnPredictionClaimed: func() {
			c.mu.Lock()
			if c.child == child {
				c.predictionClaimedBy = child
			}
			c.mu.Unlock()
		},
	})
}

// A fresh generation also distinguishes reattachments to the same live world.
var predictionGeneration atomic.Uint64

type predictionMount struct {
	generation uint64
	contextID  int
	url        string
	// The owning SurfaceSession's mutex protects retired and request. Cancel
	// synchronously in the CDP event loop, even if installation is in progress.
	retired   bool
	lastState string
	request   *predictionRequest
}

type predictionRequest struct {
	id     string
	cancel context.CancelFunc
}

func (p *predictionMount) cancelRequest() {
	if p.request != nil {
		p.request.cancel()
		p.request = nil
	}
}

func (s *SurfaceSession) retirePredictionLocked() {
	if p := s.prediction; p != nil {
		p.retired = true
		p.cancelRequest()
	}
}

func (s *SurfaceSession) dropPredictionWorldLocked() {
	// A replacement document can reuse the same numeric context ID. The old
	// world and its context-scoped binding are gone, so never evaluate cleanup
	// in the replacement document.
	s.retirePredictionLocked()
	s.prediction = nil
}

func (h *Host) predictionEnabledLocked() bool {
	return !h.predictionClaimed && h.options.PredictionEnabled && h.options.PredictionPayload != ""
}

func (h *Host) ConfigurePrediction(enabled bool, payload string) {
	h.optionsMu.Lock()
	changed := h.options.PredictionEnabled != enabled || (payload != "" && h.options.PredictionPayload != payload)
	h.options.PredictionEnabled = enabled
	if payload != "" {
		h.options.PredictionPayload = payload
	}
	h.optionsMu.Unlock()
	if changed && h.cancelPredictions() {
		h.syncMu.Lock()
		h.withdrawPredictionsLocked()
		h.syncMu.Unlock()
	}
}

func (h *Host) predictionSessions() []*SurfaceSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	var sessions []*SurfaceSession
	for _, session := range h.sessions {
		if session.Surface == "work" {
			sessions = append(sessions, session)
		}
	}
	return sessions
}

func (h *Host) cancelPredictions() bool {
	mounted := false
	for _, s := range h.predictionSessions() {
		s.mu.Lock()
		if s.prediction != nil {
			mounted = true
			s.retirePredictionLocked()
		}
		s.mu.Unlock()
	}
	return mounted
}

func (h *Host) withdrawPredictionsLocked() {
	for _, s := range h.predictionSessions() {
		h.withdrawPredictionOnSession(s)
	}
}

func (h *Host) withdrawRetiredPrediction(s *SurfaceSession, p *predictionMount) {
	h.syncMu.Lock()
	defer h.syncMu.Unlock()
	s.mu.Lock()
	stale := s.prediction == p && p.retired
	s.mu.Unlock()
	if stale {
		h.withdrawPredictionOnSession(s)
	}
}

// Runtime.removeBinding stops CDP notifications but leaves the JS function in
// the world. Remove both, without touching a newer generation or another world.
func (h *Host) withdrawPredictionOnSession(s *SurfaceSession) {
	s.mu.Lock()
	p := s.prediction
	s.retirePredictionLocked()
	s.prediction = nil
	contextID := s.mainContextID
	s.mu.Unlock()
	if p == nil || h.pipeClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.callTimeout())
	defer cancel()
	if contextID == p.contextID {
		// addBinding may have succeeded even if the IIFE failed to parse.
		script := p.retirementScript() + `
		if (!globalThis.__kwgPrediction && globalThis.__kwgPredictionGeneration === undefined) {
			delete globalThis.__kwgPredictionAction;
		}`
		_, _ = h.Evaluate(ctx, s.SessionID, script, contextID)
	}
	_, _ = h.pipe.Send(ctx, "Runtime.removeBinding", map[string]any{"name": PredictionBindingName}, s.SessionID, h.callTimeout())
}

// The translation allowlist also includes remote Chat, webviews and legacy
// file URLs. Only the official desktop Work shell can request a prediction.
func predictionTarget(kind, raw string) bool {
	u, ok := surfaceURL(raw)
	return kind == "page" && ok && localhostDesktop(u) && u.EscapedPath() == "/kimi-agent.html" && safeChatQuery(u.RawQuery)
}

// Recheck the URL in the pinned main world. The page can navigate between
// Target.getTargets and Runtime.evaluate, including without a new context.
func (p *predictionMount) pageGuard() string {
	url, _ := json.Marshal(p.url)
	return "globalThis===globalThis.top && globalThis.location.href===" + string(url)
}

func (p *predictionMount) retirementScript() string {
	return fmt.Sprintf(`if(globalThis.__kwgPredictionGeneration===%d){
		try { globalThis.__kwgPrediction?.retirePrevious() } finally {
			clearTimeout(globalThis.__kwgPredictionLease);
			delete globalThis.__kwgPredictionLease;
			delete globalThis.__kwgPrediction;
			delete globalThis.__kwgPredictionGeneration;
			delete globalThis.__kwgPredictionAction;
		}
	}`, p.generation)
}

// A dead pipe cannot send a withdrawal. Renew on the normal three-second
// sync, leaving enough time for a slow tick and the 30-second page request.
func (p *predictionMount) syncScript(payload string) string {
	if payload != "" {
		payload = fmt.Sprintf("globalThis.__kwgPredictionGeneration=%d;\n", p.generation) + payload + "\n;"
	}
	return fmt.Sprintf(`if (%s) {%s
		if (globalThis.__kwgPredictionGeneration===%d) {
			clearTimeout(globalThis.__kwgPredictionLease);
			globalThis.__kwgPredictionLease = setTimeout(() => { %s }, 45000);
		}
		globalThis.__kwgPrediction?.status()
	}`, p.pageGuard(), payload, p.generation, p.retirementScript())
}

func (h *Host) syncPredictionOnSession(ctx context.Context, s *SurfaceSession, snap settingsSnapshot, kind, targetURL string) {
	if !snap.predictionEnabled || !predictionTarget(kind, targetURL) {
		h.withdrawPredictionOnSession(s)
		return
	}
	s.mu.Lock()
	p := s.prediction
	stale := p != nil && (p.retired || p.url != targetURL || s.mainContextID != p.contextID)
	s.mu.Unlock()
	if stale {
		h.withdrawPredictionOnSession(s)
		p = nil
	}
	var source string
	if p == nil {
		h.optionsMu.RLock()
		enabled := h.predictionEnabledLocked()
		h.optionsMu.RUnlock()
		if !enabled {
			return
		}
		contextID, err := h.ensureSessionWorld(ctx, s)
		if err != nil || contextID <= 0 {
			return
		}
		p = &predictionMount{contextID: contextID, url: targetURL, generation: predictionGeneration.Add(1)}
		if ok, err := h.Evaluate(ctx, s.SessionID, p.pageGuard(), contextID); err != nil || ok != true {
			return
		}
		if _, err := h.pipe.Send(ctx, "Runtime.addBinding", map[string]any{"name": PredictionBindingName,
			"executionContextId": contextID}, s.SessionID, h.callTimeout()); err != nil {
			return
		}
		// Publish before evaluating the IIFE. An official report can be the
		// first synchronous binding call made during installation.
		s.mu.Lock()
		s.prediction = p
		s.mu.Unlock()
		if !h.livePrediction(s, p) {
			h.withdrawPredictionOnSession(s)
			return
		}
		source = snap.predictionPayload
	}
	value, err := h.Evaluate(ctx, s.SessionID, p.syncScript(source), p.contextID)
	s.mu.Lock()
	p.lastState = predictionState(value, p)
	s.mu.Unlock()
	if source != "" || err != nil {
		log.Printf("prediction: sync generation=%d state=%s err=%v", p.generation, predictionState(value, p), err)
	}
	switch predictionState(value, p) {
	case "official":
		h.claimPrediction(s, p)
	case "active":
		if err == nil && h.livePrediction(s, p) {
			return
		}
	case "unknown":
		// Keep observing the page without starting or continuing any work.
		s.mu.Lock()
		p.cancelRequest()
		s.mu.Unlock()
		return
	}
	h.withdrawPredictionOnSession(s)
}

func predictionState(value any, p *predictionMount) string {
	status, _ := value.(map[string]any)
	if generation, ok := numberField(status["generation"]); !ok || generation != float64(p.generation) {
		return ""
	}
	switch state := stringField(status, "state"); state {
	case "active", "official", "unknown":
		return state
	}
	return ""
}

func (h *Host) livePrediction(s *SurfaceSession, p *predictionMount) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.withdrawing:
		return false
	default:
	}
	if h.stopped || h.pipeClosed() || h.sessions[s.TargetID] != s || s.Surface != "work" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h.optionsMu.RLock()
	defer h.optionsMu.RUnlock()
	return h.predictionEnabledLocked() && s.prediction == p && !p.retired && s.mainContextID == p.contextID
}

func (h *Host) claimPrediction(s *SurfaceSession, p *predictionMount) {
	if !h.livePrediction(s, p) {
		return
	}
	s.mu.Lock()
	h.optionsMu.Lock()
	if s.prediction != p || p.retired || !h.predictionEnabledLocked() {
		h.optionsMu.Unlock()
		s.mu.Unlock()
		return
	}
	h.predictionClaimed = true
	onClaim := h.options.OnPredictionClaimed
	h.optionsMu.Unlock()
	s.mu.Unlock()
	h.cancelPredictions()
	if onClaim != nil {
		onClaim()
	}
	// The event loop must not wait for Sync, which can itself be waiting
	// for the event loop to report another page's main context.
	go func() {
		h.syncMu.Lock()
		defer h.syncMu.Unlock()
		h.withdrawPredictionsLocked()
	}()
}

type predictionAction struct {
	Generation uint64 `json:"generation"`
	Action     string `json:"action"`
	ID         string `json:"id"`
	Key        string `json:"key"`
	SessionID  string `json:"sessionID"`
	Model      string `json:"model"`
}

func (h *Host) deliverPredictionBinding(s *SurfaceSession, event Event) {
	if event.SessionID == "" || event.SessionID != s.SessionID || s.Surface != "work" {
		return
	}
	id, ok := numberField(event.Params["executionContextId"])
	payload := stringField(event.Params, "payload")
	var msg predictionAction
	if !ok || id <= 0 || len(payload) > 16<<10 || json.Unmarshal([]byte(payload), &msg) != nil {
		return
	}
	s.mu.Lock()
	p := s.prediction
	s.mu.Unlock()
	if p == nil || id != float64(p.contextID) || msg.Generation != p.generation || !h.livePrediction(s, p) {
		return
	}
	if msg.Action == "official" {
		h.claimPrediction(s, p)
		return
	}
	if msg.ID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prediction != p || p.retired {
		return
	}
	if msg.Action == "cancel" {
		if p.request != nil && p.request.id == msg.ID {
			p.cancelRequest()
		}
		return
	}
	if msg.Action != "predict" || msg.Key == "" || msg.SessionID == "" || msg.Model == "" ||
		(p.request != nil && p.request.id == msg.ID) {
		return
	}
	// Register the request before dispatching. A cancel arriving as the very
	// next event cannot overtake registration or cancel its replacement.
	p.cancelRequest()
	ctx, cancel := context.WithTimeout(context.Background(), h.replyTimeout())
	request := &predictionRequest{id: msg.ID, cancel: cancel}
	p.request = request
	h.notePredictionStep(request, "received")
	h.predictionWorkers.Go(func() { h.runPrediction(ctx, s, p, request, msg) })
}

func (h *Host) runPrediction(ctx context.Context, s *SurfaceSession, p *predictionMount, req *predictionRequest, msg predictionAction) {
	step := "cancelled"
	defer func() {
		h.notePredictionStep(req, step)
		s.mu.Lock()
		if p.request == req {
			p.cancelRequest()
		}
		s.mu.Unlock()
	}()
	if ctx.Err() != nil || !h.livePrediction(s, p) {
		return
	}
	// A user edit can cancel the prediction at any point. Keep the CDP writes
	// on their own bounded lifetime so it cannot interrupt a shared pipe frame.
	status, _ := h.Evaluate(context.Background(), s.SessionID, "if ("+p.pageGuard()+"){globalThis.__kwgPrediction?.status()}", p.contextID)
	state := predictionState(status, p)
	if state == "official" {
		step = "official"
		h.claimPrediction(s, p)
		return
	}
	if ctx.Err() != nil || !h.livePrediction(s, p) {
		return
	}
	if state != "active" {
		step = "page_not_active"
		return
	}
	h.optionsMu.RLock()
	predict := h.options.OnPredict
	h.optionsMu.RUnlock()
	suggestion, err := "", errPredictionUnavailable
	if predict != nil {
		suggestion, err = predict(ctx, msg.Key, msg.SessionID, msg.Model)
	}
	if err != nil {
		suggestion = ""
	}
	if ctx.Err() != nil || !h.livePrediction(s, p) {
		return
	}
	id, _ := json.Marshal(msg.ID)
	answer, _ := json.Marshal(suggestion)
	expression := fmt.Sprintf(`(async () => {
		if (!(%s)) return null;
		const api = globalThis.__kwgPrediction, status = api?.status();
		let delivered = false;
		if (status?.generation === %d && status.state === 'active') delivered = await api.deliver(%s,%s);
		const after = globalThis.__kwgPrediction?.status();
		return { state: after?.state, generation: after?.generation, delivered };
	})()`, p.pageGuard(), p.generation, id, answer)
	result, deliveryErr := h.Evaluate(context.Background(), s.SessionID, expression, p.contextID)
	state = predictionState(result, p)
	m, _ := result.(map[string]any)
	delivered, confirmed := m["delivered"].(bool)
	switch {
	case state == "official":
		step = "official"
		h.claimPrediction(s, p)
	case ctx.Err() != nil || !h.livePrediction(s, p):
		return
	case err != nil:
		step = "predict_error"
		if failure, ok := err.(predictionFailure); ok {
			step = string(failure)
		}
	case suggestion == "":
		step = "empty_suggestion"
	case deliveryErr != nil || !confirmed || state == "":
		step = "page_error"
	case state != "active":
		step = "page_not_active"
	case delivered:
		step = "delivered"
	default:
		step = "deliver_rejected"
	}
}

func (h *Host) notePredictionStep(req *predictionRequest, step string) {
	h.predictionNoteMu.Lock()
	if step == "received" {
		h.predictionLatest = req
	} else if h.predictionLatest != req {
		h.predictionNoteMu.Unlock()
		return
	} else {
		h.predictionLatest = nil
	}
	h.predictionStep = step
	h.predictionStepAt = time.Now()
	h.predictionNoteMu.Unlock()
	log.Printf("prediction: step=%s", step)
}

func (h *Host) predictionSnapshot() map[string]any {
	h.predictionNoteMu.Lock()
	step := h.predictionStep
	at := h.predictionStepAt.UnixMilli()
	h.predictionNoteMu.Unlock()
	if step == "" {
		at = 0
	}
	sessions := h.predictionSessions()
	states := make([]string, 0, len(sessions))
	mounted := 0
	for _, s := range sessions {
		s.mu.Lock()
		p := s.prediction
		if p != nil && !p.retired {
			mounted++
			if p.lastState != "" {
				states = append(states, p.lastState)
			}
		}
		s.mu.Unlock()
	}
	slices.Sort(states)
	return map[string]any{
		"hasSessions": len(sessions) > 0,
		"mounted":     mounted,
		"pageStates":  states,
		"lastStep":    step,
		"lastAt":      at,
	}
}

func (c *Controller) PredictionDiagnostics() map[string]any {
	c.mu.Lock()
	host := c.host
	c.mu.Unlock()
	if host == nil {
		return map[string]any{"hasSessions": false, "mounted": 0, "pageStates": []string{}, "lastStep": "", "lastAt": 0}
	}
	return host.predictionSnapshot()
}
