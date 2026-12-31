package kimi

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/dop251/goja"
)

var reJSImportFromNode = regexp.MustCompile(`import\s+([^;]+?)\s+from\s*["']([^"']+)["']`)

func installPurePathAndFS(vm *goja.Runtime, win bool, files map[string]string) error {
	cleanPosix := func(p string) string {
		p = strings.ReplaceAll(p, "\\", "/")
		leading := strings.HasPrefix(p, "/")
		var out []string
		for _, part := range strings.Split(p, "/") {
			switch part {
			case "", ".":
			case "..":
				if len(out) > 0 && out[len(out)-1] != ".." {
					out = out[:len(out)-1]
				} else if !leading {
					out = append(out, "..")
				}
			default:
				out = append(out, part)
			}
		}
		res := strings.Join(out, "/")
		if leading {
			res = "/" + res
		}
		if res == "" {
			return "."
		}
		return res
	}
	cleanWin := func(p string) string {
		p = strings.ReplaceAll(p, `\`, "/")
		if len(p) >= 2 && p[1] == ':' {
			drive := strings.ToUpper(p[:2])
			rest := cleanPosix(p[2:])
			if rest == "/" {
				return drive + `\`
			}
			return drive + strings.ReplaceAll(rest, "/", `\`)
		}
		return strings.ReplaceAll(cleanPosix(p), "/", `\`)
	}
	isAbs := func(s string) bool {
		if win {
			s = strings.ReplaceAll(s, `\`, "/")
			return strings.HasPrefix(s, "//") || len(s) >= 3 && s[1] == ':' && s[2] == '/'
		}
		return strings.HasPrefix(s, "/")
	}
	join := func(parts ...string) string {
		joined := strings.Join(parts, "/")
		if win {
			return cleanWin(joined)
		}
		return cleanPosix(joined)
	}
	resolve := func(parts ...string) string {
		out := "/"
		if win {
			out = `C:\`
		}
		for _, p := range parts {
			np := p
			if win {
				np = strings.ReplaceAll(np, `\`, "/")
			}
			if (win && (strings.HasPrefix(np, "//") || len(np) >= 2 && np[1] == ':')) || (!win && strings.HasPrefix(np, "/")) {
				out = np
			} else {
				out = strings.TrimRight(out, `/\`) + "/" + np
			}
		}
		if win {
			return cleanWin(out)
		}
		return cleanPosix(out)
	}
	obj := vm.NewObject()
	sep := "/"
	if win {
		sep = `\`
	}
	_ = obj.Set("sep", sep)
	_ = obj.Set("join", join)
	_ = obj.Set("resolve", resolve)
	_ = obj.Set("isAbsolute", isAbs)
	_ = obj.Set("basename", func(s string) string {
		s = strings.ReplaceAll(s, `\`, "/")
		if i := strings.LastIndexByte(s, '/'); i >= 0 {
			return s[i+1:]
		}
		return s
	})
	_ = obj.Set("dirname", func(s string) string {
		s = strings.ReplaceAll(s, `\`, "/")
		if i := strings.LastIndexByte(s, '/'); i > 0 {
			return s[:i]
		}
		return "/"
	})
	if err := vm.Set("__kwpPath", obj); err != nil {
		return err
	}
	// Use var so the binding lives on globalThis and Go vm.Get can read it.
	_, err := vm.RunString(`
var __kwpFiles = JSON.parse(` + quoteJS(mustJSONString(files)) + `);
var __kwpFs = {
  readFileSync: function(p) {
    var k = String(p);
    if (!Object.prototype.hasOwnProperty.call(__kwpFiles, k)) {
      var e = new Error("ENOENT: no such file or directory, open '" + k + "'");
      e.code = "ENOENT";
      throw e;
    }
    return __kwpFiles[k];
  },
  existsSync: function(p) {
    return Object.prototype.hasOwnProperty.call(__kwpFiles, String(p));
  }
};
`)
	return err
}

func mustJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func bindModuleBuiltinsGlobal(vm *goja.Runtime, source string) {
	bind := func(local, target string) {
		if isJSIdentifier(local) {
			_ = vm.Set(local, vm.Get(target))
		}
	}
	for _, m := range reJSImportFromNode.FindAllStringSubmatch(source, -1) {
		clause := strings.TrimSpace(m[1])
		spec := m[2]
		target := ""
		switch spec {
		case "node:fs", "fs":
			target = "__kwpFs"
		case "node:path", "path":
			target = "__kwpPath"
		default:
			continue
		}
		if strings.HasPrefix(clause, "* as ") {
			bind(strings.TrimSpace(clause[5:]), target)
			continue
		}
		if open := strings.IndexByte(clause, '{'); open >= 0 && strings.HasSuffix(clause, "}") {
			before := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(clause[:open]), ","))
			bind(before, target)
			body := clause[open+1 : len(clause)-1]
			for _, item := range strings.Split(body, ",") {
				fields := strings.Fields(strings.TrimSpace(item))
				if len(fields) == 1 && isJSIdentifier(fields[0]) {
					if v := vm.Get(target).ToObject(vm).Get(fields[0]); v != nil {
						_ = vm.Set(fields[0], v)
					}
				} else if len(fields) == 3 && fields[1] == "as" && isJSIdentifier(fields[2]) {
					if v := vm.Get(target).ToObject(vm).Get(fields[0]); v != nil {
						_ = vm.Set(fields[2], v)
					}
				}
			}
			continue
		}
		bind(clause, target)
	}
	_ = vm.Set("readFileSync", vm.Get("__kwpFs").ToObject(vm).Get("readFileSync"))
	_ = vm.Set("existsSync", vm.Get("__kwpFs").ToObject(vm).Get("existsSync"))
}

// findPointerReader searches the entry module and its reachable ESM chunks for
// the storage pointer reader so bundler chunk splits do not break detection.
// findPointerReader searches the entry module and its reachable ESM chunks for
// the storage pointer reader so bundler chunk splits do not break detection.
func findPointerReader(entryPath string, modules map[string]string) (string, string) {
	paths := []string{entryPath}
	paths = append(paths, reachableModulePaths(entryPath, func(p string) (string, bool) {
		m, ok := modules[p]
		return m, ok
	})...)
	type candidate struct{ mod, fn string }
	var candidates []candidate
	for _, modPath := range paths {
		source, ok := modules[modPath]
		if !ok {
			continue
		}
		// Cheap textual prefilter before tokenizing multi-MB bundles.
		if !strings.Contains(source, "readFileSync") || !strings.Contains(source, "ENOENT") {
			continue
		}
		plan, pReason := planBundleDecoder(source)
		_, decode := identityDecode, identityDecode
		if pReason == "" {
			if _, dec, startReason := plan.start(5 * time.Second); startReason == "" {
				decode = dec
			}
		}
		// Decode once at module level? No: decode per candidate body to keep memory small.
		// Fast search using function index (newline-bounded) plus token fallback for minified files.
		seenFn := map[string]bool{}
		scanCandidates := func(name, body string) {
			if seenFn[name] || len(body) == 0 || len(body) > 5000 {
				return
			}
			seenFn[name] = true
			dec := body
			if strings.Contains(body, "_0x") {
				dec = decode(body)
			}
			if strings.Contains(dec, "shareDir") && strings.Contains(dec, "JSON") &&
				strings.Contains(dec, "readFileSync") && strings.Contains(dec, "ENOENT") &&
				!strings.Contains(dec, "writeFile") && !strings.Contains(dec, "rmSync") {
				candidates = append(candidates, candidate{modPath, name})
			}
		}
		// Find `function NAME(` declarations by string index first (cheap, no full tokenization),
		// then verify exact function bodies via token lexer only when candidates match.
		offset := 0
		for {
			idx := strings.Index(source[offset:], "function ")
			if idx < 0 {
				break
			}
			start := offset + idx
			offset = start + len("function ")
			nameStart := offset
			for nameStart < len(source) && isJSIdentPartByte(source[nameStart]) {
				nameStart++
			}
			if nameStart == offset || nameStart >= len(source) || source[nameStart] != '(' {
				continue
			}
			name := source[offset:nameStart]
			// Find body start and matching closing brace with braceEndOf.
			braceRel := strings.IndexByte(source[nameStart:min(len(source), nameStart+4000)], '{')
			if braceRel < 0 || braceRel > 300 {
				continue
			}
			brace := nameStart + braceRel
			end := braceEndOf(source, brace)
			if end <= brace || end-start > 5000 {
				continue
			}
			scanCandidates(name, source[start:end])
		}
	}
	for _, c := range candidates {
		if exportedBindingInModule(modules, c.mod, c.fn) {
			return c.mod, c.fn
		}
	}
	for _, c := range candidates {
		if c.mod == entryPath {
			return c.mod, c.fn
		}
	}
	if len(candidates) > 0 {
		return candidates[0].mod, candidates[0].fn
	}
	return "", ""
}

func exportedBindingInModule(modules map[string]string, modPath, local string) bool {
	exports := scanModuleDecls(modules[modPath]).exports
	for _, target := range exports {
		if target.specifier == "" && target.local == local {
			return true
		}
	}
	return false
}

func verifyWorkStoragePointerContract(indexSource string, win bool) bool {
	return verifyWorkStoragePointerModules(EntryPath, map[string]string{EntryPath: indexSource}, win)
}

func verifyWorkStoragePointerModules(entryPath string, modules map[string]string, win bool) bool {
	entrySource := modules[entryPath]
	if entrySource == "" {
		return false
	}
	readerModule, readerLocal := findPointerReader(entryPath, modules)
	if readerModule == "" || readerLocal == "" {
		return false
	}

	suffix := fmt.Sprintf("%x", time.Now().UnixNano()) + fmt.Sprintf("%x", os.Getpid())
	pointerPath := `C:\Users\kwp` + suffix + `\AppData\Roaming\kimi-desktop\daimon-storage.json`
	targetShare := `C:\Users\kwp` + suffix + `\WorkDataShare`
	profileDir := `C:\Users\kwp` + suffix + `\AppData\Roaming\kimi-desktop`
	if !win {
		pointerPath = "/tmp/kwp-profile-" + suffix + "/daimon-storage.json"
		targetShare = "/tmp/kwp-target-share-" + suffix
		profileDir = "/tmp/kwp-profile-" + suffix
	}

	// Resolve the pure reader plus its cross-chunk path helpers into self-contained JS.
	collector := newClosureCollector(entryPath, func(p string) (string, bool) {
		m, ok := modules[p]
		return m, ok
	}, map[string]bool{"__kwpPath": true, "__kwpFs": true, "readFileSync": true, "existsSync": true}, 5*time.Second)
	resolverName, ok := collector.resolvePointerSymbol(readerModule, readerLocal, 0)
	if !ok {
		return false
	}
	script := collector.Commit() + "\nvar __kwpTarget = " + resolverName + ";\n"

	runReader := func(content string, exists bool) (any, bool) {
		vm := goja.New()
		vm.SetMaxCallStackSize(256)
		if newSandbox(vm) != nil {
			return nil, false
		}
		files := map[string]string{}
		if exists {
			files[pointerPath] = content
		}
		if installPurePathAndFS(vm, win, files) != nil {
			return nil, false
		}
		bindModuleBuiltinsGlobal(vm, strings.Join(collector.emitted, "\n")+"\n"+strings.Join(mapsValues(modules), "\n"))

		var raw goja.Value
		err := guard(vm, 3*time.Second, func() error {
			if _, err := vm.RunString(script); err != nil {
				return err
			}
			// Official reader accepts profile userDataDir and joins the pointer filename,
			// or accepts the full pointer path. Try profile first, then full path.
			expr := "(function(){ var r1 = (function(){ try { return JSON.stringify(__kwpTarget(" + quoteJS(profileDir) + ")); } catch(e) { return ''; } })(); " +
				"if (r1 && r1 !== '\"default\"') return r1; " +
				"try { return JSON.stringify(__kwpTarget(" + quoteJS(pointerPath) + ")); } catch(e) { return r1 || 'null'; } })()"
			res, err := vm.RunString(expr)
			if err != nil {
				return err
			}
			raw = res
			return nil
		})
		if err != nil || raw == nil {
			return nil, false
		}
		var parsed any
		if json.Unmarshal([]byte(raw.String()), &parsed) != nil {
			return nil, false
		}
		return parsed, true
	}

	res, ok := runReader(`{"version":1,"shareDir":`+quoteJS(targetShare)+`}`, true)
	if !ok || !containsCustomShareDirValue(res, targetShare) {
		return false
	}
	relRes, relOK := runReader(`{"version":1,"shareDir":"relative/share"}`, true)
	if !relOK || containsCustomShareSuffix(relRes, "relative/share") {
		return false
	}
	missRes, missOK := runReader("", false)
	if !missOK || containsCustomShareDirValue(missRes, targetShare) {
		return false
	}
	return true
}

func containsStringValue(v any, target string) bool {
	switch typed := v.(type) {
	case string:
		return strings.TrimSpace(typed) == strings.TrimSpace(target)
	case map[string]any:
		for _, val := range typed {
			if containsStringValue(val, target) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if containsStringValue(item, target) {
				return true
			}
		}
	}
	return false
}

func containsCustomShareSuffix(v any, suffix string) bool {
	switch m := v.(type) {
	case map[string]any:
		if st, ok := m["status"].(string); ok && st == "custom" {
			if sd, ok := m["shareDir"].(string); ok {
				slash := strings.ReplaceAll(sd, `\`, "/")
				if strings.HasSuffix(slash, "/"+suffix) || slash == suffix {
					return true
				}
			}
		}
		for _, val := range m {
			if containsCustomShareSuffix(val, suffix) {
				return true
			}
		}
	case []any:
		for _, item := range m {
			if containsCustomShareSuffix(item, suffix) {
				return true
			}
		}
	}
	return false
}

func containsCustomShareDirValue(v any, expected string) bool {
	switch m := v.(type) {
	case map[string]any:
		if st, ok := m["status"].(string); ok && st == "custom" {
			if sd, ok := m["shareDir"].(string); ok && strings.TrimSpace(sd) == strings.TrimSpace(expected) {
				return true
			}
		}
		for _, val := range m {
			if containsCustomShareDirValue(val, expected) {
				return true
			}
		}
	case []any:
		for _, item := range m {
			if containsCustomShareDirValue(item, expected) {
				return true
			}
		}
	}
	return false
}

func functionDeclName(src string) string {
	idx := strings.Index(src, "function ")
	if idx < 0 {
		return ""
	}
	rest := src[idx+len("function "):]
	end := strings.IndexByte(rest, '(')
	if end <= 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

func mapsValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func identityDecode(s string) string { return s }

func braceEndOf(src string, openIdx int) int {
	depth := 0
	var quote byte
	lineComment, blockComment := false, false
	for i := openIdx; i < len(src); i++ {
		c := src[i]
		if lineComment {
			if c == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				lineComment = true
				i++
				continue
			}
			if src[i+1] == '*' {
				blockComment = true
				i++
				continue
			}
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}
