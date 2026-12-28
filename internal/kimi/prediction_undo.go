package kimi

import (
	"encoding/json"
	"slices"
)

// Work's switch offsets count every original wire line, including display and
// configuration records which must never be replayed in the isolated session.
type predictionAnchor struct {
	line, index    int
	branch, prompt string
	turn           *int64
}

type predictionUndo struct {
	branch      string
	seen        map[string]bool
	anchors     []predictionAnchor
	lines       []int
	switchTo    string
	base, count int
	waiting     string
}

type predictionRecord struct {
	Type, AgentID, ModelAlias, Model, UsageScope, ThinkingEffort, ThinkingLevel, PromptID, Reason string
	TurnID                                                                                        *int64
	Time                                                                                          int64
	Origin                                                                                        struct{ Kind, Trigger string }
	Trigger, MessageID                                                                            string
}

func (u *predictionUndo) add(r predictionRecord, line int) {
	switch r.Type {
	case "context.clear", "context.apply_compaction":
		u.anchors = nil
	case "turn.prompt", "turn.steer":
		kind := r.Origin.Kind
		if r.Trigger != "continue" && (kind == "user" || kind == "" || (kind == "skill_activation" || kind == "plugin_command") && r.Origin.Trigger == "user-slash") {
			id, turn := r.PromptID, r.TurnID
			if r.Type == "turn.steer" {
				id, turn = r.MessageID, nil
			}
			u.anchors = append(u.anchors, predictionAnchor{line, len(u.lines), u.branch, id, turn})
		}
	}
	u.lines = append(u.lines, line)
}

func (u *predictionUndo) apply(f *predictionFrame, line int, data []byte) bool {
	var r struct {
		Type, AgentID, Branch, Reason string
		Turns, Count, LegacyUndoLine  int
		FromTurnID                    *int64
		Base                          struct {
			Branch string
			Line   *int
		}
	}
	if json.Unmarshal(data, &r) != nil || r.AgentID != "main" || u.waiting != "" && r.Type != u.waiting {
		return false
	}
	switch r.Type {
	case "agent.switched":
		if r.Reason != "undo" || r.Branch == "" || u.seen[r.Branch] || r.LegacyUndoLine != line+1 || r.Turns <= 0 || r.Turns > len(u.anchors) || r.Base.Line == nil {
			return false
		}
		a := u.anchors[len(u.anchors)-r.Turns]
		if r.Base.Branch != a.branch || *r.Base.Line < 0 || *r.Base.Line >= a.line {
			return false
		}
		u.switchTo, u.base, u.count, u.waiting = r.Branch, *r.Base.Line, r.Turns, "context.undo"
	case "context.undo":
		if r.Count <= 0 || r.Count > len(u.anchors) || u.switchTo != "" && u.count != r.Count {
			return false
		}
		u.count, u.waiting = r.Count, "context.undone"
	case "context.undone":
		if u.waiting != r.Type || r.Turns != u.count || r.FromTurnID == nil || *r.FromTurnID < 0 {
			return false
		}
		i := len(u.anchors) - u.count
		a := u.anchors[i]
		if a.turn != nil && *a.turn != *r.FromTurnID || a.turn == nil && u.switchTo == "" {
			return false
		}
		cut := a.index
		// A prompt can own messages injected just before turn.prompt. Include
		// those in the cut even for older logs with only the undo pair.
		for cut > 0 && a.prompt != "" {
			var prev struct {
				Type    string
				Message struct {
					ID, Role string
					Origin   struct{ Kind, OwnerPromptID string }
				}
			}
			if json.Unmarshal(f.Records[cut-1], &prev) != nil || prev.Type != "context.append_message" {
				break
			}
			m := prev.Message
			if !(m.Role == "user" && m.ID == a.prompt || m.Origin.Kind == "injection" && m.Origin.OwnerPromptID == a.prompt) {
				break
			}
			cut--
		}
		if u.switchTo != "" {
			if n, _ := slices.BinarySearch(u.lines, u.base+1); n != cut {
				return false
			}
			u.branch = u.switchTo
			u.seen[u.branch] = true
		}
		f.Records = f.Records[:cut]
		u.lines, u.anchors = u.lines[:cut], u.anchors[:i]
		u.switchTo, u.waiting, u.count = "", "", 0
	default:
		return false
	}
	return true
}
