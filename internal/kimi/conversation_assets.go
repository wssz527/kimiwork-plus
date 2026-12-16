package kimi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	conversationRecordsMaxBytes = 16 << 20 // 16 MiB per wire.jsonl file
	conversationMaxLineBytes    = 4 << 20  // reject unusually large records before decoding
	conversationSnippetMaxRunes = 160
	defaultBodySearchLimit      = 50
	maxExportFilenameRunes      = 80
	maxSaveCollisionAttempts    = 1000
	workspaceOpenTimeout        = 15 * time.Second
)

// At most this many searches/exports read wire records at the same time across
// the whole process, so a burst of requests cannot fan out into unbounded scans.
var conversationScanSlots = make(chan struct{}, 2)

// acquireConversationSlot reserves one scan slot, waiting only while ctx allows.
func acquireConversationSlot(ctx context.Context) (func(), error) {
	select {
	case conversationScanSlots <- struct{}{}:
		return func() { <-conversationScanSlots }, nil
	default:
	}
	select {
	case conversationScanSlots <- struct{}{}:
		return func() { <-conversationScanSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ConversationBodyMatch is one full-text search hit across a conversation's wire records.
type ConversationBodyMatch struct {
	ConversationKey string `json:"conversationKey"`
	Snippet         string `json:"snippet"`
	MatchCount      int    `json:"matchCount"`
}

// ConversationExportOptions controls clean Markdown / single-file HTML export.
type ConversationExportOptions struct {
	Format          string `json:"format"`
	IncludeThinking bool   `json:"includeThinking"`
	IncludeTools    bool   `json:"includeTools"`
	RedactSecrets   bool   `json:"redactSecrets"`
}

// ConversationExportResult carries the rendered export payload and metadata.
type ConversationExportResult struct {
	Format        string `json:"format"`
	SuggestedName string `json:"suggestedName"`
	Content       string `json:"content"`
	TurnCount     int    `json:"turnCount"`
	RedactedCount int    `json:"redactedCount,omitempty"`
}

type conversationToolCall struct {
	Name    string
	Summary string
}

type conversationTurn struct {
	PromptID       string
	UserText       string
	Thinking       []string
	Tools          []conversationToolCall
	AssistantTexts []string
}

var (
	redactJWTPattern        = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}(?:\.[A-Za-z0-9_-]+)?`)
	redactBearerPattern     = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._-]{12,}`)
	redactSKPattern         = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}`)
	redactNamedKeyPattern   = regexp.MustCompile(`(?i)\b([A-Za-z0-9_-]*_key)(\s*=\s*)(["']?)([^\s"'` + "`" + `,;&)}]+)(["']?)`)
	redactJSONKeyPattern    = regexp.MustCompile(`(?i)("[a-z0-9_.-]*(?:api_?key|token|secret|password|passphrase|authorization|credential)"\s*:\s*")((?:[^"\\]|\\.)+)(")`)
	redactURLCredsPattern   = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]{1,15}://)[^\s/@]+@`)
	redactUnixHomePattern   = regexp.MustCompile(`/(?:Users|home)/[^/\r\n"'<>` + "`" + `]+`)
	redactWinHomePattern    = regexp.MustCompile(`(?i)[A-Z]:[\\/]Users[\\/][^\\/:*?"<>|\r\n]+`)
	filenameUnsafeChars     = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f\x7f]+`)
	fencedCodeLangSanitizer = regexp.MustCompile(`[^A-Za-z0-9_+#.-]+`)
	injectedReminderPattern = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	leadingSystemPattern    = regexp.MustCompile(`(?s)^\s*<system>.*?</system>\s*`)
)

// FormatConversationAgentReference returns a self-contained plain-text locator
// (without creating extra files on disk) that another Agent (Kimi Code, Codex,
// Claude Code, Antigravity, or another Kimi Work session) can immediately use
// to find and parse this Kimi Work conversation.
func FormatConversationAgentReference(conv WorkConversation) string {
	title := strings.TrimSpace(conv.Title)
	if title == "" {
		title = "未命名会话"
	}
	kernelID := strings.TrimSpace(conv.KernelSessionID)
	logicalID := strings.TrimSpace(conv.ConversationID)
	if logicalID == "" {
		logicalID = strings.TrimSpace(conv.ConversationKey)
	}
	primaryID := kernelID
	if primaryID == "" {
		primaryID = logicalID
	}
	workspace := strings.TrimSpace(conv.WorkspacePath)
	recordsPath := strings.TrimSpace(conv.KernelRecordsPath)
	if primaryID == "" && workspace == "" && recordsPath == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("Kimi Work 会话：")
	b.WriteString(title)
	if primaryID != "" {
		b.WriteString("\n- 会话 ID：")
		b.WriteString(primaryID)
		if kernelID != "" && logicalID != "" && logicalID != kernelID {
			b.WriteString("（逻辑 ID：")
			b.WriteString(logicalID)
			b.WriteString("）")
		}
	}
	if workspace != "" {
		b.WriteString("\n- 工作目录：")
		b.WriteString(workspace)
	}
	if recordsPath != "" {
		b.WriteString("\n- 记录文件：")
		b.WriteString(recordsPath)
		b.WriteString("\n读取提示：这是 Kimi Work 的 JSONL 事件日志（开头包含大量工具定义，请勿整文件直读）；请按行过滤 type 为 turn.prompt、prompt.steered、agent.message.appended 或 context.append_loop_event（event.type==\"content.part\"）的记录读取对话内容。")
	}
	return b.String()
}

func stripInjectedSystemBlocks(text string) string {
	cleaned := strings.TrimSpace(text)
	if cleaned == "" {
		return ""
	}
	if strings.Contains(cleaned, "<system-reminder>") {
		cleaned = strings.TrimSpace(injectedReminderPattern.ReplaceAllString(cleaned, ""))
	}
	for strings.HasPrefix(cleaned, "<system>") {
		next := leadingSystemPattern.ReplaceAllString(cleaned, "")
		if next == cleaned {
			break
		}
		cleaned = strings.TrimSpace(next)
	}
	return cleaned
}

// SearchConversationBodies performs on-demand, read-only full-text search across
// each conversation's wire.jsonl body (user prompts and assistant replies only).
// It never writes to disk and never logs content.
func SearchConversationBodies(ctx context.Context, conversations []WorkConversation, query string, limit int) ([]ConversationBodyMatch, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return []ConversationBodyMatch{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultBodySearchLimit
	}
	lowerQuery := strings.ToLower(trimmed)
	queryRunes := lowerRunes(trimmed)
	if len(queryRunes) == 0 {
		return []ConversationBodyMatch{}, nil
	}

	release, err := acquireConversationSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	matches := make([]ConversationBodyMatch, 0)
	for _, conv := range conversations {
		if err := ctx.Err(); err != nil {
			return matches, err
		}
		if conv.KernelRecordsPath == "" || !isAbsPath(conv.KernelRecordsPath) {
			continue
		}
		turns, err := readConversationTurns(ctx, conv.KernelRecordsPath)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return matches, err
			}
			continue
		}
		totalCount := 0
		snippet := ""
		for _, turn := range turns {
			for _, segment := range turnSearchSegments(turn) {
				count, candidate := matchSegment(segment, lowerQuery, queryRunes)
				if count > 0 {
					totalCount += count
					if snippet == "" {
						snippet = candidate
					}
				}
			}
		}
		if totalCount > 0 {
			matches = append(matches, ConversationBodyMatch{
				ConversationKey: conv.ConversationKey,
				Snippet:         snippet,
				MatchCount:      totalCount,
			})
			if len(matches) >= limit {
				break
			}
		}
	}
	return matches, nil
}

// ExportConversation parses a conversation's wire.jsonl into clean Markdown or
// self-contained, XSS-safe single-file HTML. ctx bounds the whole export; a
// cancelled request never keeps scanning.
func ExportConversation(ctx context.Context, conv WorkConversation, opts ConversationExportOptions) (ConversationExportResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ConversationExportResult{}, err
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = "markdown"
	}
	if format != "markdown" && format != "html" {
		return ConversationExportResult{}, errors.New("invalid_export_format")
	}
	if conv.KernelRecordsPath == "" {
		return ConversationExportResult{}, errors.New("conversation_records_missing")
	}
	release, err := acquireConversationSlot(ctx)
	if err != nil {
		return ConversationExportResult{}, err
	}
	defer release()
	turns, readErr := readConversationTurns(ctx, conv.KernelRecordsPath)
	if readErr != nil {
		return ConversationExportResult{}, readErr
	}

	title := strings.TrimSpace(conv.Title)
	if title == "" {
		if len(turns) > 0 && strings.TrimSpace(turns[0].UserText) != "" {
			title = truncateRunes(collapseWhitespace(turns[0].UserText), 60)
		} else if conv.ConversationKey != "" {
			title = conv.ConversationKey
		} else {
			title = "会话记录"
		}
	}
	workspace := conv.WorkspacePath
	redactedCount := 0
	if opts.RedactSecrets {
		var count int
		title, count = redactText(title)
		redactedCount += count
		workspace, count = redactText(workspace)
		redactedCount += count
		conv.ConversationKey, count = redactText(conv.ConversationKey)
		redactedCount += count
		conv.ModelAlias, count = redactText(conv.ModelAlias)
		redactedCount += count
		for i := range turns {
			if err := ctx.Err(); err != nil {
				return ConversationExportResult{}, err
			}
			turns[i].UserText, count = redactText(turns[i].UserText)
			redactedCount += count
			for j := range turns[i].Thinking {
				turns[i].Thinking[j], count = redactText(turns[i].Thinking[j])
				redactedCount += count
			}
			for j := range turns[i].Tools {
				turns[i].Tools[j].Name, count = redactText(turns[i].Tools[j].Name)
				redactedCount += count
				turns[i].Tools[j].Summary, count = redactText(turns[i].Tools[j].Summary)
				redactedCount += count
			}
			for j := range turns[i].AssistantTexts {
				turns[i].AssistantTexts[j], count = redactText(turns[i].AssistantTexts[j])
				redactedCount += count
			}
		}
	}

	ext := ".md"
	var content string
	if format == "html" {
		ext = ".html"
		content = renderConversationHTML(title, conv, workspace, turns, opts)
	} else {
		content = renderConversationMarkdown(title, conv, workspace, turns, opts)
	}

	if err := ctx.Err(); err != nil {
		return ConversationExportResult{}, err
	}
	return ConversationExportResult{
		Format:        format,
		SuggestedName: sanitizeExportFileName(title, ext),
		Content:       content,
		TurnCount:     len(turns),
		RedactedCount: redactedCount,
	}, nil
}

// SaveExportFile writes exported content into dir safely, blocking path
// traversal and symlinks while auto-numbering on name collisions.
func SaveExportFile(dir, suggestedName, content string) (string, error) {
	if dir == "" || !isAbsPath(dir) {
		return "", errors.New("invalid_export_directory")
	}
	dirInfo, err := lstatPath(dir)
	if err != nil {
		if isNotExist(err) {
			return "", errors.New("export_directory_missing")
		}
		return "", errors.New("export_directory_unavailable")
	}
	if dirInfo.isSymlink || !dirInfo.isDir {
		return "", errors.New("invalid_export_directory")
	}
	cleanDir := filepath.Clean(dir)
	cleanName := sanitizeExportFileName(suggestedName, "")
	ext := filepath.Ext(cleanName)
	stem := strings.TrimSuffix(cleanName, ext)
	if stem == "" {
		stem = "conversation-export"
	}

	for attempt := 1; attempt <= maxSaveCollisionAttempts; attempt++ {
		name := cleanName
		if attempt > 1 {
			name = fmt.Sprintf("%s-%d%s", stem, attempt, ext)
		}
		candidate := filepath.Join(cleanDir, name)
		if !pathWithinDir(candidate, cleanDir) || filepath.Dir(candidate) != cleanDir {
			return "", errors.New("invalid_export_filename")
		}
		file, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		_, writeErr := io.WriteString(file, content)
		syncErr := file.Sync()
		closeErr := file.Close()
		if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
			_ = os.Remove(candidate)
			return "", err
		}
		return candidate, nil
	}
	return "", errors.New("export_filename_exhausted")
}

// OpenWorkspaceDirectory opens an existing non-symlink absolute directory in
// the OS file manager. The launch is bounded: the command must exit within
// workspaceOpenTimeout and report success, so an HTTP request can confirm the
// result instead of orphaning a child that dies with the request context.
func OpenWorkspaceDirectory(ctx context.Context, workspacePath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateWorkspaceDirectoryPath(workspacePath); err != nil {
		return err
	}
	linfo, err := os.Lstat(workspacePath)
	if err != nil {
		if isNotExist(err) {
			return errors.New("workspace_directory_missing")
		}
		return errors.New("workspace_directory_unavailable")
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("workspace_path_symlink")
	}
	sinfo, err := os.Stat(workspacePath)
	if err != nil {
		return errors.New("workspace_directory_unavailable")
	}
	if !sinfo.IsDir() {
		return errors.New("workspace_not_directory")
	}
	clean := filepath.Clean(workspacePath)
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return errors.New("workspace_directory_unavailable")
	}
	if err = validateWorkspaceDirectoryPath(resolved); err != nil {
		return err
	}
	name, args := openWorkspaceCommand(runtime.GOOS, clean)
	if runtime.GOOS == "windows" {
		// explorer.exe returns a nonzero exit code for perfectly ordinary opens
		// and may already be running, so launching it stays fire-and-forget.
		cmd := execCommandContext(context.WithoutCancel(ctx), name, args...)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workspaceOpenTimeout)
	defer cancel()
	cmd := execCommandContext(runCtx, name, args...)
	err = cmd.Run()
	if err != nil {
		if runCtx.Err() != nil {
			return errors.New("workspace_open_timeout")
		}
		return errors.New("workspace_open_failed")
	}
	return nil
}

// validateWorkspaceDirectoryPath rejects traversal, Windows UNC and device
// paths, and macOS app bundles before any filesystem access.
func validateWorkspaceDirectoryPath(workspacePath string) error {
	if workspacePath == "" || strings.ContainsRune(workspacePath, 0) || !isAbsPath(workspacePath) {
		return errors.New("invalid_workspace_path")
	}
	if strings.HasPrefix(workspacePath, `\\`) || strings.HasPrefix(workspacePath, "//") || hasParentComponent(workspacePath) {
		return errors.New("invalid_workspace_path")
	}
	if runtime.GOOS == "windows" {

		volume := filepath.VolumeName(workspacePath)
		if len(volume) < 2 || strings.ToUpper(volume[:1]) < "A" || strings.ToUpper(volume[:1]) > "Z" {
			return errors.New("invalid_workspace_path")
		}
		rest := workspacePath[len(volume):]
		if rest != "" && (strings.HasPrefix(rest, ".\\") || strings.HasPrefix(rest, "./") ||
			(len(rest) >= 2 && rest[1] == ':')) {
			return errors.New("invalid_workspace_path")
		}
		segments := strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' })
		for _, segment := range segments {
			if isWindowsReservedName(segment) {
				return errors.New("invalid_workspace_path")
			}
		}
	}
	for _, segment := range strings.FieldsFunc(workspacePath, func(r rune) bool { return r == '/' || r == '\\' }) {
		if strings.HasSuffix(strings.ToLower(segment), ".app") {
			return errors.New("workspace_path_app_bundle")
		}
	}
	return nil
}

func isWindowsReservedName(segment string) bool {
	stem := segment
	if idx := strings.IndexByte(stem, '.'); idx >= 0 {
		stem = stem[:idx]
	}
	if stem == "" {
		return false
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

func openWorkspaceCommand(goos, dir string) (string, []string) {
	switch goos {
	case "darwin":
		return "/usr/bin/open", []string{dir}
	case "windows":
		return "explorer", []string{dir}
	default:
		return "xdg-open", []string{dir}
	}
}

// ---------------------------------------------------------------------------
// safe wire.jsonl reader & parser

func openConversationRecordsFile(path string) (*os.File, error) {
	if err := validateRecordsPath(path); err != nil {
		return nil, err
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		if isNotExist(err) {
			return nil, errors.New("conversation_records_missing")
		}
		return nil, errors.New("conversation_records_unavailable")
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, errors.New("conversation_records_unsafe")
	}
	// Every directory component must be a real directory, not a symlink that
	// quietly retargets the session tree.
	dir := filepath.Dir(path)
	for dir != filepath.Dir(dir) {
		dinfo, err := os.Lstat(dir)
		if err != nil || dinfo.Mode()&os.ModeSymlink != 0 || !dinfo.IsDir() {
			return nil, errors.New("conversation_records_unsafe")
		}
		dir = filepath.Dir(dir)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("conversation_records_unavailable")
	}
	finfo, err := file.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = file.Close()
		return nil, errors.New("conversation_records_unsafe")
	}
	return file, nil
}

func hasParentComponent(path string) bool {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return true
		}
	}
	return false
}

func validateRecordsPath(path string) error {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") || hasParentComponent(path) || filepath.Base(path) != "wire.jsonl" {
		return errors.New("conversation_records_unsafe")
	}
	return nil
}

func readConversationTurns(ctx context.Context, recordsPath string) ([]conversationTurn, error) {
	file, err := openConversationRecordsFile(recordsPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.New("conversation_records_unavailable")
	}
	if info.Size() > conversationRecordsMaxBytes {
		return nil, errors.New("conversation_records_too_large")
	}
	reader := &io.LimitedReader{R: file, N: conversationRecordsMaxBytes + 1}
	turns, err := parseConversationTurns(ctx, reader)
	if reader.N == 0 {
		return nil, errors.New("conversation_records_too_large")
	}
	return turns, err
}

var relevantRecordMarkers = [][]byte{
	[]byte(`"turn.prompt"`),
	[]byte(`"prompt.steered"`),
	[]byte(`"context.append_message"`),
	[]byte(`"context.append_loop_event"`),
	[]byte(`"agent.message.appended"`),
	[]byte(`"prompt.completed"`),
	[]byte(`"turn.ended"`),
}

func isRelevantRecordLine(line []byte) bool {
	for _, marker := range relevantRecordMarkers {
		if bytes.Contains(line, marker) {
			return true
		}
	}
	return false
}

func parseConversationTurns(ctx context.Context, r io.Reader) ([]conversationTurn, error) {
	reader := bufio.NewReaderSize(r, 64*1024)
	var turns []conversationTurn
	ensureTurn := func() *conversationTurn {
		if len(turns) == 0 {
			turns = append(turns, conversationTurn{})
		}
		return &turns[len(turns)-1]
	}

	lineNum := 0
	for {
		if lineNum&63 == 0 {
			if err := ctx.Err(); err != nil {
				return turns, err
			}
		}
		lineNum++
		raw, truncated, err := readWireLine(reader)
		if truncated {
			return nil, errors.New("conversation_records_too_large")
		}
		if len(raw) > 0 {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) > 0 && trimmed[0] == '{' && isRelevantRecordLine(trimmed) {
				var record map[string]any
				if json.Unmarshal(trimmed, &record) == nil {
					applyWireRecord(record, &turns, ensureTurn)
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return turns, err
		}
	}
	return turns, nil
}

func readWireLine(reader *bufio.Reader) ([]byte, bool, error) {
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(line)+len(chunk) > conversationMaxLineBytes {
			return nil, true, nil
		}
		if len(line) == 0 && err != bufio.ErrBufferFull {
			return chunk, false, err
		}
		line = append(line, chunk...)
		if err != bufio.ErrBufferFull {
			return line, false, err
		}
	}
}

func applyWireRecord(record map[string]any, turns *[]conversationTurn, ensureTurn func() *conversationTurn) {
	kind, _ := record["type"].(string)
	switch kind {
	case "turn.prompt":
		text := extractFlexibleText(record["input"])
		if text == "" {
			text = firstNonEmpty(
				extractFlexibleText(record["text"]),
				extractFlexibleText(record["prompt"]),
				extractFlexibleText(record["content"]),
			)
		}
		text = stripInjectedSystemBlocks(text)
		if text == "" {
			return
		}
		promptID, _ := record["promptId"].(string)
		*turns = append(*turns, conversationTurn{PromptID: promptID, UserText: text})

	case "prompt.steered":
		text := firstNonEmpty(
			extractFlexibleText(record["content"]),
			extractFlexibleText(record["text"]),
			extractFlexibleText(record["input"]),
		)
		text = stripInjectedSystemBlocks(text)
		if text == "" {
			return
		}
		*turns = append(*turns, conversationTurn{UserText: text})

	case "context.append_message":
		msg, ok := record["message"].(map[string]any)
		if !ok {
			return
		}
		applyMessageRecord(msg, turns, ensureTurn)

	case "agent.message.appended":
		outer, ok := record["message"].(map[string]any)
		if !ok {
			return
		}
		msg, ok := outer["message"].(map[string]any)
		if !ok {
			msg = outer
		}
		applyMessageRecord(msg, turns, ensureTurn)

	case "context.append_loop_event":
		event, ok := record["event"].(map[string]any)
		if !ok {
			return
		}
		eventType, _ := event["type"].(string)
		switch eventType {
		case "content.part":
			part, ok := event["part"].(map[string]any)
			if !ok {
				return
			}
			turn := ensureTurn()
			partType, _ := part["type"].(string)
			switch partType {
			case "think", "thinking", "reasoning":
				text := firstNonEmpty(
					extractFlexibleText(part["think"]),
					extractFlexibleText(part["thinking"]),
					extractFlexibleText(part["text"]),
					extractFlexibleText(part["content"]),
				)
				if text != "" {
					turn.Thinking = append(turn.Thinking, text)
				}
			case "text", "output_text", "":
				text := firstNonEmpty(
					extractFlexibleText(part["text"]),
					extractFlexibleText(part["content"]),
				)
				if text != "" {
					turn.AssistantTexts = append(turn.AssistantTexts, text)
				}
			}

		case "tool.call":
			if call, ok := extractToolCallFromMap(event); ok {
				turn := ensureTurn()
				turn.Tools = append(turn.Tools, call)
			}

		case "step.begin", "step.end", "tool.result":
			// Non-conversation metadata or raw tool output; never leak into body/export.
			return

		default:
			// Fallback for simplified/alternative loop event shapes carrying direct text/content.
			text := firstNonEmpty(
				extractFlexibleText(event["text"]),
				extractFlexibleText(event["content"]),
				extractFlexibleText(event["message"]),
			)
			if text != "" {
				turn := ensureTurn()
				appendUniqueText(&turn.AssistantTexts, text)
			}
		}

	case "prompt.completed", "turn.ended":
		text := firstNonEmpty(
			extractFlexibleText(record["text"]),
			extractFlexibleText(record["output"]),
			extractFlexibleText(record["content"]),
			extractFlexibleText(record["response"]),
			extractFlexibleText(record["result"]),
			extractFlexibleText(record["message"]),
		)
		if text != "" {
			turn := ensureTurn()
			appendUniqueText(&turn.AssistantTexts, text)
		}
	}
}

func applyMessageRecord(msg map[string]any, turns *[]conversationTurn, ensureTurn func() *conversationTurn) {
	role, _ := msg["role"].(string)
	switch role {
	case "user":
		text := extractFlexibleText(msg["content"])
		if text == "" {
			text = extractFlexibleText(msg["text"])
		}
		text = stripInjectedSystemBlocks(text)
		if text == "" {
			return
		}
		msgID, _ := msg["id"].(string)
		if len(*turns) > 0 {
			last := &(*turns)[len(*turns)-1]
			if (msgID != "" && last.PromptID == msgID) ||
				(last.UserText == text && len(last.AssistantTexts) == 0 && len(last.Thinking) == 0 && len(last.Tools) == 0) {
				return
			}
		}
		*turns = append(*turns, conversationTurn{PromptID: msgID, UserText: text})

	case "assistant":
		turn := ensureTurn()
		thinks, texts := extractContentParts(msg["content"])
		for _, t := range thinks {
			appendUniqueText(&turn.Thinking, t)
		}
		for _, t := range texts {
			appendUniqueText(&turn.AssistantTexts, t)
		}
		if rawCalls, ok := msg["toolCalls"].([]any); ok {
			for _, item := range rawCalls {
				if call, ok := extractToolCallFromMap(item); ok {
					appendUniqueToolCall(&turn.Tools, call)
				}
			}
		}
	}
}

func appendUniqueToolCall(list *[]conversationToolCall, call conversationToolCall) {
	if len(*list) > 0 {
		last := (*list)[len(*list)-1]
		if last.Name == call.Name && last.Summary == call.Summary {
			return
		}
	}
	*list = append(*list, call)
}

func appendUniqueText(list *[]string, value string) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return
	}
	if len(*list) > 0 && strings.TrimSpace((*list)[len(*list)-1]) == trimmed {
		return
	}
	*list = append(*list, value)
}

func extractContentParts(raw any) (thinks []string, texts []string) {
	switch typed := raw.(type) {
	case string:
		if s := strings.TrimSpace(typed); s != "" {
			texts = append(texts, typed)
		}
	case []any:
		for _, elem := range typed {
			obj, ok := elem.(map[string]any)
			if !ok {
				if s := extractFlexibleText(elem); s != "" {
					texts = append(texts, s)
				}
				continue
			}
			partType, _ := obj["type"].(string)
			switch partType {
			case "think", "thinking", "reasoning":
				if s := firstNonEmpty(
					extractFlexibleText(obj["think"]),
					extractFlexibleText(obj["thinking"]),
					extractFlexibleText(obj["text"]),
					extractFlexibleText(obj["content"]),
				); s != "" {
					thinks = append(thinks, s)
				}
			default:
				if s := firstNonEmpty(
					extractFlexibleText(obj["text"]),
					extractFlexibleText(obj["content"]),
				); s != "" {
					texts = append(texts, s)
				}
			}
		}
	case map[string]any:
		if s := extractFlexibleText(typed); s != "" {
			texts = append(texts, s)
		}
	}
	return thinks, texts
}

func extractFlexibleText(raw any) string {
	switch typed := raw.(type) {
	case string:
		return strings.TrimSpace(typed)
	case []any:
		var parts []string
		for _, item := range typed {
			if s := extractFlexibleText(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		partType, _ := typed["type"].(string)
		if partType == "think" || partType == "thinking" || partType == "reasoning" {
			return firstNonEmpty(
				extractFlexibleText(typed["think"]),
				extractFlexibleText(typed["thinking"]),
				extractFlexibleText(typed["text"]),
				extractFlexibleText(typed["content"]),
			)
		}
		for _, key := range []string{"text", "content", "output", "message", "value"} {
			if val, exists := typed[key]; exists {
				if s := extractFlexibleText(val); s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func extractToolCallFromMap(raw any) (conversationToolCall, bool) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return conversationToolCall{}, false
	}
	name, _ := obj["name"].(string)
	args := obj["args"]
	if fn, ok := obj["function"].(map[string]any); ok {
		if name == "" {
			name, _ = fn["name"].(string)
		}
		if args == nil {
			args = fn["arguments"]
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return conversationToolCall{}, false
	}
	summary := summarizeToolArgs(args)
	return conversationToolCall{Name: name, Summary: summary}, true
}

func summarizeToolArgs(args any) string {
	var m map[string]any
	switch typed := args.(type) {
	case map[string]any:
		m = typed
	case string:
		trimmed := strings.TrimSpace(typed)
		if strings.HasPrefix(trimmed, "{") {
			_ = json.Unmarshal([]byte(trimmed), &m)
		} else if trimmed != "" {
			return truncateRunes(collapseWhitespace(trimmed), 120)
		}
	}
	if len(m) == 0 {
		return ""
	}
	priorityKeys := []string{"path", "file_path", "filePath", "target", "directory", "cwd", "url", "pattern", "query", "skill", "description", "command"}
	for _, key := range priorityKeys {
		if val, ok := m[key]; ok {
			if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
				return truncateRunes(collapseWhitespace(s), 120)
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// search helpers

func turnSearchSegments(turn conversationTurn) []string {
	segments := make([]string, 0, 1+len(turn.AssistantTexts))
	if strings.TrimSpace(turn.UserText) != "" {
		segments = append(segments, turn.UserText)
	}
	for _, text := range turn.AssistantTexts {
		if strings.TrimSpace(text) != "" {
			segments = append(segments, text)
		}
	}
	return segments
}

func lowerRunes(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		out = append(out, unicode.ToLower(r))
	}
	return out
}

func matchSegment(segment, lowerQuery string, queryRunes []rune) (int, string) {
	if !strings.Contains(strings.ToLower(segment), lowerQuery) {
		return 0, ""
	}
	origRunes := []rune(segment)
	lowRunes := make([]rune, len(origRunes))
	for i, r := range origRunes {
		lowRunes[i] = unicode.ToLower(r)
	}
	qLen := len(queryRunes)
	if qLen == 0 || len(lowRunes) < qLen {
		return 0, ""
	}
	count := 0
	firstStart := -1
	for i := 0; i <= len(lowRunes)-qLen; {
		matched := true
		for j := 0; j < qLen; j++ {
			if lowRunes[i+j] != queryRunes[j] {
				matched = false
				break
			}
		}
		if matched {
			if firstStart < 0 {
				firstStart = i
			}
			count++
			i += qLen
			continue
		}
		i++
	}
	if count == 0 {
		return 0, ""
	}
	return count, buildSnippet(origRunes, firstStart, qLen, conversationSnippetMaxRunes)
}

func buildSnippet(orig []rune, matchStart, matchLen, maxRunes int) string {
	if len(orig) == 0 {
		return ""
	}
	contextBefore := 40
	if matchLen >= maxRunes-4 {
		contextBefore = 0
	}
	start := matchStart - contextBefore
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(orig) {
		end = len(orig)
		start = end - maxRunes
		if start < 0 {
			start = 0
		}
	}
	prefix := ""
	suffix := ""
	if start > 0 {
		prefix = "…"
	}
	if end < len(orig) {
		suffix = "…"
	}
	slice := collapseWhitespace(string(orig[start:end]))
	budget := maxRunes - len([]rune(prefix)) - len([]rune(suffix))
	if budget < 1 {
		budget = maxRunes
		prefix, suffix = "", ""
	}
	runes := []rune(slice)
	if len(runes) > budget {
		runes = runes[:budget]
	}
	return prefix + string(runes) + suffix
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}

// ---------------------------------------------------------------------------
// redaction

// redactText neutralises credentials and personal paths in exported text:
// JWTs, bearer tokens, sk- keys, key=value and JSON "apiKey"-style fields,
// URL userinfo, and home-directory segments (including ones with spaces or
// non-ASCII runes, which the real user directory may contain).
func redactText(input string) (string, int) {
	if input == "" {
		return input, 0
	}
	out := input
	total := 0

	replace := func(pattern *regexp.Regexp, repl string) {
		matches := pattern.FindAllStringIndex(out, -1)
		if len(matches) == 0 {
			return
		}
		total += len(matches)
		out = pattern.ReplaceAllString(out, repl)
	}

	replace(redactJWTPattern, "[REDACTED_JWT]")
	replace(redactBearerPattern, "Bearer [REDACTED]")
	replace(redactSKPattern, "[REDACTED_KEY]")
	replace(redactNamedKeyPattern, "${1}${2}${3}[REDACTED]${5}")
	replace(redactJSONKeyPattern, `${1}[REDACTED]${3}`)
	replace(redactURLCredsPattern, `${1}[REDACTED]:[REDACTED]@`)

	if home, err := os.UserHomeDir(); err == nil {
		home = strings.TrimRight(filepath.Clean(home), `/\`)
		if len(home) > 1 {
			variants := []string{home}
			slashHome := strings.ReplaceAll(home, `\`, "/")
			if slashHome != home {
				variants = append(variants, slashHome)
			}
			for _, candidate := range variants {
				if n := strings.Count(out, candidate); n > 0 {
					out = strings.ReplaceAll(out, candidate, "~")
					total += n
				}
			}
		}
	}

	out = replaceHomeMatches(out, redactUnixHomePattern, &total)
	out = replaceHomeMatches(out, redactWinHomePattern, &total)

	return out, total
}

func isPathBoundaryByte(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', '`', ',', ';', ':', '(', '[', '{', '=', '<':
		return true
	default:
		return false
	}
}

func replaceHomeMatches(input string, pattern *regexp.Regexp, total *int) string {
	locs := pattern.FindAllStringIndex(input, -1)
	if len(locs) == 0 {
		return input
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start > 0 && !isPathBoundaryByte(input[start-1]) {
			continue
		}
		b.WriteString(input[prev:start])
		match := input[start:end]
		*total++
		last := match[len(match)-1]
		if isPathBoundaryByte(last) {
			b.WriteByte('~')
			b.WriteByte(last)
		} else {
			b.WriteByte('~')
		}
		prev = end
	}
	if prev == 0 {
		return input
	}
	b.WriteString(input[prev:])
	return b.String()
}

// ---------------------------------------------------------------------------
// export renderers

func sanitizeExportFileName(rawName, defaultExt string) string {
	normalized := strings.ReplaceAll(rawName, `\`, "/")
	base := filepath.Base(normalized)
	if base == "." || base == ".." || base == "/" {
		base = ""
	}
	base = filenameUnsafeChars.ReplaceAllString(base, "-")
	base = strings.TrimSpace(base)
	base = strings.Trim(base, ". ")
	if base == "" {
		base = "conversation-export"
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if defaultExt != "" {
		if !strings.EqualFold(ext, defaultExt) {
			if ext == ".md" || ext == ".markdown" || ext == ".html" || ext == ".htm" {
				base = stem
			}
			ext = defaultExt
			stem = base
		}
	}
	stem = strings.Trim(strings.TrimSpace(stem), ". ")
	if stem == "" {
		stem = "conversation-export"
	}
	stemRunes := []rune(stem)
	if len(stemRunes) > maxExportFilenameRunes {
		stem = strings.TrimRight(string(stemRunes[:maxExportFilenameRunes]), "-. ")
		if stem == "" {
			stem = "conversation-export"
		}
	}
	if isWindowsReservedName(stem) {
		stem = "_" + stem
	}
	for len(stem)+len(ext) > 245 && stem != "" {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	return stem + ext
}

var markdownEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "](", "&#93;(", "][", "&#93;[", "]:", "&#93;:")

func markdownText(text string) string {
	if !strings.ContainsAny(text, "<&>]") {
		return text
	}
	// Keep redaction labels readable without permitting links or image syntax.
	return markdownEscape.Replace(text)
}
func markdownInline(text string) string {
	return markdownText(strings.ReplaceAll(collapseWhitespace(text), "`", "'"))
}

func renderConversationMarkdown(title string, conv WorkConversation, workspace string, turns []conversationTurn, opts ConversationExportOptions) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(markdownText(collapseWhitespace(title)))
	b.WriteString("\n\n")

	var meta []string
	if conv.ConversationKey != "" {
		meta = append(meta, "- 会话键：`"+markdownInline(conv.ConversationKey)+"`")
	}
	if workspace != "" {
		meta = append(meta, "- 工作目录：`"+markdownInline(workspace)+"`")
	}
	if conv.ModelAlias != "" {
		meta = append(meta, "- 模型：`"+markdownInline(conv.ModelAlias)+"`")
	}
	if conv.UpdatedAtMs > 0 {
		meta = append(meta, "- 更新时间："+time.UnixMilli(conv.UpdatedAtMs).Format("2006-01-02 15:04:05"))
	}
	if len(meta) > 0 {
		b.WriteString(strings.Join(meta, "\n"))
		b.WriteString("\n\n---\n\n")
	}

	for i, turn := range turns {
		b.WriteString("## 第 ")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(" 轮\n\n")

		if strings.TrimSpace(turn.UserText) != "" {
			b.WriteString("### 用户\n\n")
			b.WriteString(markdownText(strings.TrimSpace(turn.UserText)))
			b.WriteString("\n\n")
		}

		if opts.IncludeThinking && len(turn.Thinking) > 0 {
			joined := strings.TrimSpace(strings.Join(turn.Thinking, "\n\n"))
			if joined != "" {
				b.WriteString("<details>\n<summary>思考过程</summary>\n\n")
				b.WriteString(markdownText(joined))
				b.WriteString("\n\n</details>\n\n")
			}
		}

		if opts.IncludeTools && len(turn.Tools) > 0 {
			b.WriteString("### 工具调用\n\n")
			for _, tool := range turn.Tools {
				b.WriteString("- `")
				b.WriteString(markdownInline(tool.Name))
				b.WriteByte('`')
				if tool.Summary != "" {
					b.WriteString(" — ")
					b.WriteString(markdownText(tool.Summary))
				}
				b.WriteByte('\n')
			}
			b.WriteByte('\n')
		}

		reply := strings.TrimSpace(strings.Join(turn.AssistantTexts, "\n\n"))
		if reply != "" {
			b.WriteString("### 助手\n\n")
			b.WriteString(markdownText(reply))
			b.WriteString("\n\n")
		}
	}
	return b.String()
}

func renderConversationHTML(title string, conv WorkConversation, workspace string, turns []conversationTurn, opts ConversationExportOptions) string {
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n")
	b.WriteString("<title>")
	b.WriteString(html.EscapeString(title))
	b.WriteString("</title>\n<style>\n")
	b.WriteString(exportHTMLStyles)
	b.WriteString("\n</style>\n</head>\n<body>\n<main class=\"page\">\n<header class=\"doc-header\">\n<h1>")
	b.WriteString(html.EscapeString(title))
	b.WriteString("</h1>\n<div class=\"meta\">")
	if conv.ConversationKey != "" {
		b.WriteString("<span class=\"meta-chip\">会话：<code>")
		b.WriteString(html.EscapeString(conv.ConversationKey))
		b.WriteString("</code></span>")
	}
	if workspace != "" {
		b.WriteString("<span class=\"meta-chip\">目录：<code>")
		b.WriteString(html.EscapeString(workspace))
		b.WriteString("</code></span>")
	}
	if conv.ModelAlias != "" {
		b.WriteString("<span class=\"meta-chip\">模型：<code>")
		b.WriteString(html.EscapeString(conv.ModelAlias))
		b.WriteString("</code></span>")
	}
	if conv.UpdatedAtMs > 0 {
		b.WriteString("<span class=\"meta-chip\">更新：")
		b.WriteString(html.EscapeString(time.UnixMilli(conv.UpdatedAtMs).Format("2006-01-02 15:04")))
		b.WriteString("</span>")
	}
	b.WriteString("</div>\n</header>\n<section class=\"turns\">\n")

	for i, turn := range turns {
		b.WriteString("<article class=\"turn\">\n")
		b.WriteString("<div class=\"turn-index\">第 ")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(" 轮</div>\n")

		if strings.TrimSpace(turn.UserText) != "" {
			b.WriteString("<div class=\"bubble user\">\n<div class=\"role\">用户</div>\n<div class=\"body\">")
			b.WriteString(renderSafeHTMLBody(turn.UserText))
			b.WriteString("</div>\n</div>\n")
		}

		if opts.IncludeThinking && len(turn.Thinking) > 0 {
			joined := strings.TrimSpace(strings.Join(turn.Thinking, "\n\n"))
			if joined != "" {
				b.WriteString("<details class=\"thinking\">\n<summary>思考过程</summary>\n<div class=\"thinking-body\">")
				b.WriteString(renderSafeHTMLBody(joined))
				b.WriteString("</div>\n</details>\n")
			}
		}

		if opts.IncludeTools && len(turn.Tools) > 0 {
			b.WriteString("<div class=\"tools\">\n<div class=\"tools-title\">工具调用</div>\n<ul>")
			for _, tool := range turn.Tools {
				b.WriteString("<li><code>")
				b.WriteString(html.EscapeString(tool.Name))
				b.WriteString("</code>")
				if tool.Summary != "" {
					b.WriteString(" <span class=\"tool-summary\">")
					b.WriteString(html.EscapeString(tool.Summary))
					b.WriteString("</span>")
				}
				b.WriteString("</li>")
			}
			b.WriteString("</ul>\n</div>\n")
		}

		reply := strings.TrimSpace(strings.Join(turn.AssistantTexts, "\n\n"))
		if reply != "" {
			b.WriteString("<div class=\"bubble assistant\">\n<div class=\"role\">助手</div>\n<div class=\"body\">")
			b.WriteString(renderSafeHTMLBody(reply))
			b.WriteString("</div>\n</div>\n")
		}
		b.WriteString("</article>\n")
	}

	b.WriteString("</section>\n</main>\n</body>\n</html>\n")
	return b.String()
}

// renderSafeHTMLBody renders text paragraphs and fenced code blocks with full
// HTML escaping on every character of untrusted input so no raw markup can pass.
func renderSafeHTMLBody(text string) string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var out strings.Builder
	var para []string
	var code []string
	inCode := false
	codeLang := ""

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		out.WriteString("<p>")
		out.WriteString(strings.ReplaceAll(html.EscapeString(strings.Join(para, "\n")), "\n", "<br>"))
		out.WriteString("</p>")
		para = para[:0]
	}
	flushCode := func() {
		out.WriteString("<pre><code")
		if codeLang != "" {
			out.WriteString(" data-lang=\"")
			out.WriteString(html.EscapeString(codeLang))
			out.WriteByte('"')
		}
		out.WriteByte('>')
		out.WriteString(html.EscapeString(strings.Join(code, "\n")))
		out.WriteString("</code></pre>")
		code = code[:0]
		codeLang = ""
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inCode {
				flushPara()
				inCode = true
				codeLang = fencedCodeLangSanitizer.ReplaceAllString(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")), "")
			} else {
				flushCode()
				inCode = false
			}
			continue
		}
		if inCode {
			code = append(code, line)
			continue
		}
		if trimmed == "" {
			flushPara()
			continue
		}
		para = append(para, line)
	}
	if inCode {
		flushCode()
	}
	flushPara()
	return out.String()
}

const exportHTMLStyles = `:root{
  --bg:#f7f8fa;
  --surface:#ffffff;
  --surface-alt:#f1f3f7;
  --border:rgba(15,23,42,.10);
  --text:#161922;
  --muted:#5c6578;
  --accent:#2563eb;
  --code-bg:#f3f5f8;
}
@media (prefers-color-scheme: dark){
  :root{
    --bg:#111318;
    --surface:#181b22;
    --surface-alt:#1f242e;
    --border:rgba(255,255,255,.10);
    --text:#eceff5;
    --muted:#9aa3b5;
    --accent:#60a5fa;
    --code-bg:#0d1016;
  }
}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font:15px/1.7 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif;-webkit-font-smoothing:antialiased}
.page{max-width:820px;margin:0 auto;padding:36px 20px 64px}
.doc-header{margin-bottom:28px;padding-bottom:18px;border-bottom:1px solid var(--border)}
.doc-header h1{margin:0 0 12px;font-size:24px;line-height:1.35;font-weight:700;letter-spacing:-.01em}
.meta{display:flex;flex-wrap:wrap;gap:8px}
.meta-chip{display:inline-flex;align-items:center;gap:4px;padding:3px 10px;border-radius:999px;background:var(--surface-alt);border:1px solid var(--border);font-size:12px;color:var(--muted)}
.meta-chip code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:11.5px;color:var(--text)}
.turns{display:flex;flex-direction:column;gap:22px}
.turn{display:flex;flex-direction:column;gap:12px}
.turn-index{font-size:12px;font-weight:600;color:var(--muted);letter-spacing:.03em}
.bubble{padding:16px 20px;border-radius:14px;background:var(--surface);border:1px solid var(--border)}
.bubble.user{background:var(--surface-alt)}
.role{font-size:12px;font-weight:600;color:var(--muted);margin-bottom:8px}
.body p{margin:0 0 10px;overflow-wrap:anywhere}
.body p:last-child{margin-bottom:0}
.body pre{margin:10px 0;padding:12px 14px;border-radius:10px;background:var(--code-bg);border:1px solid var(--border);overflow-x:auto;font:13px/1.55 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
.thinking{border:1px solid var(--border);border-radius:12px;background:var(--surface);padding:10px 14px}
.thinking summary{cursor:pointer;font-size:13px;font-weight:600;color:var(--muted);user-select:none}
.thinking-body{margin-top:10px;padding-top:10px;border-top:1px solid var(--border);font-size:13.5px;color:var(--muted)}
.tools{border:1px solid var(--border);border-radius:12px;background:var(--surface);padding:12px 16px}
.tools-title{font-size:12px;font-weight:600;color:var(--muted);margin-bottom:8px}
.tools ul{margin:0;padding-left:18px;display:flex;flex-direction:column;gap:4px}
.tools li{font-size:13px;color:var(--muted)}
.tools code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:var(--text);background:var(--surface-alt);padding:1px 6px;border-radius:5px}
.tool-summary{color:var(--muted);word-break:break-all}
@media print{body{background:#fff;color:#000}.bubble,.thinking,.tools{break-inside:avoid}}`
