package kimi

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestConversationSQLiteReadsOptionalColumnsAndFallsBackOnLegacySchema(t *testing.T) {
	node := conversationTestNode(t)

	t.Run("full schema returns conversation and kernel asset fields", func(t *testing.T) {
		profile := t.TempDir()
		home := filepath.Join(profile, "daimon-share", "daimon")
		store := conversationStore{profile: profile, home: home, nodePath: node}
		conversationTestSQL(t, store, `
			db.exec("CREATE TABLE schema_metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT");
			db.prepare("INSERT INTO schema_metadata VALUES ('schema_version', '1')").run();
			db.exec("CREATE TABLE conversations (agent_id TEXT NOT NULL, conversation_key TEXT NOT NULL, conversation_id TEXT, kernel_session_id TEXT, kernel_session_dir TEXT, kernel_records_path TEXT, extra_json TEXT, title TEXT, first_user_text TEXT, workspace_path TEXT, updated_at_ms INTEGER NOT NULL, PRIMARY KEY (agent_id, conversation_key)) STRICT");
			db.prepare('INSERT INTO conversations VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)').run(
				'main', 'key-1', 'cid-1', 'sess-1', '/tmp/sessions/sess-1', '/tmp/sessions/sess-1/wire.jsonl',
				'{"runtimePreferences":{"modelAlias":"k3-agent"}}', 'Full Schema Conv', '', '/tmp/ws', 100);
		`)
		reply, err := store.run(context.Background(), conversationSQLiteRequest{Operation: "list", Limit: 10})
		if err != nil {
			t.Fatalf("list failed: %v", err)
		}
		if len(reply.Conversations) != 1 {
			t.Fatalf("got %d conversations, want 1", len(reply.Conversations))
		}
		got := reply.Conversations[0]
		if got.ConversationID != "cid-1" || got.KernelSessionID != "sess-1" ||
			got.KernelSessionDir != "/tmp/sessions/sess-1" || got.KernelRecordsPath != "/tmp/sessions/sess-1/wire.jsonl" {
			t.Fatalf("unexpected asset fields: %+v", got)
		}
	})

	t.Run("legacy schema missing optional columns falls back to empty strings", func(t *testing.T) {
		profile := t.TempDir()
		home := filepath.Join(profile, "daimon-share", "daimon")
		store := conversationStore{profile: profile, home: home, nodePath: node}
		conversationTestSQL(t, store, `
			db.exec("CREATE TABLE schema_metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT");
			db.prepare("INSERT INTO schema_metadata VALUES ('schema_version', '1')").run();
			db.exec("CREATE TABLE conversations (agent_id TEXT NOT NULL, conversation_key TEXT NOT NULL, extra_json TEXT, title TEXT, first_user_text TEXT, workspace_path TEXT, updated_at_ms INTEGER NOT NULL, PRIMARY KEY (agent_id, conversation_key)) STRICT");
			db.prepare('INSERT INTO conversations VALUES (?, ?, ?, ?, ?, ?, ?)').run(
				'main', 'legacy-1', '{}', 'Legacy Conv', '', '/tmp/legacy', 50);
		`)
		reply, err := store.run(context.Background(), conversationSQLiteRequest{Operation: "list", Limit: 10})
		if err != nil {
			t.Fatalf("legacy list failed: %v", err)
		}
		if len(reply.Conversations) != 1 {
			t.Fatalf("got %d conversations, want 1", len(reply.Conversations))
		}
		got := reply.Conversations[0]
		if got.ConversationKey != "legacy-1" || got.ConversationID != "" ||
			got.KernelSessionID != "" || got.KernelSessionDir != "" || got.KernelRecordsPath != "" {
			t.Fatalf("unexpected legacy row: %+v", got)
		}
	})

	t.Run("WorkConversation JSON includes optional ledger stats only when set", func(t *testing.T) {
		cost := 1.25
		raw, err := json.Marshal(WorkConversation{
			ConversationKey: "k1",
			TotalTokens:     12345,
			RequestCount:    4,
			EstimatedCost:   &cost,
		})
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, want := range []string{`"totalTokens":12345`, `"requestCount":4`, `"estimatedCost":1.25`} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %s in %s", want, text)
			}
		}
	})
}

func writeSampleWireFile(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "wire.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSearchConversationBodiesMatchesPromptsAndRepliesSafely(t *testing.T) {
	dir := t.TempDir()
	// Include a >100 KiB noisy metadata line to ensure large lines never abort scanning
	// and never pollute search results.
	hugeNoise := strings.Repeat("QuantumNoiseToken ", 6000)
	wire1 := writeSampleWireFile(t, dir, "conv1.jsonl", []string{
		`{"type":"metadata","protocol_version":"1.5"}`,
		`{"type":"tools.settled","tools":[{"name":"Read","description":"` + hugeNoise + `"}]}`,
		`{"type":"turn.prompt","promptId":"p1","input":[{"type":"text","text":"Please inspect the AlphaBridge config and check ALPHABRIDGE behavior."}]}`,
		`{"type":"context.append_message","message":{"id":"p1","role":"user","content":[{"type":"text","text":"Please inspect the AlphaBridge config and check ALPHABRIDGE behavior."}]}}`,
		`{"type":"context.append_loop_event","event":{"type":"content.part","part":{"type":"think","think":"Internal AlphaBridge reasoning not shown as reply"}}}`,
		`{"type":"context.append_loop_event","event":{"type":"tool.call","name":"Read","args":{"path":"/tmp/alpha.go"}}}`,
		`{"type":"context.append_loop_event","event":{"type":"tool.result","result":"AlphaBridge inside tool output should be ignored"}}`,
		`{"type":"context.append_loop_event","event":{"type":"content.part","part":{"type":"text","text":"` + strings.Repeat("前缀上下文", 20) + ` AlphaBridge 已经确认修复完毕。` + strings.Repeat("后缀上下文", 20) + `"}}}`,
		`{"type":"prompt.completed","promptId":"p1","reason":"completed"}`,
	})
	wire2 := writeSampleWireFile(t, dir, "conv2.jsonl", []string{
		`{"type":"turn.prompt","promptId":"p2","text":"Hello"}`,
		`{"type":"turn.ended","turnId":0,"text":"Fallback reply mentioning alphabridge once."}`,
	})
	secretTarget := writeSampleWireFile(t, dir, "secret.jsonl", []string{
		`{"type":"turn.prompt","text":"AlphaBridge behind symlink must never be read"}`,
	})
	symlinkPath := filepath.Join(dir, "symlink.jsonl")
	if err := os.Symlink(secretTarget, symlinkPath); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	convs := []WorkConversation{
		{ConversationKey: "c1", KernelRecordsPath: wire1},
		{ConversationKey: "c-sym", KernelRecordsPath: symlinkPath},
		{ConversationKey: "c2", KernelRecordsPath: wire2},
		{ConversationKey: "c-missing", KernelRecordsPath: filepath.Join(dir, "nope.jsonl")},
	}

	// Empty query must be a no-op.
	empty, err := SearchConversationBodies(context.Background(), convs, "   ", 10)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty query = %+v, %v", empty, err)
	}

	// Noise-only term must not match tools.settled.
	noiseHits, err := SearchConversationBodies(context.Background(), convs, "QuantumNoiseToken", 10)
	if err != nil || len(noiseHits) != 0 {
		t.Fatalf("noise query unexpectedly matched: %+v, %v", noiseHits, err)
	}

	// Case-insensitive search across c1 & c2; symlink must be skipped.
	hits, err := SearchConversationBodies(context.Background(), convs, "alphabridge", 10)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("hits = %+v, want 2", hits)
	}
	if hits[0].ConversationKey != "c1" || hits[0].MatchCount != 3 {
		t.Fatalf("c1 hit = %+v, want MatchCount=3 (2 in prompt + 1 in reply, excluding duplicate append_message and tool.result)", hits[0])
	}
	if utf8.RuneCountInString(hits[0].Snippet) > conversationSnippetMaxRunes {
		t.Fatalf("snippet exceeds %d runes: %d (%q)", conversationSnippetMaxRunes, utf8.RuneCountInString(hits[0].Snippet), hits[0].Snippet)
	}
	if !strings.Contains(hits[0].Snippet, "AlphaBridge") {
		t.Fatalf("snippet should preserve original case: %q", hits[0].Snippet)
	}
	if hits[1].ConversationKey != "c2" || hits[1].MatchCount != 1 {
		t.Fatalf("c2 hit = %+v, want MatchCount=1", hits[1])
	}

	// Limit caps returned results.
	limited, err := SearchConversationBodies(context.Background(), convs, "alphabridge", 1)
	if err != nil || len(limited) != 1 || limited[0].ConversationKey != "c1" {
		t.Fatalf("limited = %+v, %v", limited, err)
	}

	// Cancelled context aborts immediately.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SearchConversationBodies(cancelledCtx, convs, "alphabridge", 10); err == nil {
		t.Fatal("expected cancelled context error")
	}
}

func TestExportConversationMarkdownHTMLRedactionAndXSS(t *testing.T) {
	dir := t.TempDir()
	homeDir, _ := os.UserHomeDir()
	homeSample := "/Users/alice/projects/secret-app"
	if homeDir != "" && len(homeDir) > 1 {
		homeSample = filepath.Join(homeDir, "projects", "secret-app")
	}
	wire := writeSampleWireFile(t, dir, "export.jsonl", []string{
		`{"type":"turn.prompt","promptId":"p1","input":[{"type":"text","text":"Check key sk-live1234567890abcd and <script>alert(1)</script> at ` + strings.ReplaceAll(homeSample, `\`, `\\`) + `"}]}`,
		`{"type":"context.append_message","message":{"id":"p1","role":"user","content":[{"type":"text","text":"Check key sk-live1234567890abcd and <script>alert(1)</script> at ` + strings.ReplaceAll(homeSample, `\`, `\\`) + `"}]}}`,
		`{"type":"context.append_loop_event","event":{"type":"content.part","part":{"type":"think","think":"Verify Bearer token_abcdef1234567890 and api_key=my_secret_value_99"}}}`,
		`{"type":"context.append_loop_event","event":{"type":"tool.call","name":"Read","args":{"path":"/Users/alice/projects/app/main.go"}}}`,
		`{"type":"context.append_loop_event","event":{"type":"tool.result","result":"raw tool output should never appear"}}`,
		`{"type":"context.append_loop_event","event":{"type":"content.part","part":{"type":"text","text":"Done! JWT eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signature123 and <img src=x onerror=alert(2)>\n\n` + "```go\\nfmt.Println(\\\"ok\\\")\\n```" + `"}}}`,
	})

	conv := WorkConversation{
		ConversationKey:   "conv-export-1",
		Title:             "测试导出 <script>x</script>",
		WorkspacePath:     homeSample,
		UpdatedAtMs:       1700000000000,
		ModelAlias:        "k3d1-agent",
		KernelRecordsPath: wire,
	}

	// Default clean Markdown: user + assistant only, no thinking/tools/tool-result.
	cleanMD, err := ExportConversation(context.Background(), conv, ConversationExportOptions{Format: "markdown"})
	if err != nil {
		t.Fatalf("clean markdown failed: %v", err)
	}
	if cleanMD.TurnCount != 1 || cleanMD.Format != "markdown" {
		t.Fatalf("unexpected metadata: %+v", cleanMD)
	}
	if strings.Contains(cleanMD.Content, "思考过程") || strings.Contains(cleanMD.Content, "工具调用") || strings.Contains(cleanMD.Content, "raw tool output") {
		t.Fatalf("clean export leaked thinking/tools:\n%s", cleanMD.Content)
	}
	if !strings.Contains(cleanMD.Content, "sk-live1234567890abcd") {
		t.Fatalf("non-redacted export should retain original text:\n%s", cleanMD.Content)
	}

	// Full Markdown with thinking, tools, and redaction.
	redactedMD, err := ExportConversation(context.Background(), conv, ConversationExportOptions{
		Format:          "markdown",
		IncludeThinking: true,
		IncludeTools:    true,
		RedactSecrets:   true,
	})
	if err != nil {
		t.Fatalf("redacted markdown failed: %v", err)
	}
	if redactedMD.RedactedCount == 0 {
		t.Fatal("expected RedactedCount > 0")
	}
	for _, secret := range []string{
		"sk-live1234567890abcd",
		"token_abcdef1234567890",
		"my_secret_value_99",
		"eyJhbGciOiJIUzI1NiJ9",
		"/Users/alice",
	} {
		if strings.Contains(redactedMD.Content, secret) {
			t.Fatalf("secret %q leaked into redacted markdown:\n%s", secret, redactedMD.Content)
		}
	}
	if homeDir != "" && len(homeDir) > 1 && strings.Contains(redactedMD.Content, homeDir) {
		t.Fatalf("home dir %q leaked into redacted markdown:\n%s", homeDir, redactedMD.Content)
	}
	for _, expected := range []string{"<details>", "思考过程", "`Read`", "[REDACTED_KEY]", "Bearer [REDACTED]", "[REDACTED_JWT]", "api_key=[REDACTED]", "~/projects"} {
		if !strings.Contains(redactedMD.Content, expected) {
			t.Fatalf("missing %q in redacted markdown:\n%s", expected, redactedMD.Content)
		}
	}

	// Self-contained HTML: dark mode media query, zero external URLs, strict XSS escaping.
	htmlRes, err := ExportConversation(context.Background(), conv, ConversationExportOptions{
		Format:          "html",
		IncludeThinking: true,
		IncludeTools:    true,
		RedactSecrets:   true,
	})
	if err != nil {
		t.Fatalf("html export failed: %v", err)
	}
	if htmlRes.Format != "html" || !strings.HasSuffix(htmlRes.SuggestedName, ".html") {
		t.Fatalf("unexpected html result meta: %+v", htmlRes)
	}
	if !strings.Contains(htmlRes.Content, "@media (prefers-color-scheme: dark)") {
		t.Fatal("HTML export missing dark mode styles")
	}
	if strings.Contains(htmlRes.Content, "http://") || strings.Contains(htmlRes.Content, "https://") {
		t.Fatalf("HTML export must contain zero external links:\n%s", htmlRes.Content)
	}
	if strings.Contains(htmlRes.Content, "<script>") || strings.Contains(htmlRes.Content, "<img src=x onerror=") {
		t.Fatalf("HTML export failed to escape XSS payload:\n%s", htmlRes.Content)
	}
	if !strings.Contains(htmlRes.Content, "&lt;script&gt;alert(1)&lt;/script&gt;") ||
		!strings.Contains(htmlRes.Content, "&lt;img src=x onerror=alert(2)&gt;") {
		t.Fatalf("HTML export missing escaped text:\n%s", htmlRes.Content)
	}

	// Invalid format is refused.
	if _, err := ExportConversation(context.Background(), conv, ConversationExportOptions{Format: "pdf"}); err == nil {
		t.Fatal("expected error for unsupported format")
	}

	// URL containing /home/ should not be falsely redacted as a local home path.
	urlRedacted, n := redactText("Docs at https://example.com/home/docs and local /home/bob/work")
	if n != 1 || urlRedacted != "Docs at https://example.com/home/docs and local ~/work" {
		t.Fatalf("url redaction = %q (count=%d)", urlRedacted, n)
	}
}

func TestSaveExportFilePreventsTraversalAndAutoNumbersCollisions(t *testing.T) {
	dir := t.TempDir()

	p1, err := SaveExportFile(dir, "../../evil/../../report:test?.md", "first")
	if err != nil {
		t.Fatalf("first save failed: %v", err)
	}
	if filepath.Dir(p1) != dir {
		t.Fatalf("saved outside dir: %s", p1)
	}
	if filepath.Base(p1) != "report-test-.md" {
		t.Fatalf("unexpected sanitized name: %s", filepath.Base(p1))
	}

	p2, err := SaveExportFile(dir, "../../evil/../../report:test?.md", "second")
	if err != nil {
		t.Fatalf("second save failed: %v", err)
	}
	if filepath.Base(p2) != "report-test--2.md" {
		t.Fatalf("unexpected collision name: %s", filepath.Base(p2))
	}

	data1, _ := os.ReadFile(p1)
	data2, _ := os.ReadFile(p2)
	if string(data1) != "first" || string(data2) != "second" {
		t.Fatalf("collision overwrote existing file: %q / %q", data1, data2)
	}

	if _, err := SaveExportFile("relative/dir", "a.md", "x"); err == nil {
		t.Fatal("relative dir must be rejected")
	}

	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(dir, "link")
	if err := os.Symlink(realDir, linkDir); err == nil {
		if _, err := SaveExportFile(linkDir, "a.md", "x"); err == nil {
			t.Fatal("symlink dir must be rejected")
		}
	}
}

func TestOpenWorkspaceDirectoryValidatesPathAndDispatchesPlatformCommand(t *testing.T) {
	dir := t.TempDir()
	regularFile := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(regularFile, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(dir, "dir-link")
	symlinkCreated := os.Symlink(dir, linkDir) == nil

	if err := OpenWorkspaceDirectory(context.Background(), ""); err == nil {
		t.Fatal("empty path accepted")
	}
	if err := OpenWorkspaceDirectory(context.Background(), "relative/path"); err == nil {
		t.Fatal("relative path accepted")
	}
	if err := OpenWorkspaceDirectory(context.Background(), filepath.Join(dir, "does-not-exist")); err == nil {
		t.Fatal("missing dir accepted")
	}
	if err := OpenWorkspaceDirectory(context.Background(), regularFile); err == nil {
		t.Fatal("regular file accepted")
	}
	if symlinkCreated {
		if err := OpenWorkspaceDirectory(context.Background(), linkDir); err == nil || err.Error() != "workspace_path_symlink" {
			t.Fatalf("symlink dir err = %v, want workspace_path_symlink", err)
		}
	}

	// Verify OS command selection table directly.
	if name, _ := openWorkspaceCommand("darwin", "/tmp/ws"); name != "/usr/bin/open" {
		t.Fatalf("darwin cmd = %s", name)
	}
	if name, _ := openWorkspaceCommand("windows", `C:\ws`); name != "explorer" {
		t.Fatalf("windows cmd = %s", name)
	}
	if name, _ := openWorkspaceCommand("linux", "/tmp/ws"); name != "xdg-open" {
		t.Fatalf("linux cmd = %s", name)
	}

	// Mock execCommandContext so no real file manager window opens during tests.
	prev := execCommandContext
	t.Cleanup(func() { execCommandContext = prev })
	var gotName string
	var gotArgs []string
	execCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		gotName = name
		gotArgs = append([]string(nil), args...)
		return exec.CommandContext(ctx, "true")
	}
	if err := OpenWorkspaceDirectory(context.Background(), dir); err != nil {
		t.Fatalf("OpenWorkspaceDirectory failed: %v", err)
	}
	wantCmd, _ := openWorkspaceCommand(runtime.GOOS, dir)
	if gotName != wantCmd || len(gotArgs) != 1 || gotArgs[0] != filepath.Clean(dir) {
		t.Fatalf("dispatched = %s %v, want %s [%s]", gotName, gotArgs, wantCmd, filepath.Clean(dir))
	}
}

func TestConversationExportLimitsAndMarkdownEscaping(t *testing.T) {
	dir := t.TempDir()
	wire := writeSampleWireFile(t, dir, "entry", []string{`{"type":"turn.prompt","input":[{"type":"text","text":"<script>alert(1)</script> [open](javascript:bad)"}]}`})
	conv := WorkConversation{Title: "<img onerror=bad>", KernelRecordsPath: wire, WorkspacePath: "/Users/测试 账号/project"}
	out, err := ExportConversation(context.Background(), conv, ConversationExportOptions{RedactSecrets: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, unsafe := range []string{"<script>", "<img", "](javascript:", "测试 账号"} {
		if strings.Contains(out.Content, unsafe) {
			t.Fatal("unsafe markdown", unsafe)
		}
	}
	masked, n := redactText(`{"apiKey":"example-value","token":"other-value"} https://user:example-value@host.invalid`)
	if n < 3 || strings.Contains(masked, "example-value") || strings.Contains(masked, "other-value") {
		t.Fatal("missed a credential")
	}
	if err := os.Truncate(wire, conversationRecordsMaxBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := ExportConversation(context.Background(), conv, ConversationExportOptions{}); err == nil || err.Error() != "conversation_records_too_large" {
		t.Fatal("silently truncated large file", err)
	}
	if _, err := parseConversationTurns(context.Background(), strings.NewReader(strings.Repeat("x", conversationMaxLineBytes+1))); err == nil {
		t.Fatal("did not bound long line")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ExportConversation(ctx, conv, ConversationExportOptions{}); err != context.Canceled {
		t.Fatal(err)
	}
	for _, path := range []string{dir + "/../file", dir + "/Example.App", `\\server\share`} {
		if validateWorkspaceDirectoryPath(path) == nil {
			t.Fatal("unsafe workspace accepted")
		}
	}
}

func TestFormatConversationAgentReferenceIncludesPathsAndHint(t *testing.T) {
	ref := FormatConversationAgentReference(WorkConversation{
		Title:             "工程量清单核对",
		ConversationKey:   "agent:main:main:conversation:032a29b6-936b-4d7d-bb33-43559d7e926c",
		ConversationID:    "032a29b6-936b-4d7d-bb33-43559d7e926c",
		KernelSessionID:   "conv-725e04c146d14808e02a70d4",
		WorkspacePath:     `C:\Users\alice\Documents\kimi\tasks\2026-12-16\10-12-34`,
		KernelRecordsPath: `C:\Users\alice\AppData\Roaming\kimi-desktop\daimon-share\daimon\runtime\kimi-code\home\sessions\wd_x\conv-725e04c146d14808e02a70d4\agents\main\wire.jsonl`,
	})
	for _, want := range []string{
		"Kimi Work 会话：工程量清单核对",
		"conv-725e04c146d14808e02a70d4（逻辑 ID：032a29b6-936b-4d7d-bb33-43559d7e926c）",
		`工作目录：C:\Users\alice\Documents\kimi\tasks\2026-12-16\10-12-34`,
		`wire.jsonl`,
		"turn.prompt",
		"agent.message.appended",
	} {
		if !strings.Contains(ref, want) {
			t.Fatalf("missing %q in agent reference:\n%s", want, ref)
		}
	}

	if got := FormatConversationAgentReference(WorkConversation{}); got != "" {
		t.Fatalf("expected empty reference for empty conversation, got %q", got)
	}
}

func TestParseConversationTurnsStripsSystemRemindersAndReadsAgentMessageAppended(t *testing.T) {
	dir := t.TempDir()
	wire := writeSampleWireFile(t, dir, "real-kimi-shape", []string{
		`{"type":"turn.prompt","promptId":"p1","input":[{"type":"text","text":"<system>\nUpdate Blueprint Widget\n</system>\n仅回复 OK"}]}`,
		`{"type":"context.append_message","message":{"role":"user","content":[{"type":"text","text":"<system>\nUpdate Blueprint Widget\n</system>\n仅回复 OK"}]}}`,
		`{"type":"context.append_message","message":{"role":"user","content":[{"type":"text","text":"<system-reminder>\nToday's date is 2026-12-16\n</system-reminder>"}]}}`,
		`{"type":"context.append_message","message":{"role":"user","content":[{"type":"text","text":"<system-reminder>\n<tools_added>\nCanvas\n</tools_added>\n</system-reminder>"}]}}`,
		`{"type":"agent.message.appended","message":{"message":{"role":"assistant","content":[{"type":"think","think":"User asked to reply OK."},{"type":"text","text":"OK"}],"toolCalls":[]}}}`,
	})
	turns, err := readConversationTurns(context.Background(), wire)
	if err != nil {
		t.Fatalf("readConversationTurns failed: %v", err)
	}
	if len(turns) != 1 {
		t.Fatalf("got %d turns, want 1: %+v", len(turns), turns)
	}
	if turns[0].UserText != "仅回复 OK" {
		t.Fatalf("UserText = %q, want %q", turns[0].UserText, "仅回复 OK")
	}
	if len(turns[0].AssistantTexts) != 1 || turns[0].AssistantTexts[0] != "OK" {
		t.Fatalf("AssistantTexts = %+v, want [OK]", turns[0].AssistantTexts)
	}
	if len(turns[0].Thinking) != 1 || turns[0].Thinking[0] != "User asked to reply OK." {
		t.Fatalf("Thinking = %+v, want [User asked to reply OK.]", turns[0].Thinking)
	}
}
