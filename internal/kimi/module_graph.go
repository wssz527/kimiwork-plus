package kimi

import (
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxModuleDepth       = 8
	maxModuleFiles       = 128
	maxSingleModuleBytes = 16 << 20
	maxModuleGraphBytes  = 32 << 20
	maxModuleTotalSource = 1 << 20
)

type esmImportBinding struct {
	specifier string
	exported  string
}

type esmExportTarget struct {
	specifier string
	local     string
}

type moduleDeclInfo struct {
	imports     map[string]esmImportBinding
	importSpecs []string
	exports     map[string]esmExportTarget
	starSpecs   []string
	defaultExpr string
	funcs       map[string]string
	constOrder  []string
	constExprs  map[string]string
}

// scanModuleDecls extracts top-level ESM imports, exports, function declarations
// and const declarations using the token lexer, so multi-line statements,
// comments, regex literals and `export const` prefixes never break parsing.
func scanModuleDecls(source string) moduleDeclInfo {
	info := moduleDeclInfo{
		imports:    map[string]esmImportBinding{},
		exports:    map[string]esmExportTarget{},
		funcs:      map[string]string{},
		constExprs: map[string]string{},
	}
	tokens := scanJSLexemes(source)
	n := len(tokens)

	matchPair := func(openIdx int, open, close string) int {
		d := 0
		for i := openIdx; i < n; i++ {
			if tokens[i].kind != jsTokPunct {
				continue
			}
			switch tokens[i].text {
			case open:
				d++
			case close:
				d--
				if d == 0 {
					return i
				}
			}
		}
		return -1
	}

	addBindingList := func(openIdx int, closeIdx int, spec string, target map[string]esmImportBinding, isImport bool) {
		for i := openIdx + 1; i < closeIdx; i++ {
			t := tokens[i]
			if t.text == "," || t.text == "as" {
				continue
			}
			// Reject string-literal export/import names unless valid identifiers.
			name := t.text
			if t.kind == jsTokString {
				unq, ok := jsUnquoteToken(t.text)
				if !ok {
					continue
				}
				name = unq
			}
			if !isJSIdentifier(name) {
				continue
			}
			local, exported := name, name
			if i+2 < closeIdx && tokens[i+1].text == "as" {
				nt := tokens[i+2]
				bindName := nt.text
				if nt.kind == jsTokString {
					if uq, ok := jsUnquoteToken(nt.text); ok {
						bindName = uq
					}
				}
				if isImport {
					// import { exported as local } -> binds local to exported
					local = bindName
					exported = name
				} else {
					// export { local as exported } -> exports local as exported
					local = name
					exported = bindName
				}
				i += 2
			}
			if !isJSIdentifier(exported) || !isJSIdentifier(local) {
				continue
			}
			if target == nil {
				continue
			}
			if isImport {
				target[local] = esmImportBinding{specifier: spec, exported: exported}
			}
		}
	}

	braceDepth := 0
	for i := 0; i < n; i++ {
		t := tokens[i]
		if t.kind == jsTokPunct {
			switch t.text {
			case "{", "(":
				// Track only curly depth for module top-level; parens/brackets are paired below.
				if t.text == "{" {
					braceDepth++
				}
			case "}":
				if t.text == "}" {
					braceDepth--
					if braceDepth < 0 {
						braceDepth = 0
					}
				}
			}
		}
		if braceDepth != 0 || t.kind != jsTokKeyword {
			continue
		}
		switch t.text {
		case "import":
			// Only static imports (not dynamic import() or import.meta).
			if i+1 >= n || tokens[i+1].text == "(" || tokens[i+1].text == "." {
				continue
			}
			j := i + 1
			// Side-effect import: import "mod";
			if tokens[j].kind == jsTokString {
				spec, ok := jsUnquoteToken(tokens[j].text)
				if ok {
					info.importSpecs = append(info.importSpecs, spec)
				}
				continue
			}
			// Scan until `from` "spec" (single import statement may have 100+ bindings).
			end := j
			foundFrom := false
			for end < n {
				if tokens[end].text == ";" {
					break
				}
				if tokens[end].text == "from" && end+1 < n && tokens[end+1].kind == jsTokString {
					foundFrom = true
					break
				}
				end++
			}
			if !foundFrom || end <= j {
				continue
			}
			spec, ok := jsUnquoteToken(tokens[end+1].text)
			if !ok {
				continue
			}
			info.importSpecs = append(info.importSpecs, spec)
			// Default binding: import foo, { bar as baz } from ...
			if tokens[j].kind == jsTokIdent && tokens[j].text != "{" && tokens[j].text != "*" {
				info.imports[tokens[j].text] = esmImportBinding{specifier: spec, exported: "default"}
				j++
				if j < end && tokens[j].text == "," {
					j++
				}
			}
			if j < end && tokens[j].text == "*" && j+2 < end && tokens[j+1].text == "as" {
				if isJSIdentifier(tokens[j+2].text) {
					info.imports[tokens[j+2].text] = esmImportBinding{specifier: spec, exported: "*"}
				}
			} else if j < end && tokens[j].text == "{" {
				closeIdx := matchPair(j, "{", "}")
				if closeIdx > j && closeIdx < end {
					addBindingList(j, closeIdx, spec, info.imports, true)
				}
			}
			continue

		case "export":
			if i+1 >= n {
				continue
			}
			next := tokens[i+1]
			if next.text == "default" {
				// export default <expr or identifier or function>
				j := i + 2
				if j < n {
					if tokens[j].text == "function" || tokens[j].text == "class" {
						if tokens[j].text == "function" {
							if fnName, _, ok := extractTopLevelFunction(source, tokens, j); ok {
								info.defaultExpr = fnName
							}
						}
					} else {
						end := statementEndTokenSrc(source, tokens, j)
						startB := tokens[j].start
						endB := tokens[end-1].end
						if endB > startB && endB <= len(source) {
							raw := strings.TrimSpace(source[startB:endB])
							raw = strings.TrimSuffix(raw, ";")
							info.defaultExpr = strings.TrimSpace(raw)
						}
					}
				}
				continue
			}
			if next.text == "*" {
				for j := i + 2; j < n && j < i+12; j++ {
					if tokens[j].text == ";" {
						break
					}
					if tokens[j].kind == jsTokString {
						if spec, ok := jsUnquoteToken(tokens[j].text); ok {
							info.starSpecs = append(info.starSpecs, spec)
						}
						break
					}
				}
				continue
			}
			if next.text == "{" {
				closeIdx := matchPair(i+1, "{", "}")
				if closeIdx < 0 {
					continue
				}
				spec := ""
				after := closeIdx + 1
				if after+1 < n && tokens[after].text == "from" && tokens[after+1].kind == jsTokString {
					spec, _ = jsUnquoteToken(tokens[after+1].text)
					if spec != "" {
						info.importSpecs = append(info.importSpecs, spec)
					}
				}
				for k := i + 2; k < closeIdx; k++ {
					lt := tokens[k]
					if lt.text == "," || lt.text == "as" {
						continue
					}
					local := lt.text
					if lt.kind == jsTokString {
						unq, ok := jsUnquoteToken(lt.text)
						if !ok {
							continue
						}
						local = unq
					}
					if !isJSIdentifier(local) {
						continue
					}
					exported := local
					if k+2 < closeIdx && tokens[k+1].text == "as" {
						nt := tokens[k+2]
						exp := nt.text
						if nt.kind == jsTokString {
							unq, ok := jsUnquoteToken(nt.text)
							if !ok {
								continue
							}
							exp = unq
						}
						if isJSIdentifier(exp) {
							exported = exp
						}
						k += 2
					}
					info.exports[exported] = esmExportTarget{specifier: spec, local: local}
				}
				continue
			}
			// export [async] function name / export const ... / export let ...
			j := i + 1
			if tokens[j].text == "async" && j+1 < n {
				j++
			}
			kw := tokens[j].text
			if kw == "function" {
				k := j + 1
				if k < n && tokens[k].text == "*" {
					k++
				}
				if k < n && isJSIdentifier(tokens[k].text) {
					info.exports[tokens[k].text] = esmExportTarget{local: tokens[k].text}
				}
			} else if kw == "const" || kw == "let" || kw == "var" {
				collectVarNamesAfterKeyword(source, tokens, j, info.exports, true, nil)
			}
			continue

		case "function":
			if fnName, src, ok := extractTopLevelFunction(source, tokens, i); ok {
				if _, exists := info.funcs[fnName]; !exists {
					info.funcs[fnName] = src
				}
			}
			continue

		case "const", "let", "var":
			if t.text == "const" {
				collectVarNamesAfterKeyword(source, tokens, i, nil, false, info.constOrder)
			}
			collectConstExprs(source, tokens, i, info.constExprs, &info.constOrder)
		}
	}
	return info
}

func collectVarNamesAfterKeyword(source string, tokens []jsLexeme, kwIdx int, exports map[string]esmExportTarget, isExport bool, _ []string) {
	end := statementEndTokenSrc(source, tokens, kwIdx)
	if end <= kwIdx {
		return
	}
	expectBinding := true
	depth := 0
	for i := kwIdx + 1; i < end; i++ {
		t := tokens[i]
		if depth == 0 {
			if expectBinding {
				if t.kind == jsTokIdent && isJSIdentifier(t.text) {
					if exports != nil && isExport {
						exports[t.text] = esmExportTarget{local: t.text}
					}
					expectBinding = false
				} else if t.text == "{" || t.text == "[" {
					// Destructuring export: walk identifiers inside pattern up to '='.
					closeSym := "}"
					if t.text == "[" {
						closeSym = "]"
					}
					d2 := 0
					for j := i; j < end; j++ {
						if tokens[j].text == t.text {
							d2++
						} else if tokens[j].text == closeSym {
							d2--
							if d2 == 0 {
								i = j
								break
							}
						}
						if exports != nil && tokens[j].kind == jsTokIdent && tokens[j].text != "as" {
							exports[tokens[j].text] = esmExportTarget{local: tokens[j].text}
						}
					}
					expectBinding = false
				}
			}
			if t.text == "," {
				expectBinding = true
			}
		}
		switch t.text {
		case "(", "[":
			depth++
		case ")", "]":
			depth--
		case "{":
			// Skip object literal in initializer, but keep comma tracking outside braces too.
			if closeIdx := matchCurlyTokens(tokens, i, end); closeIdx > i {
				i = closeIdx
				continue
			}
		}
	}
}

func matchCurlyTokens(tokens []jsLexeme, openIdx, limit int) int {
	d := 0
	for i := openIdx; i < limit && i < len(tokens); i++ {
		if tokens[i].text == "{" {
			d++
		} else if tokens[i].text == "}" {
			d--
			if d == 0 {
				return i
			}
		}
	}
	return -1
}

func statementEndTokenSrc(source string, tokens []jsLexeme, kwIdx int) int {
	n := len(tokens)
	depth := 0
	for i := kwIdx + 1; i < n; i++ {
		t := tokens[i]
		if depth == 0 {
			if t.text == ";" {
				return i
			}
			if i > kwIdx+1 {
				switch t.text {
				case "const", "let", "var", "function", "class", "import", "export", "if", "for", "while", "return", "try", "switch", "throw":
					return i
				}
				prevTok := tokens[i-1]
				if t.start > prevTok.end {
					gap := source[prevTok.end:t.start]
					if strings.ContainsRune(gap, '\n') && !continuesExpression(tokens, i, prevTok) {
						return i
					}
				}
			}
		}
		switch t.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return n
}

func continuesExpression(tokens []jsLexeme, i int, prevTok jsLexeme) bool {
	t := tokens[i]
	// Current token starts with operator or `.` / `(` call or `[` index -> continues previous line.
	switch t.text {
	case ".", "?.", "(", "[", ",", "+", "-", "*", "/", "%", "&&", "||", "??", "==", "===", "!=", "!==", "<", ">", "<=", ">=", "?", ":", "=>", "**":
		return true
	}
	switch prevTok.text {
	case "=", ",", "(", "[", "{", "+", "-", "*", "/", "%", "&&", "||", "??", "==", "===", "!=", "!==", "<", ">", "<=", ">=", "?", ":", "=>", "**":
		return true
	}
	return false
}

func extractTopLevelFunction(source string, tokens []jsLexeme, fnIdx int) (string, string, bool) {
	n := len(tokens)
	i := fnIdx + 1
	if i < n && tokens[i].text == "*" {
		i++
	}
	if i >= n || tokens[i].kind != jsTokIdent {
		return "", "", false
	}
	name := tokens[i].text
	i++
	if i >= n || tokens[i].text != "(" {
		return "", "", false
	}
	pdepth := 0
	j := i
	for ; j < n; j++ {
		if tokens[j].text == "(" {
			pdepth++
		} else if tokens[j].text == ")" {
			pdepth--
			if pdepth == 0 {
				j++
				break
			}
		}
	}
	// Skip return type annotation if TS-style (rare in shipped JS).
	for j < n && tokens[j].text != "{" {
		j++
		if j-fnIdx > 2000 {
			return "", "", false
		}
	}
	if j >= n {
		return "", "", false
	}
	bdepth := 0
	endIdx := -1
	for k := j; k < n; k++ {
		if tokens[k].text == "{" {
			bdepth++
		} else if tokens[k].text == "}" {
			bdepth--
			if bdepth == 0 {
				endIdx = tokens[k].end
				break
			}
		}
	}
	if endIdx <= 0 || endIdx-tokens[fnIdx].start > maxFunctionBytes {
		return "", "", false
	}
	return name, source[tokens[fnIdx].start:endIdx], true
}

func collectConstExprs(source string, tokens []jsLexeme, kwIdx int, out map[string]string, order *[]string) {
	end := statementEndTokenSrc(source, tokens, kwIdx)
	if end <= kwIdx+1 {
		return
	}
	// Split top-level commas between declarators, respecting (), [], {} nesting.
	var segments [][2]int
	segStart := kwIdx + 1
	depth := 0
	for i := kwIdx + 1; i <= end; i++ {
		isSplit := i == end
		if !isSplit {
			switch tokens[i].text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
			case ",":
				if depth == 0 {
					isSplit = true
				}
			}
		}
		if isSplit {
			segments = append(segments, [2]int{segStart, i})
			segStart = i + 1
		}
	}
	for _, seg := range segments {
		s, e := seg[0], seg[1]
		if s >= e {
			continue
		}
		// Find top-level '=' within segment.
		eq := -1
		d2 := 0
		for k := s; k < e; k++ {
			switch tokens[k].text {
			case "(", "[", "{":
				d2++
			case ")", "]", "}":
				d2--
			case "=":
				if d2 == 0 {
					eq = k
				}
			}
		}
		nameTok := tokens[s]
		name := ""
		if s+1 == eq && nameTok.kind == jsTokIdent && isJSIdentifier(nameTok.text) {
			name = nameTok.text
		} else {
			// Destructuring or untyped `const a = ...`: skip multi-declarator shapes we cannot bind cleanly.
			continue
		}
		if eq < 0 || eq+1 >= e || name == "" {
			continue
		}
		exprStart := tokens[eq+1].start
		exprEnd := tokens[e-1].end
		if exprEnd <= exprStart || exprEnd > len(source) {
			continue
		}
		expr := strings.TrimSpace(source[exprStart:exprEnd])
		if len(expr) == 0 || len(expr) > maxExpression {
			*order = append(*order, name)
			out[name] = ""
			continue
		}
		if _, exists := out[name]; !exists {
			*order = append(*order, name)
		}
		out[name] = expr
	}
}

func isJSIdentifier(value string) bool {
	if value == "" || jsReservedWords[value] || value == "default" {
		return false
	}
	for i, r := range value {
		switch {
		case r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// modulePathCandidates resolves a relative ESM specifier against basePath,
// returning archive paths to probe (allowing omitted .js/.mjs extensions).
func modulePathCandidates(basePath, specifier string) []string {
	if specifier == "" || strings.HasPrefix(specifier, "/") || strings.ContainsAny(specifier, "\x00\r\n\\") {
		return nil
	}
	if !strings.HasPrefix(specifier, "./") && !strings.HasPrefix(specifier, "../") {
		return nil
	}
	clean := path.Clean(path.Join(path.Dir(basePath), specifier))
	if clean == "." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return nil
	}
	lower := strings.ToLower(clean)
	if strings.HasSuffix(lower, ".js") || strings.HasSuffix(lower, ".mjs") || strings.HasSuffix(lower, ".cjs") {
		return []string{clean}
	}
	return []string{clean, clean + ".js", clean + ".mjs", clean + ".cjs", clean + "/index.js", clean + "/index.mjs"}
}

func modulePathInside(basePath, specifier string) (string, bool) {
	cands := modulePathCandidates(basePath, specifier)
	if len(cands) == 0 {
		return "", false
	}
	return cands[0], true
}

func resolveModulePath(basePath, specifier string, read func(string) (string, bool)) (string, bool) {
	for _, cand := range modulePathCandidates(basePath, specifier) {
		if read == nil {
			return cand, true
		}
		if _, ok := read(cand); ok {
			return cand, true
		}
	}
	return "", false
}

func reachableModulePaths(entryPath string, read func(string) (string, bool)) []string {
	seen := map[string]bool{entryPath: true}
	queue := []string{entryPath}
	var out []string
	total := 0
	for len(queue) > 0 && len(out) < maxModuleFiles {
		cur := queue[0]
		queue = queue[1:]
		source, ok := read(cur)
		if !ok || len(source) > maxSingleModuleBytes {
			continue
		}
		if cur != entryPath {
			out = append(out, cur)
			total += len(source)
		}
		if total > maxModuleGraphBytes {
			break
		}
		info := scanModuleDecls(source)
		specs := map[string]bool{}
		for _, s := range info.importSpecs {
			specs[s] = true
		}
		for _, s := range info.starSpecs {
			specs[s] = true
		}
		sortedSpecs := make([]string, 0, len(specs))
		for s := range specs {
			sortedSpecs = append(sortedSpecs, s)
		}
		sort.Strings(sortedSpecs)
		for _, spec := range sortedSpecs {
			next, ok := resolveModulePath(cur, spec, read)
			if ok && !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return out
}

type closureModuleContext struct {
	source        string
	decode        func(string) string
	decoderFn     func(string) string
	ensureDecoder func()
	initDecoder   sync.Once
	alias         map[string]bool
	loaded        bool
	info          moduleDeclInfo
	constExprs    map[string]string // raw constant expression slices
	decodedCache  map[string]string
}

type closureCollector struct {
	entryPath       string
	entryAliases    map[string]bool
	allKnownAliases map[string]bool
	emittedTopNames map[string]bool
	readModule      func(string) (string, bool)
	contexts        map[string]*closureModuleContext
	byCanonical     map[string]string
	resolvedOK      map[string]bool
	inProgress      map[string]bool
	failed          map[string]bool
	usedJS          map[string]bool
	reservedNames   map[string]bool
	emitted         []string
	emittedLen      int
	committedIdx    int
	budget          time.Duration
	maxDepthBudget  int
	seqCounter      int
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func newClosureCollector(entryPath string, readModule func(string) (string, bool), reserved map[string]bool, budget time.Duration) *closureCollector {
	used := make(map[string]bool, len(reserved))
	res := make(map[string]bool, len(reserved))
	for name := range reserved {
		used[name] = true
		res[name] = true
	}
	return &closureCollector{
		entryPath:       entryPath,
		readModule:      readModule,
		contexts:        map[string]*closureModuleContext{},
		byCanonical:     map[string]string{},
		resolvedOK:      map[string]bool{},
		inProgress:      map[string]bool{},
		failed:          map[string]bool{},
		usedJS:          used,
		reservedNames:   res,
		budget:          budget,
		maxDepthBudget:  maxModuleDepth,
		allKnownAliases: map[string]bool{},
		emittedTopNames: map[string]bool{},
	}
}

func (c *closureCollector) module(modulePath string) (*closureModuleContext, bool) {
	if ctx, ok := c.contexts[modulePath]; ok {
		return ctx, ctx.loaded
	}
	if len(c.contexts) >= maxModuleFiles {
		return nil, false
	}
	source, ok := c.readModule(modulePath)
	if !ok || len(source) > maxSingleModuleBytes {
		c.contexts[modulePath] = &closureModuleContext{}
		return nil, false
	}
	ctx := &closureModuleContext{
		source: source,
		loaded: true,
		alias:  map[string]bool{},
	}
	// Defer initializing the module's string-table decoder until string decoding
	// is actually needed by a candidate snippet. Starting it eagerly for every
	// visited chunk costs hundreds of MB of transient allocations.
	ctx.ensureDecoder = func() {
		budget := minDuration(c.budget, 5*time.Second)
		if budget <= 0 {
			budget = 2 * time.Second
		}
		if plan, reason := planBundleDecoder(source); reason == "" {
			_, decode, startReason := plan.start(budget)
			if startReason == "" {
				ctx.decoderFn = decode
				ctx.alias = plan.aliases
			}
		}
	}
	ctx.decode = func(s string) string {
		ctx.initDecoderOnce(c)
		for an := range ctx.alias {
			c.allKnownAliases[an] = true
		}
		if ctx.decoderFn != nil {
			return ctx.decoderFn(s)
		}
		return s
	}
	ctx.info = scanModuleDecls(source)

	ctx.constExprs = make(map[string]string, len(ctx.info.constExprs))
	for name, raw := range ctx.info.constExprs {
		if ctx.alias[name] {
			ctx.constExprs[name] = ""
		} else {
			ctx.constExprs[name] = raw
		}
	}
	c.contexts[modulePath] = ctx
	return ctx, true
}

func (ctx *closureModuleContext) initDecoderOnce(c *closureCollector) {
	ctx.initDecoder.Do(ctx.ensureDecoder)
	if c != nil {
		for an := range ctx.alias {
			c.allKnownAliases[an] = true
		}
	}
}

func (ctx *closureModuleContext) decodedConst(c *closureCollector, name string) string {
	ctx.initDecoderOnce(c)
	if ctx.alias[name] {
		return ""
	}
	raw, ok := ctx.constExprs[name]
	if !ok || raw == "" || len(raw) > maxExpression {
		return ""
	}
	if ctx.decodedCache == nil {
		ctx.decodedCache = map[string]string{}
	}
	if cached, hit := ctx.decodedCache[name]; hit {
		return cached
	}
	trimmed := strings.TrimSpace(raw)
	val := ""
	if !ctx.alias[trimmed] {
		decoded := strings.TrimSpace(ctx.decode(trimmed))
		if !isDecoderLikeCall(decoded, ctx.alias) {
			val = decoded
		}
	}
	ctx.decodedCache[name] = val
	return val
}

func isDecoderLikeCall(expr string, aliases map[string]bool) bool {
	expr = strings.TrimSpace(expr)
	open := strings.IndexByte(expr, '(')
	if open <= 0 || !strings.HasSuffix(expr, ")") {
		return false
	}
	callee := strings.TrimSpace(expr[:open])
	if aliases[callee] {
		return true
	}
	return false
}

func (c *closureCollector) cleanSnippet(ctx *closureModuleContext, snippet string) string {
	return ctx.decode(snippet)
}

func (c *closureCollector) jsNameFor(canonical string) string {
	if jsName, ok := c.byCanonical[canonical]; ok {
		return jsName
	}
	c.seqCounter++
	jsName := "_0xkwp_c" + strconv.Itoa(c.seqCounter)
	c.byCanonical[canonical] = jsName
	return jsName
}

func (c *closureCollector) markUsed(jsName string) {
	c.usedJS[jsName] = true
}

func (c *closureCollector) appendDecl(code string) bool {
	if c.emittedLen+len(code)+1 > maxModuleTotalSource {
		return false
	}
	c.emitted = append(c.emitted, code)
	c.emittedLen += len(code) + 1
	return true
}

// Commit returns newly emitted declarations since the last Commit call so the
// worker never loses declarations belonging to cached cross-module dependencies.
func (c *closureCollector) Commit() string {
	if c.committedIdx >= len(c.emitted) {
		return ""
	}
	part := strings.Join(c.emitted[c.committedIdx:], "\n")
	c.committedIdx = len(c.emitted)
	return part
}

// rewriteModuleSnippet decodes and rewrites external references of a single
// module snippet using that module's decoder aliases. References to decoder
// aliases that are never called inside the snippet are replaced with `void 0`
// (pure local binding assignments emitted by the obfuscator); if a decoder
// alias IS called inside the snippet and was not already decoded, rewriting
// refuses rather than substituting fake behavior.
func (c *closureCollector) rewriteModuleSnippet(ctx *closureModuleContext, cleaned string, localVars map[string]bool, mapping map[string]string) (string, bool) {
	return rewriteModuleJS(cleaned, localVars, mapping, ctx.alias)
}

func (c *closureCollector) addLocalConst(modulePath, name string, depth int) (string, bool) {
	if depth > maxModuleDepth*4 {
		return "", false
	}
	canonical := modulePath + "\x00" + name
	if c.resolvedOK[canonical] {
		return c.byCanonical[canonical], true
	}
	if c.inProgress[canonical] || c.failed[canonical] {
		return "", false
	}
	ctx, ok := c.module(modulePath)
	if !ok {
		c.failed[canonical] = true
		return "", false
	}
	raw, hasRaw := ctx.info.constExprs[name]
	if !hasRaw || ctx.alias[name] {
		c.failed[canonical] = true
		return "", false
	}
	// Function-expression / arrow-function constants are handled as functions.
	trimmedRaw := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmedRaw, "(") && (strings.Contains(trimmedRaw, "=>") || strings.HasPrefix(trimmedRaw, "(function")) ||
		strings.HasPrefix(trimmedRaw, "function") || strings.HasPrefix(trimmedRaw, "async ") || strings.Contains(trimmedRaw, "=>") && !strings.HasPrefix(trimmedRaw, "{") {
		return c.addLocalFunction(modulePath, name, depth)
	}
	decoded := strings.TrimSpace(ctx.decodedConst(c, name))
	if decoded == "" || !reLiteral.MatchString(decoded) {
		// Try constant alias `const a = b` where b is another local constant.
		if isJSIdentifier(trimmedRaw) {
			if otherJS, ok := c.addModuleLocalBinding(modulePath, trimmedRaw, depth+1); ok {
				jsName := c.jsNameFor(canonical)
				c.inProgress[canonical] = true
				if !c.appendDecl("const " + jsName + " = " + otherJS + ";") {
					delete(c.inProgress, canonical)
					c.failed[canonical] = true
					return "", false
				}
				delete(c.inProgress, canonical)
				c.resolvedOK[canonical] = true
				c.byCanonical[canonical] = jsName
				return jsName, true
			}
		}
		c.failed[canonical] = true
		return "", false
	}
	c.inProgress[canonical] = true
	defer delete(c.inProgress, canonical)

	jsName := c.jsNameFor(canonical)
	// Wrap in parentheses so `{...}` object literals never parse as block statements.
	cleaned := "(" + ctx.decode(raw) + ")"
	// Check for leftover undecoded decoder calls inside decoded expression via tokens.
	if snippetHasUndecodedCall(c, ctx, cleaned) {
		c.failed[canonical] = true
		return "", false
	}
	mapping := c.resolveExternalRefs(modulePath, ctx, map[string]string{}, nil, cleaned, depth+1)
	rewritten, ok := rewriteJSExternalRefs(cleaned, map[string]bool{jsName: true}, mapping)
	if !ok {
		c.failed[canonical] = true
		return "", false
	}
	if !c.appendDecl("const " + jsName + " = " + rewritten + ";") {
		c.failed[canonical] = true
		return "", false
	}
	c.resolvedOK[canonical] = true
	return jsName, true
}

func snippetHasUndecodedCall(c *closureCollector, ctx *closureModuleContext, snippet string) bool {
	ctx.initDecoderOnce(c)
	tokens := scanJSLexemes(snippet)
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if t.kind != jsTokIdent && t.kind != jsTokKeyword {
			continue
		}
		if ctx.alias[t.text] {
			// Any remaining identifier token matching a decoder alias is suspicious
			// unless it is a property name after `.`.
			if i > 0 && (tokens[i-1].text == "." || tokens[i-1].text == "?.") {
				continue
			}
			// Look ahead for `(` or `?.` or `.`
			if i+1 < len(tokens) && (tokens[i+1].text == "(" || tokens[i+1].text == "?." || tokens[i+1].text == ".") {
				return true
			}
		}
	}
	return false
}

func (c *closureCollector) resolveExternalRefs(modulePath string, ctx *closureModuleContext, mapping map[string]string, localParams map[string]bool, rendered string, depth int) map[string]string {
	if depth > maxModuleDepth*4 {
		return mapping
	}
	for _, id := range jsReferencedIdentifiers(rendered) {
		if _, mapped := mapping[id]; mapped {
			continue
		}
		if localParams[id] || id == "globalThis" || id == "console" {
			continue
		}
		ctx.initDecoderOnce(c)
		if ctx.alias[id] {
			continue
		}
		if localParams[id] || id == "globalThis" || id == "console" {
			continue
		}
		ctx.initDecoderOnce(c)
		if ctx.alias[id] {
			continue
		}
		if imp, isImport := ctx.info.imports[id]; isImport {
			if builtin, ok := builtinModuleBinding(imp.specifier, imp.exported); ok {
				mapping[id] = builtin
				continue
			}
			if targetPath, ok := resolveModulePath(modulePath, imp.specifier, c.readModule); ok {
				if targetJS, ok := c.addExportBinding(targetPath, imp.exported, depth+1); ok {
					mapping[id] = targetJS
				}
			}
			continue
		}
		if _, isLocalTop := ctx.info.funcs[id]; isLocalTop {
			if targetJS, ok := c.addLocalFunction(modulePath, id, depth+1); ok {
				mapping[id] = targetJS
			}
			continue
		}
		if ex, isConst := ctx.constExprs[id]; isConst && ex != "" && len(ex) <= maxExpression {
			if !ctx.alias[id] {
				if targetJS, ok := c.addLocalConst(modulePath, id, depth+1); ok {
					mapping[id] = targetJS
				}
			}
		}
	}
	return mapping
}

func (c *closureCollector) addLocalFunction(modulePath, name string, depth int) (string, bool) {
	if depth > maxModuleDepth*4 {
		return "", false
	}
	canonical := modulePath + "\x00" + name
	if c.resolvedOK[canonical] {
		return c.byCanonical[canonical], true
	}
	if c.inProgress[canonical] || c.failed[canonical] {
		return "", false
	}
	ctx, ok := c.module(modulePath)
	if !ok {
		c.failed[canonical] = true
		return "", false
	}
	body, isFnDecl := ctx.info.funcs[name]
	if !isFnDecl {
		raw, isConst := ctx.info.constExprs[name]
		if !isConst {
			c.failed[canonical] = true
			return "", false
		}
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "function") || strings.HasPrefix(raw, "async function") ||
			(strings.HasPrefix(raw, "(") || strings.HasPrefix(raw, "async ") || isJSIdentifier(strings.Split(raw, "=>")[0])) && strings.Contains(raw, "=>") {
			body = "(" + raw + ")"
			isFnDecl = true
		}
	}
	if !isFnDecl || len(body) > maxFunctionBytes*2 {
		c.failed[canonical] = true
		return "", false
	}
	c.inProgress[canonical] = true
	defer delete(c.inProgress, canonical)

	jsName := c.jsNameFor(canonical)
	// Decode strings while still in module scope (before we strip local decoder bindings).
	decodedBody := ctx.decode(body)
	if snippetHasUndecodedCall(c, ctx, decodedBody) {
		c.failed[canonical] = true
		return "", false
	}
	// Rewrite module-level external references (imports, sibling functions/consts) on the
	// RAW function body with decoder aliases handled by rewriteModuleJS FIRST, then decode strings
	// is wrong order because rewrite must not break string table offsets. Instead:
	// Use rewriteModuleJS on `body` (raw source): it checks decoder calls via ctx before decode?
	// Simpler: decode strings first on body -> decodedBody has NO decoder calls left (we just verified!),
	// and decoder alias local declarations `const x = _0xalias` remain as pure identifier assignments.
	// Strip those pure local alias bindings safely on decodedBody (any reference to alias itself is a plain identifier).
	cleanFnBody, ok := neutralizeDeadDecoderBindings(decodedBody, ctx.alias)
	if !ok {
		c.failed[canonical] = true
		return "", false
	}
	decl := "const " + jsName + " = " + cleanFnBody + ";"
	mapping := c.resolveExternalRefs(modulePath, ctx, map[string]string{}, nil, decl, depth+1)
	rewritten, ok := rewriteJSExternalRefs(decl, map[string]bool{jsName: true}, mapping)
	if !ok {
		c.failed[canonical] = true
		return "", false
	}
	if !c.appendDecl(rewritten) {
		c.failed[canonical] = true
		return "", false
	}
	c.resolvedOK[canonical] = true
	return jsName, true
}

// stripLocalDecoderDecls replaces `const x = <decoderAlias>` (and let/var) with
// `const x = void 0` ONLY when `x` has no other reference in the snippet. If `x`
// is referenced anywhere else, the original text is left unchanged so the next
// validation step sees a plain reference (never silently undefined).
func stripLocalDecoderDecls(code string, aliases map[string]bool) string {
	if len(aliases) == 0 {
		return code
	}
	tokens := scanJSLexemes(code)
	type repl struct{ s, e int }
	var repls []repl
	for i := 0; i+3 < len(tokens); i++ {
		if tokens[i].text != "const" && tokens[i].text != "let" && tokens[i].text != "var" {
			continue
		}
		nameTok, rhsTok := tokens[i+1], tokens[i+3]
		if tokens[i+2].text != "=" || nameTok.kind != jsTokIdent || !aliases[rhsTok.text] {
			continue
		}
		if i+4 < len(tokens) {
			nt := tokens[i+4].text
			if nt != "," && nt != ";" {
				// `const a = alias;` with ASI newline or `)` at function end also valid.
				if !(tokens[i+3].end < tokens[i+4].start && strings.Contains(code[tokens[i+3].end:tokens[i+4].start], "\n")) {
					continue
				}
			}
		}
		usedElsewhere := false
		for j, other := range tokens {
			if j == i+1 {
				continue
			}
			if other.kind == jsTokIdent && other.text == nameTok.text {
				// Skip property keys `{ name: ... }` and member accesses `.name`.
				prev := ""
				next := ""
				if j > 0 {
					prev = tokens[j-1].text
				}
				if j+1 < len(tokens) {
					next = tokens[j+1].text
				}
				if prev == "." || prev == "?." || next == ":" && (prev == "{" || prev == ",") {
					continue
				}
				usedElsewhere = true
				break
			}
		}
		if !usedElsewhere {
			repls = append(repls, repl{rhsTok.start, rhsTok.end})
		}
	}
	if len(repls) == 0 {
		return code
	}
	sort.Slice(repls, func(i, j int) bool { return repls[i].s > repls[j].s })
	out := code
	for _, r := range repls {
		out = out[:r.s] + "void 0" + out[r.e:]
	}
	return out
}

func (c *closureCollector) addExportBinding(modulePath, exportName string, depth int) (string, bool) {
	if depth > maxModuleDepth {
		return "", false
	}
	if exportName == "default" {
		ctx, ok := c.module(modulePath)
		if !ok || ctx.info.defaultExpr == "" {
			return "", false
		}
		aliasKey := "export\x00" + modulePath + "\x00default"
		if c.resolvedOK[aliasKey] {
			return c.byCanonical[aliasKey], true
		}
		if c.inProgress[aliasKey] {
			return "", false
		}
		c.inProgress[aliasKey] = true
		defer delete(c.inProgress, aliasKey)
		expr := c.cleanSnippet(ctx, ctx.info.defaultExpr)
		mapping := c.resolveExternalRefs(modulePath, ctx, map[string]string{}, nil, expr, depth+1)
		rewritten, ok := c.rewriteModuleSnippet(ctx, expr, nil, mapping)
		if !ok {
			return "", false
		}
		jsName := c.jsNameFor(aliasKey)
		if !c.appendDecl("const " + jsName + " = " + rewritten + ";") {
			return "", false
		}
		c.markUsed(jsName)
		c.resolvedOK[aliasKey] = true
		return jsName, true
	}
	if exportName == "*" {
		// Namespace import: create a plain object exposing all named exports of the module.
		ctx, ok := c.module(modulePath)
		if !ok {
			return "", false
		}
		keys := make([]string, 0, len(ctx.info.exports))
		for k := range ctx.info.exports {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var entries []string
		for _, k := range keys {
			tj, ok := c.addExportBinding(modulePath, k, depth+1)
			if ok {
				entries = append(entries, strconv.Quote(k)+": "+tj)
			}
		}
		jsName := c.jsNameFor("ns\x00" + modulePath)
		if c.usedJS[jsName] {
			return jsName, true
		}
		c.appendDecl("const " + jsName + " = { " + strings.Join(entries, ", ") + " };")
		c.usedJS[jsName] = true
		c.resolvedOK["ns\x00"+modulePath] = true
		return jsName, true
	}
	aliasKey := "export\x00" + modulePath + "\x00" + exportName
	if c.resolvedOK[aliasKey] {
		return c.byCanonical[aliasKey], true
	}
	if c.inProgress[aliasKey] {
		return "", false
	}
	if c.failed[aliasKey] {
		return "", false
	}
	ctx, ok := c.module(modulePath)
	if !ok {
		c.failed[aliasKey] = true
		return "", false
	}
	c.inProgress[aliasKey] = true
	defer delete(c.inProgress, aliasKey)

	target, found := ctx.info.exports[exportName]
	if !found {
		for _, starSpec := range ctx.info.starSpecs {
			if nextPath, ok := resolveModulePath(modulePath, starSpec, c.readModule); ok {
				if tj, ok := c.addExportBinding(nextPath, exportName, depth+1); ok {
					target, found = esmExportTarget{local: exportName}, true
					jsName := c.jsNameFor(aliasKey)
					if tj != jsName {
						if !c.appendDecl("const " + jsName + " = " + tj + ";") {
							return "", false
						}
					}
					c.usedJS[jsName] = true
					c.resolvedOK[aliasKey] = true
					return jsName, true
				}
			}
		}
	}
	if !found {
		// Named function/const may be declared directly in module (e.g. export function already indexed).
		target = esmExportTarget{local: exportName}
	}
	var targetJS string
	var resolved bool
	if target.specifier != "" {
		nextPath, ok := resolveModulePath(modulePath, target.specifier, c.readModule)
		if !ok {
			c.failed[aliasKey] = true
			return "", false
		}
		targetJS, resolved = c.addExportBinding(nextPath, target.local, depth+1)
	} else {
		targetJS, resolved = c.addModuleLocalBinding(modulePath, target.local, depth+1)
	}
	if !resolved {
		c.failed[aliasKey] = true
		return "", false
	}
	jsName := c.jsNameFor(aliasKey)
	if targetJS != jsName {
		if !c.appendDecl("const " + jsName + " = " + targetJS + ";") {
			c.failed[aliasKey] = true
			return "", false
		}
	}
	c.usedJS[jsName] = true
	c.resolvedOK[aliasKey] = true
	return jsName, true
}

func (c *closureCollector) addModuleLocalBinding(modulePath, localName string, depth int) (string, bool) {
	if depth > maxModuleDepth*4 {
		return "", false
	}
	ctx, ok := c.module(modulePath)
	if !ok {
		return "", false
	}
	if imp, isImport := ctx.info.imports[localName]; isImport {
		targetPath, ok := resolveModulePath(modulePath, imp.specifier, c.readModule)
		if !ok {
			return "", false
		}
		return c.addExportBinding(targetPath, imp.exported, depth+1)
	}
	if _, isFn := ctx.info.funcs[localName]; isFn {
		return c.addLocalFunction(modulePath, localName, depth+1)
	}
	return c.addLocalConst(modulePath, localName, depth+1)
}

// resolvePointerSymbol resolves a top-level function that may be exported
// under a different name in its defining module.
func (c *closureCollector) resolvePointerSymbol(modulePath, localName string, depth int) (string, bool) {
	if depth > maxModuleDepth {
		return "", false
	}
	ctx, ok := c.module(modulePath)
	if !ok {
		return "", false
	}
	for exportName, target := range ctx.info.exports {
		if target.specifier == "" && target.local == localName {
			if jsName, ok := c.addExportBinding(modulePath, exportName, depth+1); ok {
				return jsName, true
			}
		}
	}
	if _, isFn := ctx.info.funcs[localName]; isFn {
		return c.addLocalFunction(modulePath, localName, depth+1)
	}
	return "", false
}

// resolveMissingForName resolves a ReferenceError symbol in entryPath as a new
// top-level binding named `name`, emitting only real declarations from the
// module graph (never fabricating builtins or unknown helpers).
func (c *closureCollector) resolveMissingForName(name string) (string, bool) {
	if !isJSIdentifier(name) || (c.entryAliases != nil && c.entryAliases[name]) || c.allKnownAliases[name] {
		return "", false
	}
	// If we already emitted a binding for this bare top-level name, reuse it.
	if c.emittedTopNames[name] {
		return "", true
	}
	// Reserve name so nested recursive resolutions don't also bind it.
	c.emittedTopNames[name] = true
	beforeIdx := len(c.emitted)
	beforeLen := c.emittedLen
	rollback := func() {
		c.emitted = c.emitted[:beforeIdx]
		c.emittedLen = beforeLen
		delete(c.emittedTopNames, name)
	}
	targetJS, ok := c.addModuleLocalBinding(c.entryPath, name, 0)
	if !ok || targetJS == "" {
		rollback()
		return "", false
	}
	if targetJS != name {
		if !c.appendDecl("const " + name + " = " + targetJS + ";") {
			rollback()
			return "", false
		}
	}
	return "", true
}

func builtinModuleBinding(specifier, exported string) (string, bool) {
	switch specifier {
	case "node:path", "path":
		if exported == "*" || exported == "default" {
			return "__kwpPath", true
		}
		if isJSIdentifier(exported) {
			return "__kwpPath." + exported, true
		}
	case "node:fs", "fs":
		if exported == "*" || exported == "default" {
			return "__kwpFs", true
		}
		if isJSIdentifier(exported) {
			return "__kwpFs." + exported, true
		}
	}
	return "", false
}
