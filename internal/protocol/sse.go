package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"unicode/utf8"
)

var streamBuffers = sync.Pool{New: func() any { return new([32 * 1024]byte) }}

// sseReader keeps only the unfinished line. UTF-8 bytes are decoded after line
// assembly, so even a rune split across reads reaches the JSON parser intact.
type sseReader struct {
	pending []byte
	skip    bool
	cr      bool
}

func (r *sseReader) push(chunk []byte, limit int, line func([]byte, bool) bool) {
	for len(chunk) != 0 {
		if r.cr {
			r.cr = false
			if chunk[0] == '\n' {
				chunk = chunk[1:]
				continue
			}
		}
		end := bytes.IndexAny(chunk, "\r\n")
		part := chunk
		if end >= 0 {
			part = chunk[:end]
		}
		if !r.skip {
			if len(part) > limit-len(r.pending) {
				r.pending = nil
				r.skip = true
				if !line(nil, true) {
					return
				}
			} else if end < 0 {
				r.pending = append(r.pending, part...)
			} else {
				if len(r.pending) > 0 {
					r.pending = append(r.pending, part...)
					part = r.pending
				}
				if !line(part, false) {
					return
				}
				if cap(r.pending) > 64*1024 {
					r.pending = nil
				} else {
					r.pending = r.pending[:0]
				}
			}
		}
		if end < 0 {
			return
		}
		r.skip = false
		r.cr = chunk[end] == '\r'
		chunk = chunk[end+1:]
	}
}

func (r *sseReader) end(line func([]byte, bool) bool) {
	if len(r.pending) != 0 {
		line(r.pending, false)
	}
	*r = sseReader{}
}

type sseEvents struct {
	lines     sseReader
	name      string
	data      []byte
	dataLines int
}

func (s *sseEvents) handle(line []byte, limit int, event func(string, map[string]any) []byte, fail func(string, string) []byte) []byte {
	if len(line) != 0 {
		switch {
		case bytes.HasPrefix(line, []byte("event:")):
			s.name = string(bytes.TrimSpace(line[6:]))
		case bytes.HasPrefix(line, []byte("data:")):
			value := bytes.TrimSpace(line[5:])
			if len(value) > limit-len(s.data) || (s.dataLines > 0 && len(value) == limit-len(s.data)) {
				return fail("upstream_event_too_large", "upstream_sse_event_too_large")
			}
			if s.dataLines > 0 {
				s.data = append(s.data, '\n')
			}
			s.data = append(s.data, value...)
			s.dataLines++
		}
		return nil
	}
	name, raw := s.name, s.data
	s.name = ""
	s.dataLines = 0
	if cap(s.data) > 64*1024 {
		s.data = nil
	} else {
		s.data = s.data[:0]
	}
	if len(raw) == 0 || bytes.Equal(raw, []byte("[DONE]")) {
		return nil
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return fail("invalid_upstream_event", "upstream_sse_json_invalid")
	}
	if typ, _ := value["type"].(string); typ != "" {
		name = typ
	}
	return event(name, value)
}

func (s *sseEvents) translate(chunk []byte, final bool, limit int, closed func() bool, event func(string, map[string]any) []byte, fail func(string, string) []byte) []byte {
	var output []byte
	line := func(line []byte, oversized bool) bool {
		if oversized {
			output = append(output, fail("upstream_event_too_large", "upstream_sse_event_too_large")...)
		} else {
			output = append(output, s.handle(line, limit, event, fail)...)
		}
		return !closed()
	}
	if final {
		s.lines.end(line)
		if !closed() {
			line(nil, false)
		}
		if !closed() {
			output = append(output, fail("incomplete_stream", "upstream_message_stop_missing")...)
		}
	} else {
		s.lines.push(chunk, limit, line)
	}
	if closed() {
		*s = sseEvents{}
	}
	return output
}

func truncateUTF8(s string, limit int) string {
	if len(s) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return s
}

func replaceStreamText(target *strings.Builder, value string) {
	target.Reset()
	target.WriteString(value)
}

type chatDeltaPacket struct {
	Choices [1]chatDeltaChoice `json:"choices"`
	ID      string             `json:"id,omitempty"`
	Model   string             `json:"model,omitempty"`
	Object  string             `json:"object,omitempty"`
}

type chatDeltaChoice struct {
	Delta        chatDeltaFields `json:"delta"`
	FinishReason string          `json:"finish_reason,omitempty"`
	Index        int             `json:"index"`
}

type chatDeltaFields struct {
	Content   *string         `json:"content,omitempty"`
	Reasoning *string         `json:"reasoning_content,omitempty"`
	Role      string          `json:"role,omitempty"`
	Tools     []chatToolDelta `json:"tool_calls,omitempty"`
}

type chatToolDelta struct {
	Function chatFunctionDelta `json:"function"`
	ID       *string           `json:"id,omitempty"`
	Index    int               `json:"index"`
	Type     string            `json:"type,omitempty"`
}

type chatFunctionDelta struct {
	Arguments string  `json:"arguments"`
	Name      *string `json:"name,omitempty"`
}

func writeSSEData(payload any) []byte {
	b, _ := json.Marshal(payload)
	frame := make([]byte, 0, len(b)+8)
	frame = append(frame, "data: "...)
	frame = append(frame, b...)
	return append(frame, '\n', '\n')
}

func (d chatDeltaPacket) frame() []byte { return writeSSEData(d) }

func argumentsDeltaFields(index int, text string) chatDeltaFields {
	return chatDeltaFields{Tools: []chatToolDelta{{Index: index, Function: chatFunctionDelta{Arguments: text}}}}
}
