package kimi

import (
	"regexp"
	"strconv"
	"time"

	"github.com/dop251/goja"
	"sort"
	"strings"
)

type jsTokenKind uint8

const (
	jsTokIdent jsTokenKind = iota
	jsTokKeyword
	jsTokNumber
	jsTokString
	jsTokTemplate
	jsTokPunct
)

type jsLexeme struct {
	text       string
	start, end int
	kind       jsTokenKind
}

var jsReservedWords = map[string]bool{
	"as": true, "async": true, "await": true, "break": true, "case": true, "catch": true,
	"class": true, "const": true, "continue": true, "debugger": true, "default": true,
	"delete": true, "do": true, "else": true, "enum": true, "export": true, "extends": true,
	"false": true, "finally": true, "for": true, "from": true, "function": true, "get": true,
	"if": true, "import": true, "in": true, "instanceof": true, "let": true, "new": true,
	"null": true, "of": true, "return": true, "set": true, "static": true, "super": true,
	"switch": true, "this": true, "throw": true, "true": true, "try": true, "typeof": true,
	"undefined": true, "var": true, "void": true, "while": true, "with": true, "yield": true,
}

var jsRegexPrecedingWords = map[string]bool{
	"return": true, "typeof": true, "case": true, "in": true, "of": true, "new": true,
	"delete": true, "void": true, "throw": true, "yield": true, "await": true, "else": true, "do": true,
}

func isJSIdentStartByte(b byte) bool {
	return b == '_' || b == '$' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

func isJSIdentPartByte(b byte) bool {
	return isJSIdentStartByte(b) || b >= '0' && b <= '9'
}

// scanJSLexemes tokenizes JavaScript source with exact byte offsets. Comments
// and regex literal bodies are skipped entirely; string and template literals
// are emitted as single tokens with their raw source slice so callers never
// mistake a string value for a property name or import statement.
func scanJSLexemes(src string) []jsLexeme {
	return scanJSLexemesDepth(src, 0)
}

func scanJSLexemesDepth(src string, depth int) []jsLexeme {
	if depth > 32 {
		return nil
	}
	n := len(src)
	capHint := min(n/4, 4<<20)
	out := make([]jsLexeme, 0, capHint)
	var prev jsLexeme
	hasPrev := false

	regexAllowed := func() bool {
		if !hasPrev {
			return true
		}
		switch prev.kind {
		case jsTokIdent:
			return false
		case jsTokNumber, jsTokString, jsTokTemplate:
			return false
		case jsTokPunct:
			switch prev.text {
			case ")", "]", "}", "++", "--":
				return false
			}
			return true
		}
		return jsRegexPrecedingWords[prev.text]
	}

	emit := func(start, end int, kind jsTokenKind) {
		tok := jsLexeme{text: src[start:end], start: start, end: end, kind: kind}
		out = append(out, tok)
		prev = tok
		hasPrev = true
	}

	for i := 0; i < n; {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f':
			i++
			continue
		case c == '/' && i+1 < n && src[i+1] == '/':
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				return out
			}
			i += j
			continue
		case c == '/' && i+1 < n && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				return out
			}
			i += j + 4
			continue
		case c == '"' || c == '\'':
			quote := c
			j := i + 1
			for j < n {
				if src[j] == '\\' {
					j += 2
					continue
				}
				if src[j] == quote || src[j] == '\n' {
					if src[j] == quote {
						j++
					}
					break
				}
				j++
			}
			if j > n {
				j = n
			}
			emit(i, j, jsTokString)
			i = j
			continue
		case c == '`':
			j := scanTemplateEnd(src, i)
			emit(i, j, jsTokTemplate)
			i = j
			continue
		case c == '/' && regexAllowed() && i+1 < n && src[i+1] != '=' && src[i+1] != '/' && src[i+1] != '*':
			j := i + 1
			inClass := false
			closed := false
			for j < n && src[j] != '\n' {
				if src[j] == '\\' {
					j += 2
					continue
				}
				if src[j] == '[' {
					inClass = true
				} else if src[j] == ']' {
					inClass = false
				} else if src[j] == '/' && !inClass {
					j++
					for j < n && isJSIdentPartByte(src[j]) {
						j++
					}
					closed = true
					break
				}
				j++
			}
			if closed {
				prev = jsLexeme{kind: jsTokString}
				hasPrev = true
				i = j
				continue
			}
			// Not a valid regex literal; fall through to punctuation '/' handling.
		}
		if isJSIdentStartByte(c) {
			j := i + 1
			for j < n && isJSIdentPartByte(src[j]) {
				j++
			}
			kind := jsTokIdent
			if jsReservedWords[src[i:j]] {
				kind = jsTokKeyword
			}
			emit(i, j, kind)
			i = j
			continue
		}
		if c >= '0' && c <= '9' || c == '.' && i+1 < n && src[i+1] >= '0' && src[i+1] <= '9' {
			j := i + 1
			for j < n && (isJSIdentPartByte(src[j]) || src[j] == '.') {
				j++
			}
			emit(i, j, jsTokNumber)
			i = j
			continue
		}
		// Multi-character punctuators that matter for regex context (`=>`, `++`, `==`, etc.).
		matched := ""
		for _, op := range []string{"===", "!==", ">>>", "**=", "...", "=>", "==", "!=", "<=", ">=", "&&", "||", "??", "?.", "++", "--", "+=", "-=", "*=", "/=", "%=", "**", "<<", ">>"} {
			if strings.HasPrefix(src[i:], op) {
				matched = op
				break
			}
		}
		if matched != "" {
			emit(i, i+len(matched), jsTokPunct)
			i += len(matched)
			continue
		}
		emit(i, i+1, jsTokPunct)
		i++
	}
	return out
}

func jsUnquoteToken(tok string) (string, bool) {
	if len(tok) < 2 {
		return "", false
	}
	q := tok[0]
	if (q != '"' && q != '\'') || tok[len(tok)-1] != q {
		return "", false
	}
	inner := tok[1 : len(tok)-1]
	if strings.ContainsRune(inner, '\\') {
		return "", false
	}
	return inner, true
}

func jsTokenMatchesName(tok jsLexeme, name string) bool {
	if tok.kind == jsTokIdent {
		return tok.text == name
	}
	if tok.kind == jsTokString {
		v, ok := jsUnquoteToken(tok.text)
		return ok && v == name
	}
	return false
}

// jsReferencedIdentifiers lists identifier references in expression code,
// skipping `obj.prop` member names, property keys (`{ prop: ... }`) and labels,
// while including `${...}` expressions inside template literals.
func jsReferencedIdentifiers(code string) []string {
	seen := map[string]bool{}
	var visit func([]jsLexeme)
	visit = func(tokens []jsLexeme) {
		for i, tok := range tokens {
			if tok.kind == jsTokTemplate {
				inner := templateExpressionTexts(tok.text)
				for _, expr := range inner {
					visit(scanJSLexemes(expr))
				}
				continue
			}
			if tok.kind != jsTokIdent {
				continue
			}
			prev, next := "", ""
			if i > 0 {
				prev = tokens[i-1].text
			}
			if i+1 < len(tokens) {
				next = tokens[i+1].text
			}
			if prev == "." || prev == "?." {
				continue
			}
			// Non-computed property key `{ name: v }` (skip ternary `cond ? name : v`
			// by checking previous non-punct context is not `?`).
			if next == ":" && (prev == "{" || prev == "," || prev == "") {
				continue
			}
			seen[tok.text] = true
		}
	}
	visit(scanJSLexemes(code))
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func templateExpressionTexts(lit string) []string {
	if len(lit) < 2 {
		return nil
	}
	body := lit[1 : len(lit)-1]
	var out []string
	for i := 0; i < len(body); i++ {
		if body[i] == '\\' {
			i++
			continue
		}
		if body[i] != '$' || i+1 >= len(body) || body[i+1] != '{' {
			continue
		}
		start := i + 2
		depth := 1
		j := start
		var quote byte
		for ; j < len(body) && depth > 0; j++ {
			ch := body[j]
			if quote != 0 {
				if ch == '\\' {
					j++
				} else if ch == quote {
					quote = 0
				}
				continue
			}
			switch ch {
			case '\\':
				j++
			case '"', '\'', '`':
				quote = ch
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		if depth == 0 && j >= 1 {
			out = append(out, body[start:j-1])
			i = j - 1
		}
	}
	return out
}

func scanTemplateEnd(src string, start int) int {
	n := len(src)
	depth := 0 // ${ ... } brace depth inside template
	for i := start + 1; i < n; i++ {
		c := src[i]
		if c == '\\' {
			i++
			continue
		}
		if depth == 0 {
			if c == '`' {
				return i + 1
			}
			if c == '$' && i+1 < n && src[i+1] == '{' {
				depth = 1
				i++
			}
			continue
		}
		switch c {
		case '"', '\'':
			q := c
			for i+1 < n {
				i++
				if src[i] == '\\' {
					i++
					continue
				}
				if src[i] == q {
					break
				}
			}
		case '`':
			i = scanTemplateEnd(src, i) - 1
		case '{':
			depth++
		case '}':
			depth--
		}
	}
	return n
}

// moduleStringDecoder builds a safe decode function for an obfuscated JS module
// whose string table uses `var` or `const` and may appear after imports. Only
// the literal string array function, the arithmetic offset decoder function and
// the pure push/shift rotation IIFE are executed inside an isolated sandbox with
// a strict time budget; module business code is never executed.
func moduleStringDecoder(source string) (func(string) string, map[string]bool) {
	identity := func(s string) string { return s }
	matches := tableFuncLooseRe.FindAllStringSubmatchIndex(source, -1)
	for _, m := range matches {
		name := source[m[2]:m[3]]
		braceRel := indexByteFrom(source, m[0], '{')
		if braceRel < 0 {
			continue
		}
		end := braceEndOf(source, braceRel)
		if end <= braceRel || end-m[0] > maxFunctionBytes*4 {
			continue
		}
		fnSrc := source[m[0]:end]
		_, arrStart, arrEnd, ok := literalArrayInFunction(fnSrc)
		if !ok {
			continue
		}
		tableLiteral := fnSrc[arrStart:arrEnd]

		// Find rotation bootstrap `})(NAME, target)` whose body calls shift/push.
		// braceEndOf returns index AFTER `}`; `}` itself is at re-1 and `)` at re.
		type boot struct {
			startParen int
			target     string
			endPos     int
		}
		var boots []boot
		idx := 0
		for {
			j := strings.Index(source[idx:], "function")
			if j < 0 {
				break
			}
			fnPos := idx + j
			idx = fnPos + len("function")
			rb := indexByteFrom(source, fnPos, '{')
			if rb < 0 || rb-fnPos > 200 {
				continue
			}
			re := braceEndOf(source, rb)
			if re <= rb || re-rb > 8000 {
				continue
			}
			scanFrom := re - 1 // points at `}`
			if scanFrom+3 > len(source) || !strings.HasPrefix(source[scanFrom:], "})") {
				continue
			}
			p := scanFrom + 2 // skip `})`
			for p < len(source) && isJSSpaceByte(source[p]) {
				p++
			}
			if p >= len(source) || source[p] != '(' {
				continue
			}
			p++
			for p < len(source) && isJSSpaceByte(source[p]) {
				p++
			}
			if !strings.HasPrefix(source[p:], name) {
				continue
			}
			p += len(name)
			for p < len(source) && isJSSpaceByte(source[p]) {
				p++
			}
			if p >= len(source) || source[p] != ',' {
				continue
			}
			p++
			for p < len(source) && isJSSpaceByte(source[p]) {
				p++
			}
			digitStart := p
			for p < len(source) && source[p] >= '0' && source[p] <= '9' {
				p++
			}
			if p == digitStart {
				continue
			}
			digitEnd := p
			for p < len(source) && isJSSpaceByte(source[p]) {
				p++
			}
			if p >= len(source) || source[p] != ')' {
				continue
			}
			bodyText := source[rb:re]
			if !strings.Contains(bodyText, "shift") && !strings.Contains(bodyText, "push") {
				continue
			}
			sp := fnPos
			for sp > 0 && isJSSpaceByte(source[sp-1]) {
				sp--
			}
			if sp > 0 && source[sp-1] == '(' {
				sp--
			}
			boots = append(boots, boot{startParen: sp, target: source[digitStart:digitEnd], endPos: p + 1})
		}
		if len(boots) == 0 {
			continue
		}
		b0 := boots[0]
		bootstrap := source[b0.startParen:b0.endPos]
		// Ensure bootstrap ends with `);` and is balanced; never append an extra `)` if already closed.
		bootstrap = strings.TrimSpace(bootstrap)
		if strings.HasSuffix(bootstrap, ";") {
			bootstrap = strings.TrimSpace(strings.TrimSuffix(bootstrap, ";"))
		}
		if !strings.HasSuffix(bootstrap, ")") {
			continue
		}

		decMatches := decoderFuncLooseRe.FindAllStringSubmatchIndex(source, -1)
		for _, dm := range decMatches {
			decName := source[dm[2]:dm[3]]
			dBrace := indexByteFrom(source, dm[0], '{')
			if dBrace < 0 {
				continue
			}
			dEnd := braceEndOf(source, dBrace)
			if dEnd <= dBrace || dEnd-dm[0] > 4000 {
				continue
			}
			decSrc := source[dm[0]:dEnd]
			if !strings.Contains(decSrc, name+"()") {
				continue
			}
			offset, ok := decoderOffsetOf(decSrc)
			if !ok {
				continue
			}
			aliasSet := map[string]bool{decName: true}
			toks := scanJSLexemes(source)
			for i := 0; i+2 < len(toks); i++ {
				if toks[i+1].text == "=" && toks[i+2].text == decName && toks[i].kind == jsTokIdent {
					aliasSet[toks[i].text] = true
				}
			}

			vm := goja.New()
			vm.SetMaxCallStackSize(512)
			if newSandbox(vm) != nil {
				return identity, nil
			}
			// Share ONE array instance across table() calls so rotation mutates it in place.
			cleanTable := "var __kwpSharedTable = " + tableLiteral + ";\n" +
				"function " + name + "() { return __kwpSharedTable; }\n"
			cleanDec := "function " + decName + "(a, b) { a = a - " + strconv.Itoa(offset) + "; return " + name + "()[a]; }\n"
			script := cleanTable + cleanDec + bootstrap
			okRun := guard(vm, 3*time.Second, func() error {
				_, err := vm.RunString(script)
				return err
			})
			if okRun != nil {
				return identity, nil
			}
			callable, ok := goja.AssertFunction(vm.Get(decName))
			if !ok {
				return identity, nil
			}
			memo := map[int]string{}
			lookup := func(v int) (string, bool) {
				if s, ok := memo[v]; ok {
					return s, ok
				}
				if len(memo) > 50000 {
					return "", false
				}
				val, err := callable(goja.Undefined(), vm.ToValue(v))
				if err != nil || val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
					return "", false
				}
				s := val.String()
				memo[v] = s
				return s, true
			}
			if _, ok := lookup(offset); !ok {
				return identity, nil
			}
			return func(src string) string {
				return decodeSource(src, aliasSet, lookup)
			}, aliasSet
		}
	}
	return identity, nil
}

func indexByteFrom(s string, from int, b byte) int {
	if from < 0 || from > len(s) {
		return -1
	}
	i := strings.IndexByte(s[from:], b)
	if i < 0 {
		return -1
	}
	return from + i
}

func indexStringFrom(s string, from int, sub string) int {
	if from < 0 || from > len(s) {
		return -1
	}
	i := strings.Index(s[from:], sub)
	if i < 0 {
		return -1
	}
	return from + i
}

var (
	tableFuncLooseRe   = regexp.MustCompile(`function\s+([A-Za-z_$][\w$]*)\s*\(\s*\)\s*\{[\s\S]{0,200}?[\w$]+\s*=\s*\[`)
	decoderFuncLooseRe = regexp.MustCompile(`function\s+([A-Za-z_$][\w$]*)\s*\(\s*([A-Za-z_$][\w$]*)\s*,\s*([A-Za-z_$][\w$]*)\s*\)`)
)

func literalArrayInFunction(fnSrc string) (string, int, int, bool) {
	eq := strings.IndexByte(fnSrc, '[')
	if eq < 0 {
		return "", 0, 0, false
	}
	// Find matching `]` respecting quotes.
	depth := 0
	var quote byte
	for i := eq; i < len(fnSrc); i++ {
		c := fnSrc[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return "", eq, i + 1, true
			}
		}
	}
	return "", 0, 0, false
}

func decoderOffsetOf(decSrc string) (int, bool) {
	re := regexp.MustCompile(`=\s*[A-Za-z_$][\w$]*\s*-\s*(\d+)`)
	m := re.FindStringSubmatch(decSrc)
	if m == nil {
		// Also match `a -= N`
		re2 := regexp.MustCompile(`-=\s*(\d+)`)
		m2 := re2.FindStringSubmatch(decSrc)
		if m2 == nil {
			return 0, false
		}
		n, err := strconv.Atoi(m2[1])
		return n, err == nil
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

func isJSSpaceByte(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }
