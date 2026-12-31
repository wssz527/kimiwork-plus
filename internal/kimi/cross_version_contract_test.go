package kimi

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dop251/goja"
	"time"
)

func makeObfuscatedChunkModule(t *testing.T, offset int, entries []string, body func(dec func(int) string) string) string {
	t.Helper()
	var quoted []string
	for _, s := range entries {
		quoted = append(quoted, quoteJS(s))
	}
	// Exact shape required by tableBodyOf / decoderFunction:
	// `function _0x1002() {\n  const _0x1004 = [...];\n  return _0x1004;\n}`
	// `function _0x1003(_0xa, _0xb) {\n  _0xa = _0xa - <off>;\n ...}`
	// `})(_0x1002, <off>);`
	src := fmt.Sprintf(`function _0x1002() {
  const _0x1004 = [%s];
  return _0x1004;
}
function _0x1003(_0xa, _0xb) {
  _0xa = _0xa - %d;
  const _0x1005 = _0x1002();
  return _0x1005[_0xa];
}
(function(_0x1005, _0xn) { return _0x1005(); })(_0x1002, %d);
`, strings.Join(quoted, ", "), offset, offset)
	dec := func(idx int) string { return fmt.Sprintf("_0x1003(%d)", idx+offset) }
	return src + "\n" + body(dec) + "\n"
}

func buildRouteParserInModule(dec func(int) string) string {
	marker := dec(0)
	typ := dec(1)
	baseURL := dec(2)
	models := dec(3)
	_ = dec(4)
	_ = dec(5)
	// route converter calling an imported isPlainObject-like helper `_0x9a8b` and a protocol Set `_0x2001`
	return `
const _0x2001 = new Set(["kimi", "openai_responses"]);
function _0xa1b2c3(routesMap) {
  const out = { routes: [], blocked: [] };
  for (const [id, entry] of Object.entries(routesMap)) {
    if (!_0x9a8b(entry)) throw new Error(` + marker + `);
    const ms = [];
    for (const [mid, m] of Object.entries(entry.models)) {
      if (m.tool_call === false) out.blocked.push({ modelId: mid });
      else ms.push({ model: mid });
    }
    if (!_0x2001.has(entry.type)) continue;
    if (ms.length) out.routes.push({ protocol: entry.type, models: ms });
  }
  return out;
}
function _0xd4e5f6(input) {
  const __dummy = 0;
  if (!_0x9a8b(input)) throw new Error(` + marker + `);
  const grouped = {};
  for (const [groupId, group] of Object.entries(input)) {
    if (!_0x9a8b(group) || !_0x9a8b(group.models)) throw new Error(` + marker + `);
    grouped[groupId] = { type: group[` + typ + `], "base_url": group.base_url || group[` + baseURL + `], "models": group[` + models + `] };
  }
  return _0xa1b2c3(grouped);
}
`
}

func TestCrossChunkCatalogClosureAndHonestNegative(t *testing.T) {
	// entry table: [0]="byok-incomplete-catalog" [1]="type" [2]="api" [3]="models"
	entrySrc := makeObfuscatedChunkModule(t, 100, []string{"byok-incomplete-catalog", "type", "api", "models", "x4", "x5"}, buildRouteParserInModule)

	chunkBody := func(dec func(int) string) string {
		objKey := dec(6)
		return `
import { c as _0xc } from "./deep-helper.js";
function _0x1a2b3c(value) {
  return typeof value === ` + objKey + ` && value !== null && !_0xc(value) && !Array["isArray"](value);
}
export { _0x1a2b3c as a };
`
	}
	chunkSrc := makeObfuscatedChunkModule(t, 500, []string{"byok-incomplete-catalog", "type", "api", "models", "m4", "m5", "object"}, chunkBody)
	// deep-helper must also export c and be reachable: rewrite import to a real local helper in deep-helper
	deepHelperSrc := `
export function _0x9a8bArr(v) { return Array.isArray(v); }
export { _0x9a8bArr as c };
`

	files := map[string]string{
		"package.json":                              `{"version":"9.9.9","main":"out/main/custom-entry.mjs"}`,
		"out/main/custom-entry.mjs":                 "import { a as _0x9a8b } from \"./chunks/shared-utils-AbCd1234.mjs\";\n" + entrySrc,
		"out/main/chunks/shared-utils-AbCd1234.mjs": chunkSrc,
		"out/main/chunks/deep-helper.js":            deepHelperSrc,
		"out/preload/preload-kimi-agent.mjs":        `contextBridge.exposeInMainWorld("kimiAgentAPI",{getUserProfile:()=>{},byokSources:{list:()=>{}}})`,
		"out/preload/preload-claw.mjs":              `import { b as _0x3001 } from "./cloud-suite-api-XyZ987.mjs"; contextBridge.exposeInMainWorld("clawBridgeAPI",{ "byokSources": _0x3001 })`,
		"out/preload/cloud-suite-api-XyZ987.mjs":    `const _0x3002 = { "list": () => {}, "preview": (x) => x, "save": (x) => x }; export { _0x3002 as b };`,
	}
	archive := buildTestAsar(t, files)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	got := Inspect(ctx, ProbeOptions{Archive: archive, Platform: "darwin"})

	if got.State != StateVerified || got.Reason != "models_accepted" {
		t.Fatalf("cross-chunk parser should verify via child worker: %+v", got)
	}
	if got.Version != "9.9.9" {
		t.Fatalf("version must come from package.json, got %s", got.Version)
	}

	// Static preload API check must follow cloud-suite-api import and pass.
	preload := InspectPreloadAPIs(archive)
	if preload.Status != CheckStatusPass || !preload.ModelImportAPI || !preload.GetUserProfile {
		t.Fatalf("import-graph preload check failed: %+v", preload)
	}

	// Negative 1: removing `save` (keeping the string word "save" elsewhere) must fail.
	badFiles := map[string]string{}
	for k, v := range files {
		badFiles[k] = v
	}
	badFiles["out/preload/cloud-suite-api-XyZ987.mjs"] = `const note = "save"; const _0x3002 = { "list": () => {}, "preview": (x) => x }; export { _0x3002 as b };`
	badArchive := buildTestAsar(t, badFiles)
	badPreload := InspectPreloadAPIs(badArchive)
	if badPreload.ModelImportAPI || badPreload.Status != CheckStatusFail {
		t.Fatalf("missing save method must not be certified as import API: %+v", badPreload)
	}

	// Negative 2: an imported helper that refuses plain objects makes the parser reject valid catalogs.
	badChunk := strings.Replace(chunkSrc, "!Array[\"isArray\"](value)", "false", 1)
	badFiles2 := map[string]string{}
	for k, v := range files {
		badFiles2[k] = v
	}
	badFiles2["out/main/chunks/shared-utils-AbCd1234.mjs"] = badChunk
	badArchive2 := buildTestAsar(t, badFiles2)
	badInspect := Inspect(ctx, ProbeOptions{Archive: badArchive2, Platform: "darwin"})
	if badInspect.State != StateUnverified {
		t.Fatalf("broken cross-chunk dependency must remain unverified, got %+v", badInspect)
	}
}

func TestPredictionHostContractSurvivesRepackAndRejectsStrippedContracts(t *testing.T) {
	files := map[string]string{
		"package.json":                         `{"version":"4.7.1"}`,
		EntryPath:                              "console.log('main');",
		"out/renderer/kimi-agent.html":         `<!doctype html><html><head><script type="module" crossorigin src="./assets/index-Hash999.js"></script></head><body><div id="app"></div></body></html>`,
		"out/renderer/assets/index-Hash999.js": `const __name = "ConversationView"; export default __name;`,
		"out/preload/preload-kimi-agent.mjs":   `import { a as bridge } from "./bridge-hash.mjs"; contextBridge.exposeInMainWorld("kimiAgentAPI", bridge);`,
		"out/preload/bridge-hash.mjs":          `export const a = { "getStatus": () => {}, "onEvent": () => {}, "rpc": (m) => m };`,
	}
	archive := buildTestAsar(t, files)
	kernelDir := filepath.Join(filepath.Dir(archive), "resources", "daimon-bundle", "app", "daimon", "dist", "kimi-code-v2")
	if err := os.MkdirAll(kernelDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifestDir := filepath.Join(filepath.Dir(archive), "resources", "daimon-bundle")
	if err := os.WriteFile(filepath.Join(manifestDir, "bundle.json"), []byte(`{"version":"1.2.3","kernelCommit":"abcdef123"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kernelDir, "kernel-bundle.mjs"), []byte("export const x = 1; // createKernelClient sessionPromptPredictionService appendKernelSessionRecord"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Arbitrary new version + completely different hashes must pass.
	if !predictionHostSupported(archive) {
		t.Fatal("prediction host should pass on structurally compatible repack regardless of version/hashes")
	}

	// Stripped prediction service from kernel must fail.
	if err := os.WriteFile(filepath.Join(kernelDir, "kernel-bundle.mjs"), []byte("export const x = 1; // prediction removed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if predictionHostSupported(archive) {
		t.Fatal("kernel without prediction service must not pass host check")
	}

	// Renderer/preload missing bridge API must fail even when kernel has markers.
	if err := os.WriteFile(filepath.Join(kernelDir, "kernel-bundle.mjs"), []byte("createKernelClient sessionPromptPredictionService appendKernelSessionRecord"), 0o600); err != nil {
		t.Fatal(err)
	}
	files2 := map[string]string{}
	for k, v := range files {
		files2[k] = v
	}
	files2["out/preload/bridge-hash.mjs"] = `export const a = { "rpc": (m) => m };`
	archive2 := buildTestAsar(t, files2)
	// copy kernel resources next to archive2
	_ = os.MkdirAll(filepath.Join(filepath.Dir(archive2), "resources", "daimon-bundle", "app", "daimon", "dist", "kimi-code-v2"), 0o700)
	_ = os.WriteFile(filepath.Join(filepath.Dir(archive2), "resources", "daimon-bundle", "app", "daimon", "dist", "kimi-code-v2", "kernel-bundle.mjs"), []byte("createKernelClient sessionPromptPredictionService appendKernelSessionRecord"), 0o600)
	if predictionHostSupported(archive2) {
		t.Fatal("preload without getStatus/onEvent must not pass prediction host check")
	}
}

func TestStoragePointerContractHonoursAndRefusesSemantics(t *testing.T) {
	goodSrc := `
import path from "node:path";
function _0xabc1(dir) { return path.join(dir, "daimon-storage.json"); }
function _0xdef2(profile) {
  let text;
  try { text = readFileSync(_0xabc1(profile), "utf8"); } catch (e) {
    return e?.code === "ENOENT" ? { status: "default" } : { status: "unknown" };
  }
  try {
    const obj = JSON.parse(text);
    if (!obj || typeof obj !== "object") return { status: "unknown" };
    const sd = obj.shareDir;
    if (typeof sd !== "string" || sd.trim() === "" || !path.isAbsolute(sd)) return { status: "unknown" };
    return { status: "custom", shareDir: path.resolve(sd) };
  } catch { return { status: "unknown" }; }
}

`
	// Wrap in a minimal string table so planBundleDecoder works or plain identity decode:
	wrapped := wrapWithPlainDecoder(t, goodSrc)
	if !verifyWorkStoragePointerContract(wrapped, false) {
		t.Fatal("valid shareDir pointer contract should verify")
	}

	// If official switches the pointer key from shareDir to storageRoot, must refuse.
	changed := strings.ReplaceAll(wrapped, "shareDir", "storageRoot")
	if verifyWorkStoragePointerContract(changed, false) {
		t.Fatal("pointer using a different key must be refused")
	}

	// If official stops rejecting relative paths, contract must be refused.
	relaxed := wrapWithPlainDecoder(t, strings.ReplaceAll(goodSrc, `!path.isAbsolute(sd)`, "false"))
	if verifyWorkStoragePointerContract(relaxed, false) {
		t.Fatal("pointer reader accepting relative shareDir must be refused")
	}
}

func wrapWithPlainDecoder(t *testing.T, body string) string {
	t.Helper()
	return makeObfuscatedChunkModule(t, 100, []string{"byok-incomplete-catalog", "type", "api", "models"}, func(_ func(int) string) string { return body })
}

func TestPredictionGitBashStructuralExtraction(t *testing.T) {
	dir := t.TempDir()
	mkPE := func(tag string) []byte {
		b := make([]byte, 2048)
		b[0], b[1] = 'M', 'Z'
		b[0x3c] = 0x80
		b[0x80], b[0x81] = 'P', 'E'
		copy(b[100:], tag)
		return b
	}
	archive := filepath.Join(dir, "daimon-git.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	entries := map[string][]byte{
		"runtime/git/usr/bin/bash.exe":     mkPE("new-bash-3.2.99"),
		"runtime/git/usr/bin/msys-2.0.dll": mkPE("new-msys-dll-updated"),
	}
	for name, data := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()

	out := t.TempDir()
	bash := extractPredictionBash(archive, out)
	if bash == "" || filepath.Base(bash) != "bash.exe" {
		t.Fatalf("expected updated Git Bash binaries with new hashes to extract, got %q", bash)
	}
	// Reuse cache without re-reading
	if bash2 := extractPredictionBash(archive, out); bash2 != bash {
		t.Fatalf("cached bash mismatch: %q vs %q", bash2, bash)
	}

	// A non-PE payload must not be extracted as bash.
	badArchive := filepath.Join(dir, "bad-git.tar.gz")
	f2, _ := os.Create(badArchive)
	gz2 := gzip.NewWriter(f2)
	tw2 := tar.NewWriter(gz2)
	for name := range entries {
		_ = tw2.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 16, Typeflag: tar.TypeReg})
		_, _ = tw2.Write([]byte("not a pe binary!"))
	}
	_ = tw2.Close()
	_ = gz2.Close()
	_ = f2.Close()
	if got := extractPredictionBash(badArchive, t.TempDir()); got != "" {
		t.Fatalf("non-PE archive content extracted as bash: %s", got)
	}
}

func TestRewriteJSExternalRefsPreservesLocalsPropertiesAndScopes(t *testing.T) {
	src := `function _0xparser(obj, extFree) {
  const a = 1, extAlias = _0xexternalA;
  let y, z;
  const fn = (extFree) => extFree + 1;
  { let runIt = "block-local"; y = runIt; }
  for (const item of items) { console.log(item, y, z, extAlias); }
  try { runIt(); } catch (errObj) { console.log(errObj); }
  const { propA, keyB: renamed } = obj;
  const [first, ...rest] = arr;
  const literal = "extAlias extFree";
  return { prop: obj.prop, extAlias: extAlias, shortProp: { extFree }, keyed: { extAlias: extFree }, freeCall: extFree() };
}`
	out, ok := rewriteJSExternalRefs(src, nil, map[string]string{
		"_0xexternalA": "_0xRESOLVED_FN",
		"extAlias":     "_0xSHOULD_NOT_APPLY",
		"extFree":      "_0xEXT_FREE",
		"runIt":        "_0xRUN_FN",
	})
	if !ok {
		t.Fatal("expected snippet to parse and rewrite")
	}
	for _, want := range []string{
		"const a = 1, extAlias = _0xRESOLVED_FN;",
		"const fn = (extFree) => extFree + 1;",
		`let runIt = "block-local"; y = runIt;`,
		"console.log(item, y, z, extAlias)",
		"_0xRUN_FN();",
		"catch (errObj)",
		`const literal = "extAlias extFree"`,
		"{ prop: obj.prop, extAlias: extAlias, shortProp: { extFree }, keyed: { extAlias: extFree }, freeCall: extFree() }",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing expected snippet %q in:\n%s", want, out)
		}
	}
	// Top-level parameter `extFree` shadows the external mapping in the whole
	// function body (except nested unshadowed scopes), so nothing above should map
	// parameter references; use a non-parameter free name to test free rewriting:
	freeSrc := "function f(x) { const local = extFree; return { extFree, [extFree]: local, p: obj.extFree, s: `extFree ${x}` }; }"
	freeOut, ok := rewriteJSExternalRefs(freeSrc, nil, map[string]string{"extFree": "_0xEXT_FREE"})
	if !ok || !strings.Contains(freeOut, "const local = _0xEXT_FREE;") ||
		!strings.Contains(freeOut, "{ extFree: _0xEXT_FREE, [_0xEXT_FREE]: local, p: obj.extFree, s: `extFree ${x}` }") {
		t.Fatalf("free reference rewrite mismatch: ok=%v out=%s", ok, freeOut)
	}

	// Unparseable input must refuse rather than return partially rewritten JS.
	if _, ok := rewriteJSExternalRefs("function broken( {", nil, map[string]string{"x": "y"}); ok {
		t.Fatal("invalid JS must return ok=false")
	}

	// Method shorthand detection must not match ternary branches or bare strings.
	if containsPropertyName(`const v = flag ? "preview" : other; const s = "save";`, "preview") {
		t.Fatal("bare string preview must not match method contract")
	}
	if !containsPropertyName(`const api = { async preview(x) { return x; }, save: fn, "discard": fn2 };`, "preview") ||
		!containsPropertyName(`const api = { async preview(x) { return x; }, save: fn, "discard": fn2 };`, "save") ||
		!containsPropertyName(`const api = { async preview(x) { return x; }, save: fn, "discard": fn2 };`, "discard") {
		t.Fatal("method shorthand / property key must match")
	}
}

func TestModuleGraphNeverFakesUnknownValidators(t *testing.T) {
	// Regression for independent review finding: an unresolvable `_0x...(number)`
	// symbol that appears inside a cross-chunk function must never be bound to an
	// identity function (which would accept everything). Without a real
	// declaration for `_0xbeef`, verification must remain unverified.
	// Case 1: parser genuinely requires a validator imported from a chunk, but
	// that chunk does NOT export it -> must stay unverified.
	files := map[string]string{
		"package.json":                 `{"version":"8.8.8","main":"out/main/app.mjs"}`,
		"out/main/app.mjs":             "import { helper as _0xbeef } from \"./chunks/util-MISSING.js\";\n" + wrapWithPlainDecoder(t, buildStrictParserBody("_0xbeef")),
		"out/preload/preload-claw.mjs": `contextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{},preview:()=>{},save:()=>{}}})`,
	}
	archive := buildTestAsar(t, files)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	got := Inspect(ctx, ProbeOptions{Archive: archive, Platform: "darwin"})
	if got.State == StateVerified {
		t.Fatalf("unresolvable imported validator must not be faked as identity function: %+v", got)
	}

	// Case 2: pure local binding `const a = decoderAlias` whose `a` is never called
	// must not require a global decoder binding, while an *undecoded* decoder call
	// in a cross-chunk module must be refused (not replaced with identity).
	// Pure alias binding assignment -> succeeds via `void 0` substitution.
	out, ok := rewriteModuleJS("function f(v) { const localDec = _0xdec; return { ok: v > 1 }; }", nil, nil, map[string]bool{"_0xdec": true})
	if !ok || !strings.Contains(out, "void 0") {
		t.Fatalf("unused decoder alias binding should rewrite cleanly: ok=%v out=%s", ok, out)
	}
	// Undecoded decoder call -> refuses.
	if _, ok := rewriteModuleJS("function f() { const x = _0xdec(123); return x; }", nil, nil, map[string]bool{"_0xdec": true}); ok {
		t.Fatal("undecoded decoder call must refuse rewrite rather than return identity")
	}
}

func buildStrictParserBody(validator string) string {
	return `
function _0xparser(input) {
  if (!` + validator + `(input)) return { routes: [], skippedModels: [{ modelId: "rejected", reason: "byok-incomplete-catalog" }] };
  const routes = [];
  const skippedModels = [];
  for (const [group, cfg] of Object.entries(input)) {
    for (const m of (cfg.models || [])) {
      if (m && m.id) routes.push({ modelId: m.id, type: cfg.type || "openai", family: "openai" });
      else skippedModels.push({ modelId: "bad", reason: "byok-incomplete-catalog" });
    }
  }
  return { routes, skippedModels };
}
`
}

func TestModuleGraphImportAliasAndCrossChunkCollision(t *testing.T) {
	var many []string
	for i := 0; i < 150; i++ {
		many = append(many, fmt.Sprintf("v%d as _0x%04d", i, 0x1000+i))
	}
	// Entry has local top-level `const _0x436ec6` decoder-like alias in reserved set,
	// while chunk exports `p` implemented by a local function ALSO named `_0x436ec6`.
	entry := `import { ` + strings.Join(many, ", ") + `, p as _0x436ec6 } from "./chunks/helpers-HASH123.mjs";
function _0xparser(obj) {
  const keep = [];
  for (const k of Object.keys(obj)) { if (_0x436ec6(obj[k])) keep.push(k); }
  return keep;
}
`
	chunkSrc := `
function _0x436ec6(v) { return typeof v === "object" && v !== null && !Array.isArray(v); }
export { _0x436ec6 as p };
` + strings.Join(func() []string {
		var s []string
		for i := 0; i < 150; i++ {
			s = append(s, fmt.Sprintf("export const v%d = %d;", i, i))
		}
		return s
	}(), "\n")
	modules := map[string]string{
		"out/main/entry.mjs":                  entry,
		"out/main/chunks/helpers-HASH123.mjs": chunkSrc,
	}
	c := newClosureCollector("out/main/entry.mjs", func(p string) (string, bool) { m, ok := modules[p]; return m, ok }, map[string]bool{"_0x436ec6": true}, 3*time.Second)
	jsName, ok := c.addLocalFunction("out/main/entry.mjs", "_0xparser", 0)
	if !ok {
		t.Fatal("expected addLocalFunction to emit _0xparser")
	}
	vm := goja.New()
	script := c.Commit() + fmt.Sprintf("\nvar __out = JSON.stringify(%s({ a: { x: 1 }, b: 42, c: [1, 2] }));", jsName)
	if _, err := vm.RunString(script); err != nil {
		t.Fatalf("sandbox execution failed: %v\nscript:\n%s", err, script)
	}
	if got := vm.Get("__out").String(); got != `["a"]` {
		t.Fatalf("cross-chunk validator with colliding obfuscated name misrouted: got %s", got)
	}
}

func topLevelFunctionAtHelper(source, name string) (string, bool) {
	body, ok := scanModuleDecls(source).funcs[name]
	return body, ok
}

func TestNeutralizeDeadDecoderBindingsAllOrNothing(t *testing.T) {
	aliases := map[string]bool{"_0xaaa": true}
	// Pure dead chain with zero readers -> folds to void 0.
	okOut, ok := neutralizeDeadDecoderBindings("function f(){const a = _0xaaa, b=a;return 1;}", aliases)
	if !ok || !strings.Contains(okOut, "void 0") {
		t.Fatalf("pure dead decoder copy chain should fold, got ok=%v out=%q", ok, okOut)
	}
	// Partial chain with a business read on `b` (undefined comparison) must refuse ALL folding.
	refuseOut, ok := neutralizeDeadDecoderBindings("function f(){const a = _0xaaa, b=a;return b === undefined;}", aliases)
	if ok {
		t.Fatalf("partial chain fold must refuse when `b` is read, got out=%q", refuseOut)
	}
	if !strings.Contains(refuseOut, "const a = _0xaaa, b=a") {
		t.Fatalf("refusal must return original code untouched, got %q", refuseOut)
	}
	// Direct decoder call must refuse.
	if _, ok := neutralizeDeadDecoderBindings("function f(){return _0xaaa(12);}", aliases); ok {
		t.Fatal("undecoded decoder call must refuse")
	}
}

func TestPreloadContractRejectsSplitNestedAndCommentedAPIs(t *testing.T) {
	agentFull := `contextBridge.exposeInMainWorld("kimiAgentAPI",{getUserProfile:()=>{},byokSources:{list:()=>{}}})`
	cases := []struct {
		name    string
		claw    string
		wantImp bool
	}{
		{"valid flat bridge", `contextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{},preview:()=>{},save:()=>{}}})`, true},
		{"split preview and save on different objects", `const a={byokSources:{list:()=>{},preview:()=>{}}}; contextBridge.exposeInMainWorld("clawBridgeAPI", a); contextBridge.exposeInMainWorld("otherBridge",{byokSources:{save:()=>{}}});`, false},
		{"preview/save only inside method body member calls and nested meta", `contextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{ client.preview(); client.save(); }, meta:{preview:1, save:2}}})`, false},
		{"bare strings preview and save in ternary or comments", `const note = flag ? "preview" : "save"; // "preview": 1 "save": 2\ncontextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{}}})`, false},
	}
	for _, tc := range cases {
		files := map[string]string{
			"out/preload/preload-kimi-agent.mjs": agentFull,
			"out/preload/preload-claw.mjs":       tc.claw,
		}
		got := InspectPreloadAPIs(buildTestAsar(t, files))
		if got.ModelImportAPI != tc.wantImp {
			t.Errorf("%s: ModelImportAPI=%v want %v (%+v)", tc.name, got.ModelImportAPI, tc.wantImp, got)
		}
		wantStatus := CheckStatusFail
		if tc.wantImp {
			wantStatus = CheckStatusPass
		}
		if got.Status != wantStatus {
			t.Errorf("%s: Status=%s want %s (%+v)", tc.name, got.Status, wantStatus, got)
		}
	}

	// Removing getUserProfile from the exposed object while leaving the string in a comment must fail.
	bad := map[string]string{
		"out/preload/preload-kimi-agent.mjs": `contextBridge.exposeInMainWorld("kimiAgentAPI",{byokSources:{list:()=>{}}})`,
		"out/preload/preload-claw.mjs":       `// "getUserProfile": fn` + "\n" + `const s = "getUserProfile"; contextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{},preview:()=>{},save:()=>{}}})`,
	}
	got := InspectPreloadAPIs(buildTestAsar(t, bad))
	if got.GetUserProfile || got.Status != CheckStatusFail {
		t.Fatalf("getUserProfile missing from bridge object must fail even if string appears in comments/strings: %+v", got)
	}
}

func TestCatalogClosureNeverUsesIdentityAliasForImportedValidator(t *testing.T) {
	// Cross-chunk validator imported under a name that is also a string-decoder alias
	// must be resolved from the real module, never replaced by `value => value`.
	chunk := `
function realCheck(m) {
  return m && m.tool_call === true;
}
export { realCheck as ok };
`
	entry := "import { ok as _0x59c770 } from \"./chunks/helpers-XYZ.mjs\";\n" + wrapWithPlainDecoder(t, buildStrictParserBody("_0x59c770"))
	files := map[string]string{
		"package.json":                    `{"version":"7.7.7","main":"out/main/app.mjs"}`,
		"out/main/app.mjs":                entry,
		"out/main/chunks/helpers-XYZ.mjs": chunk,
		"out/preload/preload-claw.mjs":    `contextBridge.exposeInMainWorld("clawBridgeAPI",{byokSources:{list:()=>{},preview:()=>{},save:()=>{}}})`,
	}
	archive := buildTestAsar(t, files)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	got := Inspect(ctx, ProbeOptions{Archive: archive, Platform: "darwin"})
	// When strict parser runs with real validator `m.tool_call === true` over fixture catalog,
	// non-tool models are skipped or result is unverified, never falsely `verified` with all accepted
	// if real validator would reject them. Specifically must not report closure_failed unknown alias.
	if strings.Contains(got.Reason, "_0x59c770") {
		t.Fatalf("imported alias _0x59c770 leaked as unresolved identity symbol: %+v", got)
	}
}
