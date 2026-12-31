package kimi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var errPredictionUnavailable = errors.New("prediction_unavailable")

var predictionHostCache fileCache[bool]

type predictionFailure string

func (predictionFailure) Error() string { return errPredictionUnavailable.Error() }
func (predictionFailure) Unwrap() error { return errPredictionUnavailable }

// The host contract is verified structurally on each installation (page shell,
// preload bridge, Vue renderer entry) and again at runtime inside the worker.
// Pinning archive file hashes or a single version string breaks on every
// official repack even when the prediction contract is unchanged.
func predictionHostSupported(archive string) bool {
	info, err := os.Lstat(archive)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	// Include kernel manifest/directory stamps so replacing kernel files on the
	// same asar invalidates cached results immediately.
	resources := filepath.Join(filepath.Dir(archive), "resources")
	kernelTag := kernelResourcesStamp(resources)
	cacheKey := archive + "|" + kernelTag
	if ok, found := predictionHostCache.get(cacheKey, info); found {
		return ok
	}
	ok := inspectPredictionHostArchive(archive)
	if current, err := os.Lstat(archive); err != nil || !sameSnapshot(info, current) || kernelResourcesStamp(resources) != kernelTag {
		return false
	}
	predictionHostCache.put(cacheKey, info, ok)
	return ok
}

func kernelResourcesStamp(resources string) string {
	tag := ""
	for _, p := range []string{
		filepath.Join(resources, "daimon-bundle", "bundle.json"),
		filepath.Join(resources, "daimon-bundle", filepath.FromSlash(capabilityKernel)),
		filepath.Join(resources, "daimon-core.tar.gz"),
	} {
		if st, err := os.Stat(p); err == nil {
			tag += fmt.Sprintf("%s:%d:%d;", p, st.Size(), st.ModTime().UnixNano())
		} else {
			tag += p + ":absent;"
		}
	}
	return sha256Hex(tag)[:24]
}

func inspectPredictionHostArchive(archive string) bool {
	a, err := openAsar(archive)
	if err != nil {
		return false
	}
	defer a.file.Close()

	// 1. Work renderer page exists and loads a local module script.
	html, err := a.readEntryLimit("out/renderer/kimi-agent.html", 2<<20)
	if err != nil || !strings.Contains(html, "<html") || !strings.Contains(html, "id=") {
		return false
	}
	scriptMatch := regexp.MustCompile(`src=["']([^"']+\.js)["']`).FindStringSubmatch(html)
	if scriptMatch == nil {
		return false
	}
	scriptPath := path.Clean(path.Join("out/renderer", scriptMatch[1]))
	if !strings.HasPrefix(scriptPath, "out/renderer/") {
		return false
	}
	script, err := a.readEntryLimit(scriptPath, 8<<20)
	if err != nil || !strings.Contains(script, "__name") {
		return false
	}

	// 2. Agent preload bridge is wired from its entry module (following imports).
	entries, err := a.ListEntries("out/preload")
	if err != nil {
		return false
	}
	agentEntry := ""
	for _, entry := range entries {
		base := strings.ToLower(filepath.Base(entry))
		if strings.HasPrefix(base, "preload-kimi-agent.") && isScriptEntry(base) {
			agentEntry = entry
			break
		}
	}
	if agentEntry == "" {
		return false
	}
	agentText := joinPreloadRecordTexts(buildPreloadRecords(a, "preload-kimi-agent."))
	if agentText == "" {
		if raw, readErr := a.readEntryLimit(agentEntry, maxPreloadInspectBytes); readErr == nil {
			agentText = raw
		}
	}
	if !strings.Contains(agentText, "kimiAgentAPI") {
		return false
	}
	for _, method := range []string{"getStatus", "onEvent", "rpc"} {
		if !containsMethodToken(agentText, method) {
			return false
		}
	}

	// 3. Kernel exposes the embedded prediction service token and client helpers.
	resources := filepath.Join(filepath.Dir(archive), "resources")
	_, kernel, err := readCapabilityBundle(resources)
	return err == nil && predictionKernelSupportedBytes(kernel)
}

func containsMethodToken(text, name string) bool {
	if containsPropertyName(text, name) {
		return true
	}
	tokens := scanJSLexemes(text)
	for i := 0; i+2 < len(tokens); i++ {
		if jsTokenMatchesName(tokens[i], name) && (tokens[i-1].text == "." || tokens[i+1].text == "(") {
			if tokens[i-1].text == "." || i > 1 {
				return true
			}
		}
	}
	return false
}

func predictionKernelSupportedBytes(kernel []byte) bool {
	return bytes.Contains(kernel, []byte("createKernelClient")) &&
		bytes.Contains(kernel, []byte("sessionPromptPredictionService")) &&
		bytes.Contains(kernel, []byte("appendKernelSessionRecord"))
}

func predictionNodes(install Installation) []conversationNodeCandidate {
	if runtime.GOOS == "darwin" {
		resources := filepath.Join(filepath.Dir(install.Archive), "resources")
		return []conversationNodeCandidate{{path: filepath.Join(resources, "runtime", "node")}}
	}
	return bundledConversationNodes(install, runtime.GOOS)
}

type predictionRuntime struct {
	node                     conversationNodeCandidate
	kernel                   string
	version                  string
	profile, home, resources string
}

func resolvePredictionRuntime(install Installation) (predictionRuntime, bool) {
	if !filepath.IsAbs(install.Archive) || !predictionHostSupported(install.Archive) {
		return predictionRuntime{}, false
	}
	version := install.Version
	if version == "" {
		version = InstalledVersion(install.Archive)
	}
	resources := filepath.Join(filepath.Dir(install.Archive), "resources")
	if _, kernelBytes, err := readCapabilityBundle(resources); err != nil || !predictionKernelSupportedBytes(kernelBytes) {
		return predictionRuntime{}, false
	}
	kernel := filepath.Join(resources, "daimon-bundle", filepath.FromSlash(capabilityKernel))
	if st, err := os.Lstat(kernel); err != nil || !st.Mode().IsRegular() {
		kernel = ""
	}
	for _, node := range predictionNodes(install) {
		if info, err := os.Lstat(node.path); err == nil && info.Mode().IsRegular() {
			return predictionRuntime{node: node, kernel: kernel, version: version}, true
		}
	}
	return predictionRuntime{}, false
}

func predictionConsentAllows(c *Controller) bool {
	c.mu.Lock()
	consent := c.predictionConsent
	c.mu.Unlock()
	return consent == nil || consent()
}

// PredictionAvailable is independent of the saved opt-in. On an update or
// account transition the opt-in survives, but no speculative request is made.
func (c *Controller) PredictionAvailable() bool {
	return c.PredictionUnavailableReason() == ""
}

func (c *Controller) PredictionUnavailableReason() string {
	s := c.Settings()
	if c.PredictionClaimed() {
		return "Kimi Work 已提供官方预测，Plus 已自动让位"
	}
	if s.profileMode() == ProfileModeExistingAuthorized {
		return "当前登录档案模式暂不支持提示词预测"
	}
	if s.Installation.Archive == "" {
		return "未检测到官方 Kimi 安装"
	}
	if _, ok := resolvePredictionRuntime(s.Installation); !ok {
		return "当前 Kimi Work 安装包未通过提示词预测兼容性校验"
	}
	home, err := c.WorkHome()
	if err != nil {
		return "未能读取 Kimi Work 的本地数据目录"
	}
	config, reason := readJSONSnapshot(filepath.Join(home, NativeWorkConfig), maxConfigBytes)
	if reason != "" || predictionAccount(config, s.AccountScope) == "" {
		return "当前账号信息尚未就绪，请先在 Kimi Work 中登录"
	}
	if !predictionConfigAvailable(home) {
		return "Kimi Work 已提供官方预测开关或配置文件当前不可用"
	}
	return ""
}

// Reserve before starting the worker, not after a positive answer. Empty,
// failed and cancelled requests count too, even across renderer reloads.
type predictionAttempts struct {
	mu   sync.Mutex
	seen map[[32]byte]time.Time
}

func (p *predictionAttempts) reserve(scope, session, prompt string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seen == nil {
		p.seen = make(map[[32]byte]time.Time)
	}
	key := sha256.Sum256([]byte(scope + "\x00" + session + "\x00" + prompt))
	for k, until := range p.seen {
		if !now.Before(until) {
			delete(p.seen, k)
		}
	}
	if _, exists := p.seen[key]; exists || len(p.seen) >= 1024 {
		return false
	}
	p.seen[key] = now.Add(16 * time.Minute)
	return true
}

type predictionFrame struct {
	Turn     int64             `json:"turn"`
	Records  []json.RawMessage `json:"records"`
	Thinking string            `json:"thinking,omitempty"`
	prompt   string
	digest   [32]byte
}

// Replay raw context events; never reconstruct history from exported text or
// copy profile/tool/plugin configuration out of an untrusted conversation.
func predictionHistory(data []byte, alias string, now time.Time) (predictionFrame, error) {
	var f predictionFrame
	if len(data) == 0 || len(data) > conversationRecordsMaxBytes || data[len(data)-1] != '\n' || !utf8.Valid(data) {
		return f, errPredictionUnavailable
	}
	var used string
	var ended, completed bool
	digest := sha256.New()
	undo := predictionUndo{branch: "main", seen: map[string]bool{"main": true}}
	lineNo := 0
	for line := range bytes.Lines(data) {
		lineNo++
		// Renderer and tool metadata use different types for time and turnId.
		// Decode the kernel schema only for the records it actually owns.
		var header struct{ Type string }
		if len(line) > conversationMaxLineBytes || json.Unmarshal(line, &header) != nil || header.Type == "" {
			return f, errPredictionUnavailable
		}
		if header.Type != "daimon.conversation.inlineUi.versions" {
			digest.Write(line)
		}
		if undo.waiting != "" || header.Type == "agent.switched" || header.Type == "context.undo" || header.Type == "context.undone" {
			if !undo.apply(&f, lineNo, line) {
				return f, predictionFailure("undo_error")
			}
			f.prompt, used, ended, completed = "", "", false, false
			continue
		}
		switch header.Type {
		case "profile.bind", "config.update", "usage.record", "turn.prompt", "turn.ended", "prompt.completed", "turn.steer", "turn.cancel":
		default:
			if !strings.HasPrefix(header.Type, "context.") {
				continue
			}
		}
		var r predictionRecord
		if json.Unmarshal(line, &r) != nil {
			return f, errPredictionUnavailable
		}
		switch r.Type {
		case "profile.bind", "config.update":
			last := undo.binding()
			undo.bindings = append(undo.bindings, predictionBinding{
				line: lineNo, model: firstNonEmpty(r.ModelAlias, last.model),
				thinking: firstNonEmpty(r.ThinkingEffort, r.ThinkingLevel, last.thinking),
			})
			continue
		case "usage.record":
			if r.UsageScope == "prediction" {
				return f, errPredictionUnavailable
			}
			if r.UsageScope == "turn" || r.UsageScope == "step" {
				used = r.Model
			}
			continue
		case "turn.prompt":
			if r.TurnID == nil || *r.TurnID < 0 || *r.TurnID > 1<<53-1 {
				return f, errPredictionUnavailable
			}
			f.Turn, f.prompt, used, ended, completed = *r.TurnID, r.PromptID, "", false, false
			if r.Origin.Kind != "user" {
				f.prompt = ""
			}
		case "turn.ended":
			age := now.Sub(time.UnixMilli(r.Time))
			ended = r.Reason == "completed" && r.TurnID != nil && *r.TurnID == f.Turn && age >= -time.Second && age <= 15*time.Minute
		case "prompt.completed":
			completed = ended && r.Reason == "completed" && r.PromptID == f.prompt
		case "context.append_message", "context.append_loop_event", "context.apply_compaction", "context.clear", "turn.steer", "turn.cancel":
			ended, completed = false, false
		default:
			if strings.HasPrefix(r.Type, "context.") {
				return f, predictionFailure("history_error")
			}
			continue
		}
		if r.AgentID != "main" {
			return f, errPredictionUnavailable
		}
		undo.add(r, lineNo)
		f.Records = append(f.Records, json.RawMessage(bytes.TrimSpace(line)))
	}
	binding := undo.binding()
	f.Thinking = binding.thinking
	if !ended || !completed || f.prompt == "" || alias == "" || alias != binding.model || alias != used {
		return f, errPredictionUnavailable
	}
	digest.Sum(f.digest[:0])
	return f, nil
}

func predictionSource(ctx context.Context, store conversationStore, key, session, alias string) (string, error) {
	if key == "" || len(key) > 4096 || session == "" || len(session) > 256 || strings.ContainsAny(session, `/\:`) || session == "." || session == ".." || store.hasPendingJournal() {
		return "", errPredictionUnavailable
	}
	result, err := store.run(ctx, conversationSQLiteRequest{Operation: "list", ConversationKeys: []string{key}, Limit: 2})
	if err != nil || len(result.Conversations) != 1 {
		return "", errPredictionUnavailable
	}
	row := result.Conversations[0]
	if row.ConversationKey != key || row.KernelSessionID != session || row.ModelAlias != "" && row.ModelAlias != alias {
		return "", errPredictionUnavailable
	}
	root := filepath.Join(store.home, "runtime", "kimi-code", "home", "sessions")
	dir := row.KernelSessionDir
	if filepath.Dir(filepath.Dir(dir)) != root || filepath.Base(dir) != session || row.KernelRecordsPath != filepath.Join(dir, "agents", "main", "wire.jsonl") {
		return "", errPredictionUnavailable
	}
	return row.KernelRecordsPath, nil
}

func readPredictionHistory(path, alias string) (predictionFrame, error) {
	file, err := openConversationRecordsFile(path)
	if err != nil {
		return predictionFrame{}, errPredictionUnavailable
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, conversationRecordsMaxBytes+1))
	if err != nil {
		return predictionFrame{}, errPredictionUnavailable
	}
	return predictionHistory(data, alias, time.Now())
}

func readPredictionFrameWithRetry(ctx context.Context, budget time.Duration, read func() (string, predictionFrame, error)) (string, predictionFrame, error) {
	deadline := time.Now().Add(budget)
	var lastErr error
	for {
		path, frame, err := read()
		if err == nil {
			return path, frame, nil
		}
		lastErr = err
		if _, permanent := err.(predictionFailure); permanent || time.Now().After(deadline) || ctx.Err() != nil {
			return "", predictionFrame{}, lastErr
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", predictionFrame{}, lastErr
		case <-timer.C:
		}
	}
}

func (c *Controller) predictPrompt(ctx context.Context, key, sessionID, model string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	s := c.Settings()
	if !s.PromptPrediction || !c.PredictionAvailable() {
		return "", errPredictionUnavailable
	}
	rt, ok := resolvePredictionRuntime(s.Installation)
	if !ok {
		return "", errPredictionUnavailable
	}
	store, err := c.conversationStore()
	if err != nil {
		return "", errPredictionUnavailable
	}
	store.nodePath = rt.node.path
	if rt.node.electron {
		store.nodePath = ""
	}
	source, frame, err := readPredictionFrameWithRetry(ctx, 4*time.Second, func() (string, predictionFrame, error) {
		path, err := predictionSource(ctx, store, key, sessionID, model)
		if err != nil {
			return "", predictionFrame{}, err
		}
		f, err := readPredictionHistory(path, model)
		if err != nil {
			return "", predictionFrame{}, err
		}
		return path, f, nil
	})
	if err != nil {
		if failure, ok := err.(predictionFailure); ok {
			return "", failure
		}
		return "", predictionFailure("history_error")
	}
	route, err := readPredictionRoute(store.home, s.AccountScope, model)
	if err != nil {
		return "", predictionFailure("model_error")
	}
	if !c.predictionTurns.reserve(route.scope, sessionID, frame.prompt, time.Now()) {
		return "", predictionFailure("cancelled")
	}
	current := func() bool {
		if ctx.Err() != nil || !c.Settings().PromptPrediction || !predictionConsentAllows(c) || !c.PredictionAvailable() || c.Settings().Installation != s.Installation {
			return false
		}
		home, err := c.WorkHome()
		if err != nil || home != store.home {
			return false
		}
		path, err := predictionSource(ctx, store, key, sessionID, model)
		if err != nil || path != source {
			return false
		}
		latest, err := readPredictionHistory(source, model)
		if err != nil || frame.digest != latest.digest {
			return false
		}
		check, err := readPredictionRoute(home, s.AccountScope, model)
		return err == nil && check == route && ctx.Err() == nil
	}
	if rt.kernel == "" {
		kernel, kerr := preparePredictionKernel(s.StateDir, s.Installation)
		if kerr != nil {
			log.Print("prediction: kernel prepare failed")
			return "", predictionFailure("runtime_error")
		}
		rt.kernel = kernel
	}
	if runtime.GOOS == "windows" {
		rt.profile, rt.home = s.UserDataDir, store.home
		rt.resources = filepath.Join(filepath.Dir(s.Installation.Archive), "resources")
	}
	text, err := runPrediction(ctx, s.StateDir, rt, route, frame, current)
	if err != nil {
		return "", err
	}
	if !current() {
		log.Print("prediction: result expired")
		return "", predictionFailure("cancelled")
	}
	return text, nil
}
