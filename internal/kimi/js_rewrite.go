package kimi

import (
	"reflect"
	"sort"
	"strings"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"
	"github.com/dop251/goja/unistring"
)

// rewriteJSExternalRefs renames free variable references listed in mapping to
// their resolved cross-module symbol names using goja's AST and a lexical scope
// stack. Bindings declared in a function or block only shadow references inside
// their own scope. Member property names (`obj.prop`), non-computed object keys
// (`{prop: v}`), labels, binding targets and string literals are never rewritten.
// If parsing fails it returns ok=false so callers never emit partially rewritten
// JavaScript.
func rewriteJSExternalRefs(code string, localVars map[string]bool, mapping map[string]string) (string, bool) {
	if len(mapping) == 0 {
		return code, true
	}
	const prefix = "(function(){\n"
	const suffix = "\n})"
	full := prefix + code + suffix
	prog, err := parser.ParseFile(nil, "snippet.js", full, 0)
	if err != nil {
		return code, false
	}
	fn := findSnippetFunction(prog)
	if fn == nil || fn.Body == nil {
		return code, false
	}

	r := &jsRefRewriter{mapping: mapping, full: full, seenPos: map[int]bool{}}
	r.scopes = append(r.scopes, map[string]bool{})
	for name := range localVars {
		r.scopes[0][name] = true
	}
	r.rewriteFunction(fn, false)

	if len(r.edits) == 0 {
		return code, true
	}
	sort.Slice(r.edits, func(i, j int) bool { return r.edits[i].start > r.edits[j].start })
	out := full
	for _, e := range r.edits {
		out = out[:e.start] + e.text + out[e.end:]
	}
	return strings.TrimSuffix(strings.TrimPrefix(out, prefix), suffix), true
}

func findSnippetFunction(prog *ast.Program) *ast.FunctionLiteral {
	for _, s := range prog.Body {
		if exprStmt, ok := s.(*ast.ExpressionStatement); ok {
			if fn, ok := exprStmt.Expression.(*ast.FunctionLiteral); ok {
				return fn
			}
		}
	}
	return nil
}

type jsTextEdit struct {
	start, end int
	text       string
}

type jsRefRewriter struct {
	mapping map[string]string
	full    string
	scopes  []map[string]bool
	edits   []jsTextEdit
	seenPos map[int]bool
}

func (r *jsRefRewriter) pushScope() {
	r.scopes = append(r.scopes, map[string]bool{})
}

func (r *jsRefRewriter) popScope() {
	r.scopes = r.scopes[:len(r.scopes)-1]
}

func (r *jsRefRewriter) declare(name string) {
	if name != "" {
		r.scopes[len(r.scopes)-1][name] = true
	}
}

func (r *jsRefRewriter) isLocal(name string) bool {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		if r.scopes[i][name] {
			return true
		}
	}
	return false
}

func (r *jsRefRewriter) addEdit(start, end int, text string) {
	if start < 0 || end <= start || end > len(r.full) || r.seenPos[start] {
		return
	}
	r.seenPos[start] = true
	r.edits = append(r.edits, jsTextEdit{start, end, text})
}

func (r *jsRefRewriter) rewriteIdentifier(id *ast.Identifier) {
	if id == nil {
		return
	}
	name := id.Name.String()
	if r.isLocal(name) {
		return
	}
	if repl, ok := r.mapping[name]; ok {
		s := int(id.Idx) - 1
		r.addEdit(s, s+len(name), repl)
	}
}

func (r *jsRefRewriter) rewriteFunction(fn *ast.FunctionLiteral, includeSelf bool) {
	r.pushScope()
	if includeSelf && fn.Name != nil {
		r.declare(fn.Name.Name.String())
	}
	fnScope := r.scopes[len(r.scopes)-1]
	if fn.ParameterList != nil {
		for _, b := range fn.ParameterList.List {
			collectPatternBindingNames(b.Target, fnScope)
			r.rewriteExpr(b.Initializer)
		}
		collectPatternBindingNames(fn.ParameterList.Rest, fnScope)
	}
	if fn.Body != nil {
		collectVarBindingNames(fn.Body.List, fnScope)
		collectLexicalInList(fn.Body.List, fnScope)
		for _, s := range fn.Body.List {
			r.rewriteStmt(s)
		}
	}
	r.popScope()
}

func (r *jsRefRewriter) rewriteArrow(fn *ast.ArrowFunctionLiteral) {
	r.pushScope()
	fnScope := r.scopes[len(r.scopes)-1]
	if fn.ParameterList != nil {
		for _, b := range fn.ParameterList.List {
			collectPatternBindingNames(b.Target, fnScope)
			r.rewriteExpr(b.Initializer)
		}
		collectPatternBindingNames(fn.ParameterList.Rest, fnScope)
	}
	switch body := fn.Body.(type) {
	case *ast.BlockStatement:
		collectVarBindingNames(body.List, fnScope)
		collectLexicalInList(body.List, fnScope)
		for _, s := range body.List {
			r.rewriteStmt(s)
		}
	case *ast.ExpressionBody:
		r.rewriteExpr(body.Expression)
	}
	r.popScope()
}

// collectVarBindingNames collects `var` names hoisted to the enclosing function
// scope, descending into nested blocks/loops/branches but never into nested
// functions or class bodies.
func collectVarBindingNames(stmts []ast.Statement, dst map[string]bool) {
	for _, s := range stmts {
		collectVarInStmt(s, dst)
	}
}

func collectVarInStmt(s ast.Statement, dst map[string]bool) {
	if s == nil {
		return
	}
	switch st := s.(type) {
	case *ast.BlockStatement:
		collectVarBindingNames(st.List, dst)
	case *ast.VariableStatement:
		for _, b := range st.List {
			collectPatternBindingNames(b.Target, dst)
		}
	case *ast.ForStatement:
		if init, ok := st.Initializer.(*ast.ForLoopInitializerVarDeclList); ok {
			for _, b := range init.List {
				collectPatternBindingNames(b.Target, dst)
			}
		}
		collectVarInStmt(st.Body, dst)
	case *ast.ForInStatement:
		if into, ok := st.Into.(*ast.ForIntoVar); ok && into.Binding != nil {
			collectPatternBindingNames(into.Binding.Target, dst)
		}
		collectVarInStmt(st.Body, dst)
	case *ast.ForOfStatement:
		if into, ok := st.Into.(*ast.ForIntoVar); ok && into.Binding != nil {
			collectPatternBindingNames(into.Binding.Target, dst)
		}
		collectVarInStmt(st.Body, dst)
	case *ast.IfStatement:
		collectVarInStmt(st.Consequent, dst)
		collectVarInStmt(st.Alternate, dst)
	case *ast.WhileStatement:
		collectVarInStmt(st.Body, dst)
	case *ast.DoWhileStatement:
		collectVarInStmt(st.Body, dst)
	case *ast.WithStatement:
		collectVarInStmt(st.Body, dst)
	case *ast.TryStatement:
		if st.Body != nil {
			collectVarBindingNames(st.Body.List, dst)
		}
		if st.Catch != nil && st.Catch.Body != nil {
			collectVarBindingNames(st.Catch.Body.List, dst)
		}
		if st.Finally != nil {
			collectVarBindingNames(st.Finally.List, dst)
		}
	case *ast.SwitchStatement:
		for _, c := range st.Body {
			collectVarBindingNames(c.Consequent, dst)
		}
	case *ast.LabelledStatement:
		collectVarInStmt(st.Statement, dst)
	}
}

// collectLexicalInList collects lexical bindings (let/const/class/function)
// declared directly in the given statement list, without descending into
// nested blocks.
func collectLexicalInList(stmts []ast.Statement, dst map[string]bool) {
	for _, s := range stmts {
		switch st := s.(type) {
		case *ast.LexicalDeclaration:
			for _, b := range st.List {
				collectPatternBindingNames(b.Target, dst)
			}
		case *ast.FunctionDeclaration:
			if st.Function != nil && st.Function.Name != nil {
				dst[st.Function.Name.Name.String()] = true
			}
		case *ast.ClassDeclaration:
			if st.Class != nil && st.Class.Name != nil {
				dst[st.Class.Name.Name.String()] = true
			}
		}
	}
}

func collectPatternBindingNames(t ast.Expression, dst map[string]bool) {
	if t == nil {
		return
	}
	switch p := t.(type) {
	case *ast.Identifier:
		dst[p.Name.String()] = true
	case *ast.AssignExpression:
		collectPatternBindingNames(p.Left, dst)
	case *ast.ArrayPattern:
		for _, el := range p.Elements {
			collectPatternBindingNames(el, dst)
		}
		collectPatternBindingNames(p.Rest, dst)
	case *ast.ObjectPattern:
		for _, prop := range p.Properties {
			switch pp := prop.(type) {
			case *ast.PropertyShort:
				dst[pp.Name.Name.String()] = true
			case *ast.PropertyKeyed:
				collectPatternBindingNames(pp.Value, dst)
			}
		}
		collectPatternBindingNames(p.Rest, dst)
	case *ast.SpreadElement:
		collectPatternBindingNames(p.Expression, dst)
	}
}

func (r *jsRefRewriter) rewriteBindings(list []*ast.Binding) {
	for _, b := range list {
		if b == nil {
			continue
		}
		r.rewritePatternDefaults(b.Target)
		r.rewriteExpr(b.Initializer)
	}
}

func (r *jsRefRewriter) rewriteStmt(s ast.Statement) {
	if s == nil {
		return
	}
	switch st := s.(type) {
	case *ast.BlockStatement:
		r.pushScope()
		collectLexicalInList(st.List, r.scopes[len(r.scopes)-1])
		for _, item := range st.List {
			r.rewriteStmt(item)
		}
		r.popScope()
	case *ast.VariableStatement:
		r.rewriteBindings(st.List)
	case *ast.LexicalDeclaration:
		r.rewriteBindings(st.List)
	case *ast.ExpressionStatement:
		r.rewriteExpr(st.Expression)
	case *ast.ReturnStatement:
		r.rewriteExpr(st.Argument)
	case *ast.ThrowStatement:
		r.rewriteExpr(st.Argument)
	case *ast.FunctionDeclaration:
		if st.Function != nil {
			r.rewriteFunction(st.Function, false)
		}
	case *ast.ClassDeclaration:
		if st.Class != nil {
			r.rewriteClass(st.Class)
		}
	case *ast.ForStatement:
		r.pushScope()
		scope := r.scopes[len(r.scopes)-1]
		switch init := st.Initializer.(type) {
		case *ast.ForLoopInitializerExpression:
			r.rewriteExpr(init.Expression)
		case *ast.ForLoopInitializerVarDeclList:
			r.rewriteBindings(init.List)
		case *ast.ForLoopInitializerLexicalDecl:
			for _, b := range init.LexicalDeclaration.List {
				collectPatternBindingNames(b.Target, scope)
			}
			r.rewriteBindings(init.LexicalDeclaration.List)
		}
		r.rewriteExpr(st.Test)
		r.rewriteExpr(st.Update)
		r.rewriteStmt(st.Body)
		r.popScope()
	case *ast.ForInStatement:
		r.rewriteForInOf(st.Into, st.Source, st.Body)
	case *ast.ForOfStatement:
		r.rewriteForInOf(st.Into, st.Source, st.Body)
	case *ast.IfStatement:
		r.rewriteExpr(st.Test)
		r.rewriteStmt(st.Consequent)
		r.rewriteStmt(st.Alternate)
	case *ast.WhileStatement:
		r.rewriteExpr(st.Test)
		r.rewriteStmt(st.Body)
	case *ast.DoWhileStatement:
		r.rewriteExpr(st.Test)
		r.rewriteStmt(st.Body)
	case *ast.TryStatement:
		if st.Body != nil {
			r.rewriteStmt(st.Body)
		}
		if st.Catch != nil && st.Catch.Body != nil {
			r.pushScope()
			collectPatternBindingNames(st.Catch.Parameter, r.scopes[len(r.scopes)-1])
			collectLexicalInList(st.Catch.Body.List, r.scopes[len(r.scopes)-1])
			for _, item := range st.Catch.Body.List {
				r.rewriteStmt(item)
			}
			r.popScope()
		}
		if st.Finally != nil {
			r.rewriteStmt(st.Finally)
		}
	case *ast.SwitchStatement:
		r.rewriteExpr(st.Discriminant)
		r.pushScope()
		scope := r.scopes[len(r.scopes)-1]
		for _, c := range st.Body {
			collectLexicalInList(c.Consequent, scope)
		}
		for _, c := range st.Body {
			r.rewriteExpr(c.Test)
			for _, item := range c.Consequent {
				r.rewriteStmt(item)
			}
		}
		r.popScope()
	case *ast.LabelledStatement:
		r.rewriteStmt(st.Statement)
	case *ast.WithStatement:
		r.rewriteExpr(st.Object)
		r.rewriteStmt(st.Body)
	}
}

func (r *jsRefRewriter) rewriteForInOf(into ast.ForInto, source ast.Expression, body ast.Statement) {
	r.rewriteExpr(source)
	r.pushScope()
	scope := r.scopes[len(r.scopes)-1]
	switch v := into.(type) {
	case *ast.ForIntoVar:
		if v.Binding != nil {
			collectPatternBindingNames(v.Binding.Target, scope)
		}
	case *ast.ForDeclaration:
		collectPatternBindingNames(v.Target, scope)
	}
	r.rewriteStmt(body)
	r.popScope()
}

func (r *jsRefRewriter) rewriteClass(c *ast.ClassLiteral) {
	r.rewriteExpr(c.SuperClass)
	r.pushScope()
	if c.Name != nil {
		r.declare(c.Name.Name.String())
	}
	for _, el := range c.Body {
		switch item := el.(type) {
		case *ast.FieldDefinition:
			if item.Computed {
				r.rewriteExpr(item.Key)
			}
			r.rewriteExpr(item.Initializer)
		case *ast.MethodDefinition:
			if item.Computed {
				r.rewriteExpr(item.Key)
			}
			if item.Body != nil {
				r.rewriteFunction(item.Body, false)
			}
		}
	}
	r.popScope()
}

func (r *jsRefRewriter) rewriteExpr(e ast.Expression) {
	if e == nil {
		return
	}
	switch v := e.(type) {
	case *ast.Identifier:
		r.rewriteIdentifier(v)
	case *ast.Optional:
		r.rewriteExpr(v.Expression)
	case *ast.OptionalChain:
		r.rewriteExpr(v.Expression)
	case *ast.FunctionLiteral:
		r.rewriteFunction(v, true)
	case *ast.ArrowFunctionLiteral:
		r.rewriteArrow(v)
	case *ast.ClassLiteral:
		r.rewriteClass(v)
	case *ast.DotExpression:
		r.rewriteExpr(v.Left)
	case *ast.PrivateDotExpression:
		r.rewriteExpr(v.Left)
	case *ast.BracketExpression:
		r.rewriteExpr(v.Left)
		r.rewriteExpr(v.Member)
	case *ast.CallExpression:
		r.rewriteExpr(v.Callee)
		for _, a := range v.ArgumentList {
			r.rewriteExpr(a)
		}
	case *ast.NewExpression:
		r.rewriteExpr(v.Callee)
		for _, a := range v.ArgumentList {
			r.rewriteExpr(a)
		}
	case *ast.AssignExpression:
		switch lhs := v.Left.(type) {
		case *ast.Identifier:
			r.rewriteIdentifier(lhs)
		case *ast.DotExpression, *ast.BracketExpression:
			r.rewriteExpr(lhs)
		case *ast.ObjectPattern, *ast.ArrayPattern:
			r.rewritePatternDefaults(lhs)
		}
		r.rewriteExpr(v.Right)
	case *ast.BinaryExpression:
		r.rewriteExpr(v.Left)
		r.rewriteExpr(v.Right)
	case *ast.UnaryExpression:
		r.rewriteExpr(v.Operand)
	case *ast.YieldExpression:
		r.rewriteExpr(v.Argument)
	case *ast.AwaitExpression:
		r.rewriteExpr(v.Argument)
	case *ast.ConditionalExpression:
		r.rewriteExpr(v.Test)
		r.rewriteExpr(v.Consequent)
		r.rewriteExpr(v.Alternate)
	case *ast.SequenceExpression:
		for _, item := range v.Sequence {
			r.rewriteExpr(item)
		}
	case *ast.TemplateLiteral:
		r.rewriteExpr(v.Tag)
		for _, item := range v.Expressions {
			r.rewriteExpr(item)
		}
	case *ast.SpreadElement:
		r.rewriteExpr(v.Expression)
	case *ast.ArrayLiteral:
		for _, el := range v.Value {
			r.rewriteExpr(el)
		}
	case *ast.ObjectLiteral:
		for _, p := range v.Value {
			r.rewriteObjectProperty(p)
		}
	}
}

func (r *jsRefRewriter) rewritePatternDefaults(t ast.Expression) {
	switch p := t.(type) {
	case *ast.AssignExpression:
		r.rewritePatternDefaults(p.Left)
		r.rewriteExpr(p.Right)
	case *ast.ArrayPattern:
		for _, el := range p.Elements {
			r.rewritePatternDefaults(el)
		}
		r.rewritePatternDefaults(p.Rest)
	case *ast.ObjectPattern:
		for _, prop := range p.Properties {
			switch pp := prop.(type) {
			case *ast.PropertyShort:
				r.rewriteExpr(pp.Initializer)
			case *ast.PropertyKeyed:
				if pp.Computed {
					r.rewriteExpr(pp.Key)
				}
				r.rewritePatternDefaults(pp.Value)
			}
		}
		r.rewritePatternDefaults(p.Rest)
	}
}

func (r *jsRefRewriter) rewriteObjectProperty(p ast.Property) {
	switch pp := p.(type) {
	case *ast.PropertyShort:
		name := pp.Name.Name.String()
		if !r.isLocal(name) {
			if repl, ok := r.mapping[name]; ok {
				s := int(pp.Name.Idx) - 1
				r.addEdit(s, s+len(name), name+": "+repl)
			}
		}
		if pp.Initializer != nil {
			r.rewriteExpr(pp.Initializer)
		}
	case *ast.PropertyKeyed:
		if pp.Computed {
			r.rewriteExpr(pp.Key)
		}
		r.rewriteExpr(pp.Value)
	}
}

// neutralizeDeadDecoderBindings removes dead local bindings to string-table
// decoder functions (`const x = decoderAlias`) after the module's strings have
// already been decoded. A binding's right-hand side is replaced with `void 0`
// ONLY when `x` is a simple identifier that has ZERO other occurrences in the
// entire AST (no reads, writes, calls, optional calls, property accesses,
// destructuring or shorthand object references). After removal, if ANY reference
// to any `decoderAliases` name still exists anywhere in the AST, ok=false so
// undecoded decoder behavior can never execute under a fabricated binding.
// neutralizeDeadDecoderBindings removes pure decoder-alias copy chains
// (`const a = decoder, b = a;`) after strings in `code` have already been decoded.
// A local binding X is folded to `void 0` ONLY IF every reference to X outside
// its own declaration target sits strictly in the Initializer of another binding
// in the same pure-copy candidate set. Any remaining reference to a decoder alias
// after folding causes ok=false.
// neutralizeDeadDecoderBindings removes pure decoder-alias copy declarations
// (`const a = decoder, b = a;`) after strings in `code` have already been decoded.
// A candidate binding X (local non-keyword name, not an import binding known to
// the caller's `mapping` keys) is folded to `void 0` ONLY IF every reference to X
// outside declaration binding positions sits in the Initializer of another
// candidate declaration. After folding, any remaining reference to a decoder
// alias outside binding-target positions returns ok=false.
func neutralizeDeadDecoderBindings(code string, decoderAliases map[string]bool, extraLocalNames ...map[string]bool) (string, bool) {
	if len(decoderAliases) == 0 {
		return code, true
	}
	extraLocals := map[string]bool{}
	for _, m := range extraLocalNames {
		for k := range m {
			extraLocals[k] = true
		}
	}
	const prefix = "(function(){\n"
	const suffix = "\n})"
	full := prefix + code + suffix
	prog, err := parser.ParseFile(nil, "snippet.js", full, 0)
	if err != nil {
		return code, false
	}

	// Collect binding target positions across the whole wrapper body (no nested-function skipping).
	declTargetPos := map[int]bool{}
	collectDeclTargetPositions(reflect.ValueOf(prog.Body), declTargetPos)

	type decl struct {
		name     string
		rhsName  string
		targetAt int
		rhsAt    int
	}
	// Collect all `const/let/var` simple bindings inside the wrapper body (including nested functions).
	var decls []decl
	for _, b := range collectBindingsInBlockList(prog) {
		id, ok := b.Target.(*ast.Identifier)
		if !ok {
			continue
		}
		rhs, ok := b.Initializer.(*ast.Identifier)
		if !ok {
			continue
		}
		decls = append(decls, decl{id.Name.String(), rhs.Name.String(), int(id.Idx) - 1, int(rhs.Idx) - 1})
	}

	posByName := map[string][]int{}
	walkAllIdentifiers(prog, func(id *ast.Identifier) {
		p := int(id.Idx) - 1
		posByName[id.Name.String()] = append(posByName[id.Name.String()], p)
	})

	// A pure-copy candidate has RHS equal to a decoder alias OR to another candidate's name.
	// Do NOT exclude names merely because plan.aliases happens to include local copy names:
	// the fold rule below still requires all of X's uses to be in pure-copy RHS positions.
	isCandidate := map[string]bool{}
	for _, d := range decls {
		if extraLocals[d.name] || d.rhsName == d.name {
			continue
		}
		if decoderAliases[d.rhsName] {
			isCandidate[d.name] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, d := range decls {
			if !isCandidate[d.name] && !extraLocals[d.name] && d.rhsName != d.name && isCandidate[d.rhsName] {
				isCandidate[d.name] = true
				changed = true
			}
		}
	}

	allowedPositions := map[int]bool{}
	candidateTargets := map[int]bool{}
	for _, d := range decls {
		if isCandidate[d.name] {
			allowedPositions[d.rhsAt] = true
			candidateTargets[d.targetAt] = true
		}
	}

	foldTargets := map[string]bool{}
	for name := range isCandidate {
		ok := true
		for _, p := range posByName[name] {
			if candidateTargets[p] {
				continue
			}
			if !allowedPositions[p] {
				ok = false
				break
			}
		}
		if !ok {
			// All-or-nothing rule: never fold half of a pure-copy chain. Partial
			// folding could make an un-folded reader (e.g. `b === undefined`)
			// observe a fabricated `undefined`.
			return code, false
		}
		foldTargets[name] = true
	}

	// Remove entire dead declarators when simple, or replace RHS with `void 0` (keeps `, b = ...` valid).
	var edits []jsTextEdit
	for _, d := range decls {
		if !foldTargets[d.name] || !isCandidate[d.name] {
			continue
		}
		if !decoderAliases[d.rhsName] && !foldTargets[d.rhsName] {
			continue
		}
		edits = append(edits, jsTextEdit{start: d.rhsAt, end: d.rhsAt + len(d.rhsName)})
	}

	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	out := full
	seenPos := map[int]bool{}
	for _, e := range edits {
		if seenPos[e.start] || e.end > len(out) {
			continue
		}
		seenPos[e.start] = true
		out = out[:e.start] + "void 0" + out[e.end:]
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(out, prefix), suffix)

	// Strict residual check: after folding, any reference to a decoder alias that is NOT
	// a binding target position (declaration LHS / param / function name) fails.
	prog2, err := parser.ParseFile(nil, "snippet.js", prefix+trimmed+suffix, 0)
	if err != nil {
		return code, false
	}
	declTargetPos2 := map[int]bool{}
	collectDeclTargetPositions(reflect.ValueOf(prog2.Body), declTargetPos2)
	residual := false
	// Walk identifiers including property names? DotExpression.Identifier is visited? walkAllIdentifiers skips DotExpression.Identifier;
	// property names cannot invoke a decoder function, only value references can. So skipping DotExpression.Identifier is correct.
	walkAllIdentifiers(prog2, func(id *ast.Identifier) {
		p := int(id.Idx) - 1
		if declTargetPos2[p] {
			return
		}
		if decoderAliases[id.Name.String()] {
			residual = true
		}
	})
	if residual {
		return code, false
	}
	return trimmed, true
}

func collectDeclTargetPositions(v reflect.Value, out map[int]bool) {
	seen := map[uintptr]bool{}
	var walk func(val reflect.Value, inBinding bool)
	walk = func(val reflect.Value, inBinding bool) {
		if !val.IsValid() {
			return
		}
		switch val.Kind() {
		case reflect.Pointer, reflect.Interface:
			if val.IsNil() {
				return
			}
			if val.Kind() == reflect.Pointer {
				ptr := val.Pointer()
				if seen[ptr] {
					return
				}
				seen[ptr] = true
				if id, ok := val.Interface().(*ast.Identifier); ok {
					if inBinding {
						out[int(id.Idx)-1] = true
					}
					return
				}
				if b, ok := val.Interface().(*ast.Binding); ok {
					// Target is always a binding position; Initializer is an expression.
					if b.Target != nil {
						walk(reflect.ValueOf(b.Target), true)
					}
					if b.Initializer != nil {
						walk(reflect.ValueOf(b.Initializer), false)
					}
					return
				}
			}
			walk(val.Elem(), inBinding)
		case reflect.Struct:
			// Check specific AST node structs:
			if val.CanAddr() {
				switch n := val.Addr().Interface().(type) {
				case *ast.FunctionLiteral:
					if n.Name != nil {
						out[int(n.Name.Idx)-1] = true
					}
					if n.ParameterList != nil {
						for _, b := range n.ParameterList.List {
							walk(reflect.ValueOf(b), true)
						}
						if n.ParameterList.Rest != nil {
							walk(reflect.ValueOf(n.ParameterList.Rest), true)
						}
					}
					if n.Body != nil {
						walk(reflect.ValueOf(n.Body), false)
					}
					return
				case *ast.ArrowFunctionLiteral:
					if n.ParameterList != nil {
						for _, b := range n.ParameterList.List {
							walk(reflect.ValueOf(b), true)
						}
						if n.ParameterList.Rest != nil {
							walk(reflect.ValueOf(n.ParameterList.Rest), true)
						}
					}
					walk(reflect.ValueOf(n.Body), false)
					return
				case *ast.ClassLiteral:
					if n.Name != nil {
						out[int(n.Name.Idx)-1] = true
					}
				case *ast.DotExpression:
					// Only Left is a value reference; Identifier is property name (neither binding nor value ref).
					walk(reflect.ValueOf(n.Left), false)
					return
				case *ast.PropertyShort:
					if inBinding {
						out[int(n.Name.Idx)-1] = true
					}
					// Initializer (destructuring default) is a normal expression!
					if n.Initializer != nil {
						walk(reflect.ValueOf(n.Initializer), false)
					}
					return
				case *ast.PropertyKeyed:
					if n.Computed && n.Key != nil {
						walk(reflect.ValueOf(n.Key), false)
					}
					walk(reflect.ValueOf(n.Value), inBinding)
					return
				}
			}
			for i := 0; i < val.NumField(); i++ {
				f := val.Type().Field(i)
				if f.PkgPath != "" || f.Type.PkgPath() == "github.com/dop251/goja/file" || f.Type.PkgPath() == "github.com/dop251/goja/token" || f.Type == reflect.TypeOf(unistring.String("")) {
					continue
				}
				// VariableDeclaration.List / LexicalDeclaration.List / ForLoopInitializerList contain *ast.Binding (handled above).
				// CatchStatement.Parameter is a BindingTarget directly:
				if tn := val.Type().Name(); tn == "CatchStatement" && f.Name == "Parameter" {
					walk(val.Field(i), true)
					continue
				}
				walk(val.Field(i), inBinding)
			}
		case reflect.Slice:
			if val.Type().Elem() == reflect.TypeOf(byte(0)) {
				return
			}
			for i := 0; i < val.Len(); i++ {
				walk(val.Index(i), inBinding)
			}
		}
	}
	walk(v, false)
}

func collectBindingsInBlockList(root ast.Node) []*ast.Binding {
	var out []*ast.Binding
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if !v.IsValid() {
			return
		}
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if v.IsNil() {
				return
			}
			if v.Kind() == reflect.Pointer {
				ptr := v.Pointer()
				if seen[ptr] {
					return
				}
				seen[ptr] = true
				if vd, ok := v.Interface().(*ast.VariableStatement); ok {
					for _, bb := range vd.List {
						out = append(out, bb)
					}
					// Still walk fields to find nested initializers? Declarations inside function expressions will be found via their BlockStatement.
				}
				if ld, ok := v.Interface().(*ast.LexicalDeclaration); ok {
					for _, bb := range ld.List {
						out = append(out, bb)
					}
				}
				if vd, ok := v.Interface().(*ast.VariableDeclaration); ok {
					for _, bb := range vd.List {
						out = append(out, bb)
					}
					return // avoid re-adding via embedded fields
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			if st, ok := v.Addr().Interface().(*ast.VariableDeclaration); ok {
				for _, bb := range st.List {
					out = append(out, bb)
				}
				return
			}
			for i := 0; i < v.NumField(); i++ {
				f := v.Type().Field(i)
				if f.PkgPath != "" || f.Type.PkgPath() == "github.com/dop251/goja/file" || f.Type.PkgPath() == "github.com/dop251/goja/token" || f.Type == reflect.TypeOf(unistring.String("")) {
					continue
				}
				walk(v.Field(i))
			}
		case reflect.Slice:
			if v.Type().Elem() == reflect.TypeOf(byte(0)) {
				return
			}
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(root))
	return out
}

func walkAllIdentifiers(node ast.Node, visit func(*ast.Identifier)) {
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if !v.IsValid() {
			return
		}
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if v.IsNil() {
				return
			}
			if v.Kind() == reflect.Pointer {
				ptr := v.Pointer()
				if seen[ptr] {
					return
				}
				seen[ptr] = true
			}
			if v.Kind() == reflect.Pointer {
				if id, ok := v.Interface().(*ast.Identifier); ok {
					visit(id)
					return
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			if id, ok := v.Interface().(ast.Identifier); ok {
				visit(&id)
				return
			}
			for i := 0; i < v.NumField(); i++ {
				f := v.Type().Field(i)
				// Skip file.Idx, token.Token, unistring.String, string, and source file metadata.
				if f.Type == reflect.TypeOf(unistring.String("")) || f.Type.PkgPath() == "github.com/dop251/goja/file" || f.Type.PkgPath() == "github.com/dop251/goja/token" {
					continue
				}
				if f.PkgPath != "" { // unexported field
					continue
				}
				walk(v.Field(i))
			}
		case reflect.Slice:
			if v.Type().Elem() == reflect.TypeOf(byte(0)) {
				return
			}
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(node))
}
func checkResidualRefs(prog *ast.Program, aliases map[string]bool, found *bool) {
	walkAllIdentifiers(prog, func(id *ast.Identifier) {
		if aliases[id.Name.String()] {
			*found = true
		}
	})
}

func collectAllFunctionLiterals(prog *ast.Program) []*ast.FunctionLiteral {
	var out []*ast.FunctionLiteral
	walkFuncNodes(prog, &out)
	return out
}

func walkFuncNodes(n ast.Node, out *[]*ast.FunctionLiteral) {
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		if !v.IsValid() {
			return
		}
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if v.IsNil() {
				return
			}
			if v.Kind() == reflect.Pointer {
				ptr := v.Pointer()
				if seen[ptr] {
					return
				}
				seen[ptr] = true
				if fn, ok := v.Interface().(*ast.FunctionLiteral); ok {
					*out = append(*out, fn)
					// Continue into fn fields to find nested functions too.
				}
			}
			walk(v.Elem())
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				f := v.Type().Field(i)
				if f.PkgPath != "" || f.Type.PkgPath() == "github.com/dop251/goja/file" || f.Type.PkgPath() == "github.com/dop251/goja/token" || f.Type == reflect.TypeOf(unistring.String("")) {
					continue
				}
				walk(v.Field(i))
			}
		case reflect.Slice:
			if v.Type().Elem() == reflect.TypeOf(byte(0)) {
				return
			}
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(n))
}

func rewriteModuleJS(code string, localVars map[string]bool, mapping map[string]string, decoderAliases map[string]bool) (string, bool) {
	if len(decoderAliases) == 0 {
		return rewriteJSExternalRefs(code, localVars, mapping)
	}
	cleaned, ok := neutralizeDeadDecoderBindings(code, decoderAliases, localVars)
	if !ok {
		return code, false
	}
	return rewriteJSExternalRefs(cleaned, localVars, mapping)
}
