package kimi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Kimi's desktop owns `config.toml` and rewrites it wholesale, dropping any field
// it does not know. Every writer in this package therefore edits only bytes it
// can prove it wrote: a marker-delimited block with an owner line and a body
// hash, or a table whose values match an ownership receipt. Nothing here
// re-serialises the document, so a foreign section, an unknown key and the
// file's own line endings survive untouched.
//
// This file is the shared TOML surface: line splitting, string scanning, key
// parsing and value rendering. It is deliberately not a general TOML parser —
// a construct it cannot read is refused rather than guessed at.

// tomlLine is one physical line with its own terminator, so the file's mixed
// endings can be reproduced byte for byte.
type tomlLine struct {
	text string
	eol  string
}

func splitTOML(raw string) []tomlLine {
	var lines []tomlLine
	at := 0
	for at < len(raw) {
		next := strings.IndexAny(raw[at:], "\r\n")
		if next < 0 {
			lines = append(lines, tomlLine{text: raw[at:]})
			break
		}
		cut := at + next
		eol := "\n"
		if raw[cut] == '\r' {
			if cut+1 < len(raw) && raw[cut+1] == '\n' {
				eol = "\r\n"
			} else {
				eol = "\r"
			}
		}
		lines = append(lines, tomlLine{text: raw[at:cut], eol: eol})
		at = cut + len(eol)
	}
	return lines
}

func joinTOML(lines []tomlLine) string {
	var out strings.Builder
	for _, line := range lines {
		out.WriteString(line.text)
		out.WriteString(line.eol)
	}
	return out.String()
}

func tomlEOL(raw string) string {
	if strings.Contains(raw, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// tomlStringEnd returns the index just past the closing quote, or -1. A basic
// string honours backslash escapes; a literal string does not.
func tomlStringEnd(text string, at int) int {
	quote := text[at]
	for i := at + 1; i < len(text); i++ {
		if quote == '"' && text[i] == '\\' {
			i++
			continue
		}
		if text[i] == quote {
			return i + 1
		}
	}
	return -1
}

// tomlCode masks strings and comments with spaces so structure can be read.
// A multi-line string or an unterminated one is refused: the generator cannot be
// trusted to reproduce it, so guessing would corrupt the file.
func tomlCode(text string) (string, string) {
	var out strings.Builder
	at := 0
	for at < len(text) {
		character := text[at]
		if character == '#' {
			break
		}
		if character == '"' || character == '\'' {
			if strings.HasPrefix(text[at:], strings.Repeat(string(character), 3)) {
				return "", "multiline"
			}
			end := tomlStringEnd(text, at)
			if end < 0 {
				return "", "string"
			}
			out.WriteString(strings.Repeat(" ", end-at))
			at = end
			continue
		}
		out.WriteByte(character)
		at++
	}
	return out.String(), ""
}

// tomlKeySegments parses a possibly dotted, possibly quoted key.
func tomlKeySegments(text string, start, end int) []string {
	var segments []string
	at := start
	for at < end {
		for at < end && isTOMLSpace(text[at]) {
			at++
		}
		if at >= end {
			break
		}
		var segment string
		if quote := text[at]; quote == '"' || quote == '\'' {
			close := tomlStringEnd(text, at)
			if close < 0 || close > end {
				return nil
			}
			raw := text[at+1 : close-1]
			if quote == '"' {
				unescaped, ok := tomlUnescapeBasic(raw)
				if !ok {
					return nil
				}
				segment = unescaped
			} else {
				segment = raw
			}
			at = close
		} else {
			begin := at
			for at < end && !isTOMLSpace(text[at]) && text[at] != '.' {
				at++
			}
			segment = text[begin:at]
			if segment == "" {
				return nil
			}
		}
		segments = append(segments, segment)
		for at < end && isTOMLSpace(text[at]) {
			at++
		}
		if at < end && text[at] == '.' {
			at++
		}
	}
	return segments
}

func isTOMLSpace(character byte) bool {
	return character == ' ' || character == '\t'
}

// tomlUnescapeBasic decodes the escapes a basic string may carry. An escape it
// does not recognise answers false, so a value is never half-decoded.
func tomlUnescapeBasic(raw string) (string, bool) {
	var out strings.Builder
	for at := 0; at < len(raw); at++ {
		character := raw[at]
		if character != '\\' {
			out.WriteByte(character)
			continue
		}
		at++
		if at >= len(raw) {
			return "", false
		}
		switch raw[at] {
		case 'b':
			out.WriteByte('\b')
		case 't':
			out.WriteByte('\t')
		case 'n':
			out.WriteByte('\n')
		case 'f':
			out.WriteByte('\f')
		case 'r':
			out.WriteByte('\r')
		case '"':
			out.WriteByte('"')
		case '\\':
			out.WriteByte('\\')
		case 'u', 'U':
			length := 4
			if raw[at] == 'U' {
				length = 8
			}
			if at+length >= len(raw) {
				return "", false
			}
			digits := raw[at+1 : at+1+length]
			code, err := strconv.ParseUint(digits, 16, 32)
			if err != nil || code > 0x10ffff {
				return "", false
			}
			out.WriteRune(rune(code))
			at += length
		default:
			return "", false
		}
	}
	return out.String(), true
}

// tomlValueString reads a single-line string value starting at `at`. Anything
// that is not exactly one quoted string answers empty with ok=false.
func tomlValueString(text string, at int) (string, bool) {
	for at < len(text) && isTOMLSpace(text[at]) {
		at++
	}
	if at >= len(text) || (text[at] != '"' && text[at] != '\'') {
		return "", false
	}
	end := tomlStringEnd(text, at)
	if end < 0 {
		return "", false
	}
	rest := strings.TrimSpace(text[end:])
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return "", false
	}
	raw := text[at+1 : end-1]
	if text[at] == '"' {
		return tomlUnescapeBasic(raw)
	}
	return raw, true
}

// tomlString renders a value as a basic string. Only control characters, quotes
// and backslashes are escaped, so ordinary text stays readable.
func tomlString(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, character := range value {
		switch character {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\t':
			out.WriteString(`\t`)
		case '\n':
			out.WriteString(`\n`)
		case '\f':
			out.WriteString(`\f`)
		case '\r':
			out.WriteString(`\r`)
		default:
			if character < 0x20 || character == 0x7f {
				out.WriteString(`\u`)
				hexDigits := strconv.FormatInt(int64(character), 16)
				out.WriteString(strings.Repeat("0", 4-len(hexDigits)))
				out.WriteString(hexDigits)
				continue
			}
			out.WriteRune(character)
		}
	}
	out.WriteByte('"')
	return out.String()
}

// tomlDigest is the body hash an owner line records.
func tomlDigest(body []string) string {
	digest := sha256.Sum256([]byte(strings.Join(body, "\n")))
	return hex.EncodeToString(digest[:])
}

// tomlTextValid accepts a single-line value that may reach a TOML key or value.
func tomlTextValid(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

var errTOMLUnreadable = errors.New("toml_unreadable")

// configPaths is the per-Kimi-home layout the native modules share. It is
// derived from an explicit kimiHome, never from a guessed default.
type configPaths struct {
	homeDir    string
	configPath string
}

// newConfigPaths builds the layout for one explicit Kimi home. Every native
// writer requires this input, so a caller cannot accidentally target the
// user's real installation by omitting an argument.
func newConfigPaths(kimiHome string) (configPaths, error) {
	if kimiHome == "" || !isAbsPath(kimiHome) {
		return configPaths{}, errors.New("kimi_home_required")
	}
	home := joinPath(kimiHome, "runtime", "kimi-code", "home")
	return configPaths{homeDir: home, configPath: joinPath(home, "config.toml")}, nil
}

func newTOMLConfig(stateDir, kimiHome, receiptName string) (configPaths, string, string, error) {
	if stateDir == "" || !isAbsPath(stateDir) {
		return configPaths{}, "", "", errors.New("state_dir_required")
	}
	paths, err := newConfigPaths(kimiHome)
	if err != nil {
		return configPaths{}, "", "", err
	}
	owner, err := randomUUID()
	if err != nil {
		return configPaths{}, "", "", err
	}
	return paths, filepath.Join(stateDir, receiptName), owner, nil
}

func loadConfigRaw(paths configPaths) (string, string) {
	if issue := paths.guardConfig(); issue != "" {
		return "", issue
	}
	raw, err := os.ReadFile(paths.configPath)
	if err != nil {
		if isNotExist(err) {
			return "", "config_missing"
		}
		return "", "config_unavailable"
	}
	return string(raw), ""
}

// guardConfig checks the composed directories and the config file itself. Only
// the directories this package composes are inspected, so an unrelated symlink
// far above the user's home cannot veto the whole feature.
func (p configPaths) guardConfig() string {
	for _, directory := range []string{
		parentOf(p.homeDir, 3), parentOf(p.homeDir, 2), parentOf(p.homeDir, 1), p.homeDir,
	} {
		info, err := lstatPath(directory)
		if err != nil {
			if isNotExist(err) {
				return "config_missing"
			}
			return "path_unavailable"
		}
		if info.isSymlink {
			return "path_symlink"
		}
		if !info.isDir {
			return "path_not_directory"
		}
	}
	info, err := lstatPath(p.configPath)
	if err != nil {
		if isNotExist(err) {
			return "config_missing"
		}
		return "config_unavailable"
	}
	if info.isSymlink {
		return "config_symlink"
	}
	if !info.isFile {
		return "config_not_file"
	}
	if info.size > nativeConfigMaxBytes {
		return "config_too_large"
	}
	return ""
}

const nativeConfigMaxBytes = 8 << 20

type jsonFileState struct {
	kind  string
	raw   []byte
	value json.RawMessage
}

func readJSONState(path string, limit int64) jsonFileState {
	info, err := lstatPath(path)
	if err != nil {
		return jsonFileState{kind: "absent"}
	}
	if info.isSymlink || !info.isFile || info.size > limit {
		return jsonFileState{kind: "unsafe"}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return jsonFileState{kind: "unsafe"}
	}
	if !json.Valid(raw) {
		return jsonFileState{kind: "corrupt"}
	}
	return jsonFileState{kind: "valid", raw: raw, value: raw}
}

func readTOMLReceipt[T any](path string, valid func(T) bool) (*T, jsonFileState) {
	state := readJSONState(path, 1<<20)
	if state.kind != "valid" {
		return nil, state
	}
	var value T
	if json.Unmarshal(state.raw, &value) != nil || !valid(value) {
		return nil, jsonFileState{kind: "corrupt"}
	}
	return &value, state
}

func writeTOMLReceipt(dir, file string, value any, failure string) string {
	encoded, err := json.Marshal(value)
	if err != nil || os.MkdirAll(dir, 0o700) != nil {
		return failure
	}
	if info, err := lstatPath(dir); err != nil || info.isSymlink || !info.isDir {
		return failure
	}
	if err := writePrivateFile(file, append(encoded, '\n'), 0o600); err != nil {
		return failure
	}
	return ""
}

func commitTOML(path, previous, next string, skipUnchanged bool) string {
	current, err := os.ReadFile(path)
	if err != nil {
		if isNotExist(err) {
			return "config_missing"
		}
		return "config_unavailable"
	}
	if string(current) != previous {
		return "concurrent_modification"
	}
	if skipUnchanged && previous == next {
		return ""
	}
	mode := os.FileMode(0o600)
	if info, err := lstatPath(path); err == nil {
		mode = info.mode
	}
	if err := writePrivateFile(path, []byte(next), mode); err != nil {
		return "write_failed"
	}
	return ""
}

func commitConfig(paths configPaths, previous, next string) string {
	return commitTOML(paths.configPath, previous, next, false)
}

func scanManagedBlock(lines []tomlLine, beginMarker, endMarker, marker string, accept func([]string) bool) (*subagentBlock, string) {
	var begins, ends []int
	for i, line := range lines {
		switch strings.TrimSpace(line.text) {
		case beginMarker:
			begins = append(begins, i)
		case endMarker:
			ends = append(ends, i)
		}
	}
	if len(begins) > 1 || len(ends) > 1 {
		return nil, "duplicate_block"
	}
	if len(begins) != len(ends) || (len(begins) == 1 && ends[0] < begins[0]) {
		return nil, "unterminated_block"
	}
	start, stop := -1, -1
	if len(begins) == 1 {
		start, stop = begins[0], ends[0]
	}
	for i, line := range lines {
		if start >= 0 && i >= start && i <= stop {
			continue
		}
		if strings.Contains(line.text, marker) {
			return nil, "suspicious_marker"
		}
	}
	if start < 0 {
		return nil, ""
	}
	if start+1 >= len(lines) {
		return nil, "block_modified"
	}
	owner := subagentOwnerLine.FindStringSubmatch(lines[start+1].text)
	if owner == nil {
		return nil, "block_modified"
	}
	body := make([]string, 0, stop-start)
	for _, line := range lines[start+2 : stop] {
		body = append(body, line.text)
	}
	if (accept != nil && !accept(body)) || tomlDigest(body) != owner[2] {
		return nil, "block_modified"
	}
	return &subagentBlock{
		begin: start, end: stop, ownerID: owner[1], digest: owner[2], addedEOL: owner[3] == "1",
	}, ""
}

type tomlScanValue struct {
	line  int
	value string
}

type tomlScanField struct {
	table    string
	key      string
	name     string
	floating bool
}

func scanTOMLTables(lines []tomlLine, block *subagentBlock, tables map[string]bool, fields []tomlScanField) (map[string]tomlScanValue, map[string]int, string) {
	entries := map[string]tomlScanValue{}
	headers := map[string]int{}
	seen := map[string]int{}
	table := ""
	for i, line := range lines {
		if block != nil && i >= block.begin && i <= block.end {
			continue
		}
		trimmed := strings.TrimSpace(line.text)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		code, issue := tomlCode(line.text)
		if issue != "" {
			return entries, headers, issue
		}
		lead := strings.IndexFunc(line.text, func(r rune) bool { return r != ' ' && r != '\t' })
		if lead < 0 {
			continue
		}
		if line.text[lead] == '[' {
			array := strings.HasPrefix(line.text[lead:], "[[")
			close := strings.LastIndexByte(line.text, ']')
			if close < 0 {
				table = ""
				continue
			}
			inner := lead + 1
			if array {
				inner++
				close--
			}
			segments := tomlKeySegments(line.text, inner, close)
			if len(segments) == 0 || !tables[segments[0]] {
				table = ""
				continue
			}
			if array || len(segments) > 1 {
				return entries, headers, "unsupported_layout"
			}
			seen[segments[0]]++
			if seen[segments[0]] > 1 {
				return entries, headers, "duplicate_table"
			}
			table = segments[0]
			headers[table] = i
			continue
		}
		eq := strings.IndexByte(code, '=')
		if eq < 0 {
			continue
		}
		key := tomlKeySegments(line.text, lead, eq)
		if table == "" && len(key) > 0 && tables[key[0]] {
			return entries, headers, "unsupported_layout"
		}
		if !tables[table] || len(key) != 1 {
			continue
		}
		rawValue := strings.TrimSpace(code[eq+1:])
		for _, field := range fields {
			if field.table != table || field.key != key[0] {
				continue
			}
			var err error
			if field.floating {
				_, err = strconv.ParseFloat(rawValue, 64)
			} else {
				_, err = strconv.ParseInt(rawValue, 10, 64)
			}
			if err != nil {
				return entries, headers, "unreadable_value"
			}
			if _, duplicate := entries[field.name]; duplicate {
				return entries, headers, "duplicate_key"
			}
			entries[field.name] = tomlScanValue{line: i, value: rawValue}
		}
	}
	return entries, headers, ""
}

// Marker lines and receipt names for the native TOML writers. They are protocol
// constants: an installed block is recognised by these exact bytes, so changing
// one would strand every earlier installation behind a conflict.
const (
	subagentBlockBegin = "# BEGIN KIMI WORK GATEWAY SUBAGENTS"
	subagentBlockEnd   = "# END KIMI WORK GATEWAY SUBAGENTS"
	subagentReceipt    = "native-subagent-config-receipt.json"

	contextBlockBegin = "# BEGIN KIMI WORK GATEWAY CONTEXT POLICY"
	contextBlockEnd   = "# END KIMI WORK GATEWAY CONTEXT POLICY"
	contextReceipt    = "native-context-policy-receipt.json"

	servicesReceipt = "native-services-config-receipt.json"
	servicesIntent  = "native-search-services-intent.json"

	markerWord = "KIMI WORK GATEWAY SUBAGENTS"
)
