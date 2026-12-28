package kimi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var errPredictionUnavailable = errors.New("prediction_unavailable")

type predictionFailure string

func (predictionFailure) Error() string { return errPredictionUnavailable.Error() }
func (predictionFailure) Unwrap() error { return errPredictionUnavailable }

// The service is private. Merely finding it in the shared kernel does not
// establish that Work still lacks a caller. Only enable audited host builds.
const (
	predictionVersion = "3.2.35"
)

var predictionKernelHashes = map[string]string{
	"darwin":  "43685769178e581f25012c8456b02be0c082d2ffa9c35221cfa0949f19c1e632",
	"windows": "92af6143b19b2b7b23788d7437ab0a86394647f5f6db03c5a5350da1dedacb1e",
}

var predictionHostDigests = map[string]map[string]string{
	"darwin": {
		EntryPath:                                          "9eecd67d13cd20c9eb4b3c286e3140b74fc030bae2d903d70e7018f73ad96833",
		"out/preload/preload-kimi-agent.mjs":               "239b7b0b83935a11ce99aa856dfb54486cb2795a764164f3d9298ef15bf5dc77",
		"out/renderer/kimi-agent.html":                     "84dcd65a3c8c5daa478b4d788d1314a1adfabf9200bd8f10bedf1ba90c626c61",
		"out/renderer/assets/ConversationView-DpKeRH7m.js": "18a78bc6740ed764555cefd3d44afb81ed6c9d0efda8f57f96b1159239b16aed",
	},
	"windows": {
		EntryPath:                                          "9acbe78ff605947f66c7169234c02b2d223876cf49696d9c46bb313077111d08",
		"out/preload/preload-kimi-agent.mjs":               "2b6f432e3db571342048985b7d70f0143afd737be09ebb129b9f3f86951fb0d4",
		"out/renderer/kimi-agent.html":                     "93774a4bfcb05b7590ff14e5c47a55a6e48ba78a57d39565794c332645cca203",
		"out/renderer/assets/ConversationView-B0QnDjde.js": "fb5a405ca859d5ac3c131a520e064b2ba9edd7d63c1dcf9055ba760077dd26df",
	},
}

var predictionHostCache fileCache[bool]

func predictionHostSupported(archive string) bool {
	digests := predictionHostDigests[runtime.GOOS]
	if len(digests) == 0 {
		return false
	}
	info, err := os.Lstat(archive)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if ok, found := predictionHostCache.get(archive, info); found {
		return ok
	}
	a, err := openAsar(archive)
	if err != nil {
		return false
	}
	defer a.file.Close()
	ok := archivePackageVersion(a) == predictionVersion
	for name, digest := range digests {
		data, err := a.readEntryLimit(name, 16<<20)
		if err != nil || sha256Hex(data) != digest {
			ok = false
			break
		}
	}
	if current, err := os.Lstat(archive); err != nil || !sameSnapshot(info, current) {
		return false
	}
	predictionHostCache.put(archive, info, ok)
	return ok
}

type predictionRuntime struct {
	node                     conversationNodeCandidate
	kernel                   string
	profile, home, resources string
}

func resolvePredictionRuntime(install Installation) (predictionRuntime, bool) {
	if install.Version != predictionVersion || !filepath.IsAbs(install.Archive) || !predictionHostSupported(install.Archive) {
		return predictionRuntime{}, false
	}
	wantKernel := predictionKernelHashes[runtime.GOOS]
	if wantKernel == "" {
		return predictionRuntime{}, false
	}
	resources := filepath.Join(filepath.Dir(install.Archive), "resources")
	key, ok := capabilityBundleKey(resources, install.Version)
	if !ok {
		return predictionRuntime{}, false
	}
	ProbeWorkCapabilities(install)
	capabilityCache.RLock()
	snapshot := capabilityCache.entries[resources]
	capabilityCache.RUnlock()
	if snapshot.key != key || snapshot.value.State != "inspected" || hex.EncodeToString(snapshot.digest[:]) != wantKernel {
		return predictionRuntime{}, false
	}
	kernel := filepath.Join(resources, "daimon-bundle", filepath.FromSlash(capabilityKernel))
	if st, err := os.Lstat(kernel); err != nil || !st.Mode().IsRegular() {
		kernel = ""
	}
	for _, node := range bundledConversationNodes(install, runtime.GOOS) {
		if info, err := os.Lstat(node.path); err == nil && info.Mode().IsRegular() {
			return predictionRuntime{node: node, kernel: kernel}, true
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
	if s.Installation.Version != predictionVersion {
		version := s.Installation.Version
		if version == "" {
			version = "未识别"
		}
		return "当前已适配 Kimi Work " + predictionVersion + "，本机版本为 " + version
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
