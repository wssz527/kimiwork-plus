package core

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/wssz527/kimiwork-plus/internal/protocol"
	"golang.org/x/text/unicode/norm"
)

func SearchModels(presetID, query string) Document {
	return SearchCatalog(Preset(presetID), nil, query)
}
func SearchCatalog(preset map[string]any, discovery Document, query string) Document {
	originals := map[string]map[string]any{}
	discovered := map[string]map[string]any{}
	order := []string{}
	for _, v := range Rows(preset["models"]) {
		m := Object(v)
		id := String(m["id"])
		if id != "" {
			if originals[id] == nil {
				order = append(order, id)
			}
			originals[id] = m
		}
	}
	for _, v := range Rows(discovery["models"]) {
		m := Object(v)
		id := String(m["id"])
		if id != "" {
			if originals[id] == nil && discovered[id] == nil {
				order = append(order, id)
			}
			discovered[id] = m
		}
	}
	sourceURL := String(discovery["sourceURL"])
	if strings.TrimSpace(query) == "" {
		out := make([]any, 0, min(len(order), 20))
		for _, id := range order[:min(len(order), 20)] {
			out = append(out, mergeCandidate(id, preset, originals[id], discovered[id], sourceURL))
		}
		return Document{"query": query, "models": out}
	}
	q := normalizeSearch(query)
	type match struct {
		id    string
		tier  int
		score float64
	}
	matches := []match{}
	qr := []rune(q)
	qr = qr[:min(len(qr), 64)]
	limit := max(1, min(4, (len(qr)+2)/3))
	for _, modelID := range order {
		old, live := originals[modelID], discovered[modelID]
		id := normalizeSearch(modelID)
		name, exists := live["name"]
		if !exists {
			name = old["name"]
		}
		labels := []string{normalizeSearch(String(name))}
		for _, aliases := range [2][]any{Rows(old["aliases"]), Rows(live["aliases"])} {
			for _, alias := range aliases {
				if name := String(alias); name != "" {
					labels = append(labels, normalizeSearch(name))
				}
			}
		}
		labelsWithID := append(labels, id)
		tier := 4
		score := math.Inf(1)
		if id == q {
			tier = 0
			score = 0
		} else {
			for _, s := range labels {
				if s == q && q != "" {
					tier = 1
					score = 0
				}
			}
			if tier > 1 && len(q) >= 2 {
				for _, s := range labelsWithID {
					if strings.HasPrefix(s, q) {
						tier = 2
						score = 0
					}
				}
			}
			if tier > 2 && len(qr) >= 3 {
				for _, s := range labelsWithID {
					if s == "" {
						continue
					}
					candidate := []rune(s)
					n := math.Inf(1)
					if strings.Contains(s, q) {
						n = 0.5 + math.Min(1, float64(max(0, len(candidate)-len(qr)))/1000)
					} else {
						candidate = candidate[:min(len(candidate), 128)]
						distance := editDistanceBounded(qr, candidate, limit)
						if distance <= limit {
							n = 1 + float64(distance) + math.Abs(float64(len(candidate)-len(qr)))/1000
						}
					}
					score = math.Min(score, n)
				}
				if !math.IsInf(score, 1) {
					tier = 3
				}
			}
		}
		if tier < 4 {
			matches = append(matches, match{modelID, tier, score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].tier != matches[j].tier {
			return matches[i].tier < matches[j].tier
		}
		return matches[i].score < matches[j].score
	})
	out := make([]any, 0, min(len(matches), 20))
	for _, m := range matches[:min(len(matches), 20)] {
		out = append(out, mergeCandidate(m.id, preset, originals[m.id], discovered[m.id], sourceURL))
	}
	return Document{"query": query, "models": out}
}
func normalizeSearch(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			s = norm.NFKC.String(s)
			break
		}
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}
func editDistanceBounded(a, b []rune, limit int) int {
	if len(a) > len(b)+limit || len(b) > len(a)+limit {
		return limit + 1
	}
	var rows [2][129]int
	previous, current := rows[0][:len(b)+1], rows[1][:len(b)+1]
	for j := range previous {
		previous[j] = j
	}
	for i, x := range a {
		current[0] = i + 1
		rowMin := current[0]
		for j, y := range b {
			cost := 0
			if x != y {
				cost = 1
			}
			current[j+1] = min(previous[j+1]+1, current[j]+1, previous[j]+cost)
			rowMin = min(rowMin, current[j+1])
		}
		if rowMin > limit {
			return limit + 1
		}
		previous, current = current, previous
	}
	return previous[len(b)]
}
func mergeCandidate(id string, preset, old, live map[string]any, url string) Document {
	out := Document{"id": id}
	sources := Document{}
	sourceFor := func(kind string, row map[string]any) Document {
		d := Document{"kind": kind}
		for _, v := range []any{preset["source"], row["source"]} {
			for _, k := range []string{"url", "checkedAt"} {
				if value := String(Object(v)[k]); value != "" {
					d[k] = value
				}
			}
		}
		if kind == "discovery" && url != "" {
			d["url"] = url
		}
		return d
	}
	for _, field := range []string{"name", "contextWindow", "maxOutputTokens", "tools", "reasoning", "inputModalities", "reasoningEfforts", "protocols", "description"} {
		kind := "preset"
		v, ok := live[field]
		if ok {
			kind = "discovery"
		} else {
			v, ok = old[field]
		}
		if ok {
			out[field] = v
			if sources[kind] == nil {
				row := old
				if kind == "discovery" {
					row = live
				}
				sources[kind] = sourceFor(kind, row)
			}
			if field == "contextWindow" {
				out["metadataSource"] = sources[kind]
			}
		}
	}
	if wire := String(old["upstreamProtocol"]); wire != "" {
		out["upstreamProtocol"] = wire
	} else if wire := String(preset["upstreamProtocol"]); wire != "" {
		out["upstreamProtocol"] = wire
	}
	aliases := append(append([]any{}, Rows(old["aliases"])...), Rows(live["aliases"])...)
	aliases = protocol.UniqueCatalogStrings(aliases, len(aliases), len(aliases), func(s string) bool { return s != "" })
	if len(aliases) > 0 {
		out["aliases"] = aliases
	}
	for _, pair := range []struct {
		kind string
		row  map[string]any
	}{{"preset", old}, {"discovery", live}} {
		if len(Rows(pair.row["aliases"])) > 0 {
			sources[pair.kind] = sourceFor(pair.kind, pair.row)
		}
	}
	if len(sources) > 0 {
		out["sources"] = sources
	}
	if s := live["source"]; s != nil {
		out["source"] = s
	} else if s := old["source"]; s != nil {
		out["source"] = s
	}
	return out
}
