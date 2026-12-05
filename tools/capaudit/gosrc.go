// Go side of the capability audit: ast-only extraction from packages/**.
//
// Nothing is built or executed: the scanner parses every non-test Go file and
// reads the same registration shapes the kernel and the packages define
// (registry.Register rows, ctx.Provide service keys, ctx.Emit/On event names,
// gateway.Unary/Stream endpoints, tools.DefineTool names, schemastery fields,
// command and skill registrations), resolving identifier constants so a
// `const EvChanged = "schedule/changed"` is reported under its wire name.
package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// goPkg is one Go package directory with its parsed files.
type goPkg struct {
	Dir     string // absolute
	Rel     string // repo-relative, slash separated
	Fset    *token.FileSet
	Files   []*ast.File
	Consts  map[string]string   // package-level ident → resolved string literal
	Refs    map[string]ast.Expr // package-level ident → value expression (for late resolution)
	Imports map[string]string   // local name → import path
}

// goCaps is what one Go package declares, per face.
type goCaps struct {
	Entry       map[string]cite
	Subpaths    map[string]cite
	Exports     map[string]cite
	ExportTypes map[string]cite
	Services    map[string]cite
	Events      map[string]cite
	Remotes     map[string]cite
	Tools       map[string]cite
	Config      map[string]cite
	Commands    map[string]cite
	Skills      map[string]cite
	// PackageName is the `const PackageName` value, empty when undeclared.
	PackageName string
	// HasPlugin reports whether the package registers a Loader row at all.
	HasPlugin bool

	Unresolved []unresolved
}

func newGoCaps() *goCaps {
	return &goCaps{
		Entry: map[string]cite{}, Subpaths: map[string]cite{}, Exports: map[string]cite{}, ExportTypes: map[string]cite{}, Services: map[string]cite{},
		Events: map[string]cite{}, Remotes: map[string]cite{}, Tools: map[string]cite{},
		Config: map[string]cite{}, Commands: map[string]cite{}, Skills: map[string]cite{},
	}
}

func (c *goCaps) add(m map[string]cite, name string, rel string, line int) {
	if name == "" {
		return
	}
	if _, ok := m[name]; !ok {
		m[name] = cite{File: rel, Line: line}
	}
}

func (c *goCaps) unresolved(face, where, reason string) {
	c.Unresolved = append(c.Unresolved, unresolved{Face: face, Where: where, Reason: reason})
}

// modulePath is the Go module prefix used to map import paths to directories.
const modulePath = "github.com/zeokeel/zeokeel/"

// parseGoPkg parses every non-test Go file of dir.
func parseGoPkg(dir, rel string) (*goPkg, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	pkg := &goPkg{Dir: dir, Rel: rel, Fset: token.NewFileSet(), Consts: map[string]string{}, Refs: map[string]ast.Expr{}, Imports: map[string]string{}}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(dir, name)
		file, err := parser.ParseFile(pkg.Fset, path, nil, 0)
		if err != nil {
			return pkg, err
		}
		pkg.Files = append(pkg.Files, file)
		for _, imp := range file.Imports {
			importPath, _ := strconv.Unquote(imp.Path.Value)
			local := ""
			if imp.Name != nil {
				local = imp.Name.Name
			} else {
				local = pathBase(importPath)
			}
			if local != "" && local != "_" && local != "." {
				pkg.Imports[local] = importPath
			}
		}
	}
	return pkg, nil
}

func pathBase(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// collectConsts records package-level string constants and the few var forms
// that carry a service key or a package name.
func (p *goPkg) collectConsts() {
	for _, file := range p.Files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != len(vs.Values) {
					continue
				}
				for i, name := range vs.Names {
					if _, exists := p.Refs[name.Name]; !exists {
						p.Refs[name.Name] = vs.Values[i]
					}
				}
			}
		}
	}
}

// stringLiteral unwraps a string literal, or `cordis.NewServiceKey[T]("x")`.
func stringLiteral(e ast.Expr) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			s, err := strconv.Unquote(v.Value)
			if err == nil {
				return s, true
			}
		}
	case *ast.CallExpr:
		if len(v.Args) == 1 {
			if s, ok := stringLiteral(v.Args[0]); ok {
				return s, true
			}
		}
	}
	return "", false
}

// goIndex resolves identifiers across packages (another package's ServiceName
// or event constant).
type goIndex struct {
	pkgs map[string]*goPkg // repo-relative dir → package
}

func (ix *goIndex) pkgForImport(importPath string) *goPkg {
	if !strings.HasPrefix(importPath, modulePath) {
		return nil
	}
	rel := strings.TrimPrefix(importPath, modulePath)
	return ix.pkgs[rel]
}

// resolveString turns an expression into the string it denotes: a literal, a
// same-package constant (or a var whose value is a literal/wrapped literal such
// as `cordis.NewServiceKey[*Svc](ServiceName)`), or `<pkg>.<Const>` from an
// imported package. depth bounds the reference chain.
func (ix *goIndex) resolveString(p *goPkg, e ast.Expr) (string, bool) {
	return ix.resolveStringDepth(p, e, 0)
}

func (ix *goIndex) resolveStringDepth(p *goPkg, e ast.Expr, depth int) (string, bool) {
	if depth > 6 || e == nil {
		return "", false
	}
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			s, err := strconv.Unquote(v.Value)
			if err == nil {
				return s, true
			}
		}
	case *ast.ParenExpr:
		return ix.resolveStringDepth(p, v.X, depth+1)
	case *ast.CallExpr:
		// `cordis.NewServiceKey[*Svc]("x")`, `brandString("x")`, …
		for _, arg := range v.Args {
			if s, ok := ix.resolveStringDepth(p, arg, depth+1); ok {
				return s, true
			}
		}
	case *ast.Ident:
		if s, ok := p.Consts[v.Name]; ok {
			return s, true
		}
		if ref, ok := p.Refs[v.Name]; ok {
			if s, resolved := ix.resolveStringDepth(p, ref, depth+1); resolved {
				if _, exists := p.Consts[v.Name]; !exists {
					p.Consts[v.Name] = s
				}
				return s, true
			}
		}
	case *ast.SelectorExpr:
		if x, ok := v.X.(*ast.Ident); ok {
			if importPath, ok := p.Imports[x.Name]; ok {
				if dep := ix.pkgForImport(importPath); dep != nil {
					if s, ok := dep.Consts[v.Sel.Name]; ok {
						return s, true
					}
					if ref, ok := dep.Refs[v.Sel.Name]; ok {
						if s, ok := ix.resolveStringDepth(dep, ref, depth+1); ok {
							dep.Consts[v.Sel.Name] = s
							return s, true
						}
					}
				}
			}
		}
	}
	return "", false
}

// lineOf returns the source line number of a node.
func (p *goPkg) lineOf(n ast.Node) int {
	pos := p.Fset.Position(n.Pos())
	return pos.Line
}

// scanGoPkg extracts every capability face from one parsed package.
func scanGoPkg(ix *goIndex, p *goPkg, caps *goCaps) {
	// Exports: package-level declared names (non-test files only).
	for _, file := range p.Files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.IsExported() {
					caps.add(caps.Exports, d.Name.Name, p.Rel, p.lineOf(d))
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name.IsExported() {
							caps.add(caps.ExportTypes, s.Name.Name, p.Rel, p.lineOf(s))
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.IsExported() {
								caps.add(caps.Exports, n.Name, p.Rel, p.lineOf(n))
							}
						}
					}
				}
			}
		}
	}
	if name, ok := p.Consts["PackageName"]; ok {
		caps.PackageName = name
	}
	scanGoDeclaredKeys(ix, p, caps)
	scanGoConfig(ix, p, caps)

	skillFiles := map[*ast.File]bool{}
	for _, file := range p.Files {
		skillFiles[file] = fileCallsRegisterProvider(file)
	}

	for _, file := range p.Files {
		fileRel := relToRepo(p.filePath(file))
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				scanGoCall(ix, p, caps, node, fileRel)
			case *ast.CompositeLit:
				scanGoComposite(ix, p, caps, node, fileRel)
			}
			return true
		})
	}

	// Skill names: only for files that register a provider; when none is a
	// literal the skill is loaded at runtime and reported as unresolved.
	for _, file := range p.Files {
		if !skillFiles[file] {
			continue
		}
		found := false
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			typeName := compositeTypeName(lit)
			if !strings.Contains(typeName, "SkillCandidate") && !strings.Contains(typeName, "SkillDefinition") && !strings.Contains(typeName, "SkillRegistration") {
				return true
			}
			if name, line, ok := fieldString(ix, p, lit, "Name"); ok {
				caps.add(caps.Skills, name, relToRepo(p.filePath(file)), line)
				found = true
			}
			return true
		})
		if !found {
			caps.unresolved("skill", relToRepo(p.filePath(file)), "注册了 skill provider，但技能名由运行时决定")
		}
	}
}

func fileCallsRegisterProvider(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RegisterProvider" {
			found = true
			return false
		}
		return true
	})
	return found
}

// filePath returns the path of a parsed file for reporting.
func (p *goPkg) filePath(f *ast.File) string {
	pos := p.Fset.Position(f.Pos())
	return pos.Filename
}

// scanGoCall reads the registration calls the packages use.
func scanGoCall(ix *goIndex, p *goPkg, caps *goCaps, call *ast.CallExpr, fileRel string) {
	// `tools.DefineTool[A, B](…)` parses as an Index(Index)ListExpr whose base
	// is the selector, so the callee is unwrapped before matching.
	fun := call.Fun
	for {
		switch x := fun.(type) {
		case *ast.IndexExpr:
			fun = x.X
			continue
		case *ast.IndexListExpr:
			fun = x.X
			continue
		}
		break
	}
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		id, isIdent := fun.(*ast.Ident)
		if isIdent && id.Name == "Register" {
			scanCommandOrToolArgs(ix, p, caps, call, p.lineOf(call), fileRel)
		}
		// Package- or file-level helpers: `OnWaterfall(ctx, EvX, fn)`,
		// `OnCreated(ctx, fn)`, `EmitChanged(ctx, …)`. A namespaced second
		// argument next to a context first argument is an event name.
		if len(call.Args) >= 2 && looksLikeContextExpr(call.Args[0]) {
			if ev, ok := ix.resolveString(p, call.Args[1]); ok && strings.Contains(ev, "/") {
				caps.add(caps.Events, ev, fileRel, p.lineOf(call))
			}
		}
		return
	}
	method := sel.Sel.Name
	line := p.lineOf(call)
	receiver := receiverName(sel.X)

	switch method {
	case "Unary", "Stream":
		if len(call.Args) >= 2 {
			ns, ok1 := ix.resolveString(p, call.Args[0])
			m, ok2 := ix.resolveString(p, call.Args[1])
			if ok1 && ok2 {
				caps.add(caps.Remotes, ns+"/"+m, fileRel, line)
			} else {
				caps.unresolved("remote", p.Rel+":"+itoa(line), "gateway."+method+" 的命名空间/方法名无法静态解析")
			}
		}
	case "Provide", "Set":
		// Service registration takes a key value (`Key`, `dshfs.Key`,
		// `NewServiceKey(...)`), never a bare string: `header.Set("Content-Type", …)`
		// is an HTTP header, not a service. Package-level `cordis.Provide(ctx, Key, v)`
		// has the ctx as its first argument instead of the receiver.
		if len(call.Args) == 0 {
			return
		}
		keyArg := call.Args[0]
		keyIsCtx := receiver == "cordis" && len(call.Args) >= 2
		if keyIsCtx {
			keyArg = call.Args[1]
		}
		looksLikeCtx := strings.Contains(strings.ToLower(receiver), "ctx") || keyIsCtx
		if _, isLiteral := keyArg.(*ast.BasicLit); isLiteral {
			return
		}
		if !looksLikeCtx {
			return
		}
		if key, ok := ix.resolveString(p, keyArg); ok && isServiceName(key) {
			caps.add(caps.Services, key, fileRel, line)
		} else {
			caps.unresolved("service", fileRel+":"+itoa(line), "ctx."+method+" 的键无法静态解析")
		}
	case "Emit", "On", "Waterfall", "Bail", "emit", "on", "waterfall", "bail":
		// Event APIs take the name as the first argument on a context, and as
		// the second on local publishers such as `p.waterfall(exec, EvX, …)`.
		looksLikeCtx := strings.Contains(strings.ToLower(receiver), "ctx")
		matched := false
		for i, arg := range call.Args {
			if i > 2 {
				break
			}
			if ev, ok := ix.resolveString(p, arg); ok && strings.Contains(ev, "/") {
				caps.add(caps.Events, ev, fileRel, line)
				matched = true
				break
			}
		}
		if !matched && len(call.Args) > 0 {
			if _, ok := ix.resolveString(p, call.Args[0]); !ok && looksLikeCtx {
				caps.unresolved("event", fileRel+":"+itoa(line), "ctx."+method+" 的事件名无法静态解析")
			}
		}
	case "Register", "RegisterBrowserOnly":
		// Loader rows are registered as `name → plugin factory` by whatever
		// registry package the host uses (`registry.Register`,
		// `internal.Register`, …). A browser-only row
		// (`registry.RegisterBrowserOnly`) is the same Loader row with DSH's
		// empty `apply`; the row name is a DSH package name, which
		// distinguishes them from tool/command registrations (ctx first).
		if len(call.Args) >= 1 {
			if name, ok := ix.resolveString(p, call.Args[0]); ok && strings.HasPrefix(name, "@") {
				caps.add(caps.Entry, name, fileRel, line)
				caps.add(caps.Subpaths, name, fileRel, line)
				caps.HasPlugin = true
				return
			}
		}
		switch receiver {
		case "commands", "runtime", "registry":
			scanCommandOrToolArgs(ix, p, caps, call, line, fileRel)
		}
	}
	// Helper-style subscriptions: `scope.On(ctx, EvX, …)`,
	// `session.OnCreated(ctx, …)` wrappers that take the context first. A
	// namespaced second argument next to a context first argument is an event
	// name (tool/command registrations take a definition there instead).
	if len(call.Args) >= 2 && looksLikeContextExpr(call.Args[0]) {
		if ev, ok := ix.resolveString(p, call.Args[1]); ok && strings.Contains(ev, "/") {
			switch method {
			case "Register", "Field":
			default:
				caps.add(caps.Events, ev, fileRel, line)
			}
		}
	}
	// tools.DefineTool(...) is a call whose argument carries the name.
	if sel.Sel.Name == "DefineTool" || sel.Sel.Name == "defineTool" {
		for _, arg := range call.Args {
			if lit, ok := arg.(*ast.CompositeLit); ok {
				if name, nline, ok := fieldString(ix, p, lit, "Name"); ok {
					caps.add(caps.Tools, name, fileRel, nline)
				}
			}
		}
	}
}

// scanCommandOrToolArgs finds `commands.CommandDefinition{Name: "x"}` and
// `tools.ToolDefinition{Name: "x"}` literals passed to a Register call.
func scanCommandOrToolArgs(ix *goIndex, p *goPkg, caps *goCaps, call *ast.CallExpr, line int, fileRel string) {
	for _, arg := range call.Args {
		lit, ok := arg.(*ast.CompositeLit)
		if !ok {
			continue
		}
		typeName := compositeTypeName(lit)
		name, nline, found := fieldString(ix, p, lit, "Name")
		if !found {
			continue
		}
		switch {
		case strings.Contains(typeName, "CommandDefinition"):
			caps.add(caps.Commands, name, fileRel, nline)
		case strings.Contains(typeName, "ToolDefinition"):
			caps.add(caps.Tools, name, fileRel, nline)
		}
	}
}

// scanGoComposite reads struct literals directly (tool definitions and command
// definitions built as values before being registered).
func scanGoComposite(ix *goIndex, p *goPkg, caps *goCaps, lit *ast.CompositeLit, fileRel string) {
	typeName := compositeTypeName(lit)
	if typeName == "" {
		return
	}
	if !strings.Contains(typeName, "ToolDefinition") && !strings.Contains(typeName, "CommandDefinition") &&
		!strings.HasSuffix(typeName, "ToolSchema") {
		return
	}
	name, line, ok := fieldString(ix, p, lit, "Name")
	if !ok {
		if strings.HasSuffix(typeName, "ToolDefinition") {
			caps.unresolved("tool", fileRel+":"+itoa(p.lineOf(lit)), "工具定义的名字不是字面量（由循环/变量构造）")
		}
		return
	}
	if strings.Contains(typeName, "CommandDefinition") {
		caps.add(caps.Commands, name, fileRel, line)
	} else {
		caps.add(caps.Tools, name, fileRel, line)
	}
}

func compositeTypeName(lit *ast.CompositeLit) string {
	switch t := lit.Type.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.IndexExpr:
		switch x := t.X.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			return x.Sel.Name
		}
	case *ast.IndexListExpr:
		switch x := t.X.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			return x.Sel.Name
		}
	}
	return ""
}

// fieldString returns a struct literal field's string value and line,
// resolving constants (`const webFetchToolName = "web_fetch"`).
func fieldString(ix *goIndex, p *goPkg, lit *ast.CompositeLit, key string) (string, int, bool) {
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		id, ok := kv.Key.(*ast.Ident)
		if !ok || id.Name != key {
			continue
		}
		if s, ok := ix.resolveString(p, kv.Value); ok {
			return s, p.Fset.Position(kv.Value.Pos()).Line, true
		}
	}
	return "", 0, false
}

// receiverName returns the last identifier of a receiver expression
// (`s.ctx` → "ctx", `ctx` → "ctx").
func receiverName(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return v.Sel.Name
	case *ast.CallExpr:
		return receiverName(v.Fun)
	}
	return ""
}

// isServiceKeyExpr reports whether e looks like a service key
// (`cordis.NewServiceKey[...]("x")` or an ident/selector constant).
func isServiceKeyExpr(e ast.Expr) bool {
	switch e.(type) {
	case *ast.Ident, *ast.SelectorExpr, *ast.CallExpr, *ast.IndexExpr:
		return true
	}
	return false
}

func isSchemaPkg(name string) bool {
	switch name {
	case "schemastery", "schema", "s", "z":
		return true
	}
	return false
}

// isServiceName accepts the service-key shape DSH uses: a camelCase/ident-like
// token with no spaces or slashes (`webServer`, `connection.authentication`).
func isServiceName(s string) bool {
	if s == "" || len(s) > 80 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// scanGoConfig reads the top-level configuration field names of a package.
//
// The DSH side is `export const Config = <schema>.object({ … })`, so only the
// fields of the outermost object are compared: nested objects belong to the
// sub-schema and DSH does not list their keys at the top either. Go declares the
// same schema with `schemastery.Object(schemastery.Field("x", …), …)`; when a
// package only has a `Config` struct (no schemastery Field calls) the exported
// struct's json tags are used instead, since those are the wire/key names.
func scanGoConfig(ix *goIndex, p *goPkg, caps *goCaps) {
	found := false
	for _, file := range p.Files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if name.Name != "Config" && name.Name != "ConfigSchema" {
						continue
					}
					if i >= len(vs.Values) {
						continue
					}
					keys, composed := topLevelFields(vs.Values[i])
					if composed {
						caps.unresolved("config", relToRepo(p.filePath(file))+":"+itoa(p.lineOf(vs)),
							"配置 schema 由变量/字段表拼装，顶层字段无法静态列出")
					}
					if len(keys) == 0 {
						continue
					}
					found = true
					for _, k := range keys {
						caps.add(caps.Config, k.name, relToRepo(p.filePath(file)), k.line)
					}
				}
			}
		}
	}
	if found {
		return
	}
	// Fallback: an exported Config struct's json tags.
	for _, file := range p.Files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name.Name != "Config" {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				for _, f := range st.Fields.List {
					for _, n := range f.Names {
						if !n.IsExported() || f.Tag == nil {
							continue
						}
						tag := strings.Trim(f.Tag.Value, "`")
						idx := strings.Index(tag, `json:"`)
						if idx < 0 {
							continue
						}
						rest := tag[idx+len(`json:"`):]
						if cut := strings.Index(rest, `"`); cut > 0 {
							key := strings.Split(rest[:cut], ",")[0]
							if key != "" && key != "-" {
								caps.add(caps.Config, key, relToRepo(p.filePath(file)), p.lineOf(f))
							}
						}
					}
				}
			}
		}
	}
}

type fieldName struct {
	name string
	line int
}

// topLevelFields extracts the field names of the schema value expression: the
// direct `Field("x", …)` arguments of the outermost `Object(…)`, or the direct
// keys of a `map[string]any{}` literal.
// topLevelFields returns the field names of a schema value expression and
// whether the expression is composed from something this scanner cannot read
// (a helper call, a spread field table, a variable).
func topLevelFields(e ast.Expr) ([]fieldName, bool) {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return nil, true
	}
	composed := false
	// Unwrap `T(x)` wrappers and `.Default(…)`-style chains by taking the
	// outermost call; the schema root is the Object call.
	if lit, ok := call.Fun.(*ast.FuncLit); ok {
		_ = lit
	}
	var out []fieldName
	for _, arg := range call.Args {
		inner, ok := arg.(*ast.CallExpr)
		if !ok {
			continue
		}
		base := inner.Fun
		for {
			if idx, ok := base.(*ast.IndexExpr); ok {
				base = idx.X
				continue
			}
			break
		}
		sel, ok := base.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Field" || len(inner.Args) == 0 {
			composed = true
			continue
		}
		if lit, ok := inner.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				out = append(out, fieldName{name: s, line: lineNum(inner)})
			} else {
				composed = true
			}
		} else {
			composed = true
		}
	}
	// Some packages pass a map literal of fields instead.
	if len(out) == 0 {
		foundMap := false
		for _, arg := range call.Args {
			if lit, ok := arg.(*ast.CompositeLit); ok {
				foundMap = true
				out = append(out, topLevelMapKeys(lit)...)
			}
		}
		if !foundMap {
			composed = true
		}
	}
	return out, composed
}

func topLevelMapKeys(lit *ast.CompositeLit) []fieldName {
	var out []fieldName
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if lit, ok := kv.Key.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				out = append(out, fieldName{name: s, line: lineNum(kv)})
			}
		}
	}
	return out
}

// lineNum is filled in by the caller through the AST position when needed;
// 0 means "unknown line" (the report then cites the file only).
func lineNum(n ast.Node) int { return 0 }

// looksLikeContextExpr reports whether e is a Cordis context expression
// (`ctx`, `p.ctx`, `h.root`, a field named …Ctx).
func looksLikeContextExpr(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.Ident:
		name := strings.ToLower(v.Name)
		return strings.Contains(name, "ctx") || name == "root"
	case *ast.SelectorExpr:
		name := strings.ToLower(v.Sel.Name)
		return strings.Contains(name, "ctx") || name == "root" || name == "ctx"
	}
	return false
}

// scanGoDeclaredKeys records the capability names a package *declares* rather
// than registers:
//
//   - service keys: `const ServiceName = "fs"` / `var Key = NewServiceKey[X](…)`
//     (DSH declares the same key in `interface Context { fs: FileSystem }`);
//   - event names: `const EventX = "ns/event"` constants, which is how Go spells
//     what DSH writes as a string literal at every call site.
//
// Without this side, a package that owns a service or an event would look like
// it has nothing because the provider/consumer lives in another package.
func scanGoDeclaredKeys(ix *goIndex, p *goPkg, caps *goCaps) {
	for _, file := range p.Files {
		fileRel := relToRepo(p.filePath(file))
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != len(vs.Values) {
					continue
				}
				for i, name := range vs.Names {
					val, ok := ix.resolveString(p, vs.Values[i])
					if !ok {
						continue
					}
					switch {
					case name.Name == "ServiceName" || strings.HasSuffix(name.Name, "ServiceName"):
						if isServiceName(val) {
							caps.add(caps.Services, val, fileRel, p.lineOf(vs))
						}
					case name.Name == "Key" || strings.HasSuffix(name.Name, "Key"):
						// `var Key = cordis.NewServiceKey[*T](ServiceName)` carries
						// the service name; other *Key constants (cache keys,
						// storage keys) are filtered by the value shape.
						if isServiceKeyValue(vs.Values[i]) && isServiceName(val) {
							caps.add(caps.Services, val, fileRel, p.lineOf(vs))
						}
					case (strings.HasPrefix(name.Name, "Event") || strings.HasPrefix(name.Name, "Ev")) && strings.Contains(val, "/"):
						caps.add(caps.Events, val, fileRel, p.lineOf(vs))
					}
				}
			}
		}
	}
}

// isServiceKeyValue reports whether e is a `NewServiceKey(...)` call, i.e. the
// value denotes a Cordis service key rather than an arbitrary map key.
func isServiceKeyValue(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		return strings.Contains(fn.Sel.Name, "ServiceKey")
	case *ast.IndexExpr:
		if sel, ok := fn.X.(*ast.SelectorExpr); ok {
			return strings.Contains(sel.Sel.Name, "ServiceKey")
		}
	case *ast.IndexListExpr:
		if sel, ok := fn.X.(*ast.SelectorExpr); ok {
			return strings.Contains(sel.Sel.Name, "ServiceKey")
		}
	}
	return false
}
