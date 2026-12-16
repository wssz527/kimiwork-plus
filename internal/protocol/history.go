package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
)

func historyCanContainThinking(payload []byte) bool {
	if bytes.Contains(payload, []byte(`\u`)) {
		return true
	}
	for {
		quote := bytes.IndexByte(payload, '"')
		if quote < 0 {
			return false
		}
		payload = payload[quote+1:]
		if bytes.HasPrefix(payload, []byte("reasoning")) || bytes.HasPrefix(payload, []byte("thinking")) || bytes.HasPrefix(payload, []byte("redacted_thinking")) {
			return true
		}
	}
}

func cleanOpenAIHistory(payload []byte, route string) []byte {
	if !historyCanContainThinking(payload) {
		return payload
	}
	field := "messages"
	if route == ProtocolResponses {
		field = "input"
	}
	document, err := ParseDocument(payload)
	if err != nil {
		return payload
	}
	raw, _ := document.Get(field)
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		return payload
	}
	changed := false
	thinkingEnabled, keepAllThinking, thinkingDisabled := false, false, false
	steerStart := len(rows)
	if route == ProtocolChat {
		thinkingEnabled, keepAllThinking, thinkingDisabled = chatThinkingMode(document)
		if !keepAllThinking {
			steerStart = trailingSteerStart(rows)
		}
	}
	cleanReasoning := route == ProtocolResponses
	start := len(rows)
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		// An ordinary user row still sets the boundary for earlier reasoning.
		candidate := historyCanContainThinking(row)
		if !candidate && !bytes.Contains(row, []byte(`"user"`)) {
			start--
			rows[start] = row
			continue
		}
		if item, err := Object(row); err == nil {
			if route == ProtocolResponses && isForeignResponsesThinking(item) {
				changed = true
				continue
			}
			role, _ := rawString(item.values["role"])
			switch role {
			case "user":
				if i < steerStart && !(route == ProtocolChat && isSystemReminderUser(item)) {
					cleanReasoning = true
				}
			case "assistant":
				if !candidate {
					break
				}
				stripReasoning := cleanReasoning
				preserveReasoningContent := false
				if route == ProtocolChat && stripReasoning {
					if keepAllThinking || (thinkingEnabled && hasChatToolCalls(item)) {
						stripReasoning = false
					} else if thinkingDisabled && hasChatToolCalls(item) && !hasForeignContentThinking(item) {
						// Always-thinking upstreams can still return reasoning_content on tool_calls
						// even when Kimi sends thinking.type="disabled", and reject 400 if it is dropped.
						preserveReasoningContent = true
					}
				}
				if edited, keep := cleanOpenAIAssistant(item, route, stripReasoning, preserveReasoningContent); edited {
					changed = true
					if !keep {
						continue
					}
					row = item.Bytes()
				}
			}
		}
		start--
		rows[start] = row
	}
	if !changed {
		return payload
	}
	document.SetRaw(field, historyRows(rows[start:]))
	return document.Bytes()
}

func chatThinkingMode(document *Document) (enabled, keepAll, disabled bool) {
	raw, ok := document.Get("thinking")
	if !ok {
		if enableRaw, hasEnable := document.Get("enable_thinking"); hasEnable {
			trimmed := bytes.TrimSpace(enableRaw)
			if bytes.Equal(trimmed, []byte("true")) {
				return true, false, false
			}
			if bytes.Equal(trimmed, []byte("false")) {
				return false, false, true
			}
		}
		return false, false, false
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, false, false
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, false, true
	}
	obj, err := Object(trimmed)
	if err != nil {
		return false, false, false
	}
	typ, _ := rawString(obj.values["type"])
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "disabled":
		return false, false, true
	case "enabled":
	default:
		return false, false, false
	}
	if effort, ok := rawString(obj.values["effort"]); ok && offEfforts[strings.ToLower(strings.TrimSpace(effort))] {
		return false, false, true
	}
	keep, _ := rawString(obj.values["keep"])
	return true, strings.EqualFold(strings.TrimSpace(keep), "all"), false
}

// trailingSteerStart returns the index of trailing user message(s) injected
// directly after a tool result in an unfinished tool-calling turn, or len(rows)
// when the tail is not a mid-turn steer.
func trailingSteerStart(rows []json.RawMessage) int {
	i := len(rows) - 1
	sawUser := false
	for i >= 0 {
		role := rowRole(rows[i])
		if role == "user" {
			sawUser = true
			i--
			continue
		}
		if role == "system" || role == "developer" {
			i--
			continue
		}
		break
	}
	if sawUser && i >= 0 && rowRole(rows[i]) == "tool" {
		return i + 1
	}
	return len(rows)
}

func rowRole(row json.RawMessage) string {
	item, err := Object(row)
	if err != nil {
		return ""
	}
	role, _ := rawString(item.values["role"])
	return role
}

// isSystemReminderUser reports whether a role:"user" row carries only runtime
// <system-reminder>...</system-reminder> blocks (such as Kimi 3.2.33's mid-loop
// <tools_added> injection), which must not act as a turn boundary.
func isSystemReminderUser(item *Document) bool {
	content, ok := item.Get("content")
	if !ok {
		return false
	}
	if text, ok := rawString(content); ok {
		return isOnlySystemReminderText(text)
	}
	var parts []json.RawMessage
	if json.Unmarshal(content, &parts) != nil || len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		obj, err := Object(part)
		if err != nil {
			return false
		}
		typ, _ := rawString(obj.values["type"])
		if typ != "text" {
			return false
		}
		text, ok := rawString(obj.values["text"])
		if !ok || !isOnlySystemReminderText(text) {
			return false
		}
	}
	return true
}

func isOnlySystemReminderText(text string) bool {
	rest := strings.TrimSpace(text)
	if rest == "" {
		return false
	}
	for rest != "" {
		if !strings.HasPrefix(rest, "<system-reminder>") {
			return false
		}
		end := strings.Index(rest, "</system-reminder>")
		if end < 0 {
			return false
		}
		rest = strings.TrimSpace(rest[end+len("</system-reminder>"):])
	}
	return true
}

func hasForeignContentThinking(item *Document) bool {
	content, ok := item.Get("content")
	if !ok {
		return false
	}
	var parts []json.RawMessage
	if json.Unmarshal(content, &parts) != nil {
		return false
	}
	for _, part := range parts {
		if object, err := Object(part); err == nil {
			typ, _ := rawString(object.values["type"])
			if typ == "thinking" || typ == "redacted_thinking" || typ == "reasoning" {
				return true
			}
		}
	}
	return false
}

func historyRows(rows []json.RawMessage) []byte {
	size := len(rows) + 2
	for _, row := range rows {
		size += len(row)
	}
	out := make([]byte, 0, size)
	out = append(out, '[')
	for i, row := range rows {
		if i != 0 {
			out = append(out, ',')
		}
		out = append(out, row...)
	}
	return append(out, ']')
}

func isForeignResponsesThinking(item *Document) bool {
	typ, _ := rawString(item.values["type"])
	switch typ {
	case "thinking", "redacted_thinking":
		return true
	case "reasoning":
		id, _ := rawString(item.values["id"])
		encrypted, _ := rawString(item.values["encrypted_content"])
		if encrypted != "" {
			return false
		}
		return id == "" || isSyntheticItemID(id)
	default:
		return false
	}
}

func isSyntheticItemID(id string) bool {
	index := strings.LastIndex(id, "_item_")
	if index <= 0 {
		return false
	}
	suffix := id[index+len("_item_"):]
	if suffix == "" {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		if suffix[i] < '0' || suffix[i] > '9' {
			return false
		}
	}
	return true
}

func cleanOpenAIAssistant(item *Document, route string, cleanReasoning, preserveReasoningContent bool) (edited, keep bool) {
	for _, key := range []string{"reasoning_content", "reasoning_details", "reasoning"} {
		if preserveReasoningContent && key == "reasoning_content" {
			continue
		}
		if _, exists := item.Get(key); cleanReasoning && exists {
			item.Delete(key)
			edited = true
		}
	}
	content, _ := item.Get("content")
	var parts []json.RawMessage
	removedParts := false
	if json.Unmarshal(content, &parts) == nil {
		kept := parts[:0]
		for _, part := range parts {
			if object, err := Object(part); err == nil {
				typ, _ := rawString(object.values["type"])
				if typ == "thinking" || typ == "redacted_thinking" || typ == "reasoning" {
					removedParts = true
					continue
				}
			}
			kept = append(kept, part)
		}
		if removedParts && len(kept) > 0 {
			content = historyRows(kept)
			item.SetRaw("content", content)
			return true, true
		}
	}
	if !edited && !removedParts {
		return false, true
	}
	text, _ := rawString(content)
	if !removedParts && (len(parts) > 0 || text != "") {
		return true, true
	}
	if route == ProtocolChat && hasChatAssistantPayload(item) {
		if removedParts {
			item.SetRaw("content", json.RawMessage("null"))
		}
		return true, true
	}
	return true, false
}

func hasChatToolCalls(item *Document) bool {
	var calls []json.RawMessage
	return json.Unmarshal(item.values["tool_calls"], &calls) == nil && len(calls) > 0
}

func hasChatAssistantPayload(item *Document) bool {
	if hasChatToolCalls(item) {
		return true
	}
	for _, key := range []string{"function_call", "refusal", "audio"} {
		if value, ok := item.Get(key); ok && string(value) != "null" {
			return true
		}
	}
	return false
}
