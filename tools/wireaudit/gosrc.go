// Go side of the audit: the `gateway.Unary(...)` / `gateway.Stream(...)`
// registrations in packages/** (docs/PORTING.md §5).
//
// The scan is deliberately static: no build, no type checker. A registration
// contributes
//
//   - namespace and method, from the two leading string arguments (a package
//     constant such as `ServiceName` is resolved by hand);
//   - parameters, from the handler's argument struct: every exported field that
//     carries a `remote:"..."` tag, in declaration order, which is the order
//     gateway.bindArgs turns into wire parameters;
//   - the result shape, from the handler's result type (unary) or the item type
//     yielded by a stream handler, resolved through struct field `json` tags.
//
// Anything the scan cannot resolve becomes a note on the method instead of
// being dropped, and the report lists every such note.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type goParam struct {
	Name     string
	Wire     string
	Lookup   string
	Optional bool
}

type goMethod struct {
	Endpoint    string
	Namespace   string
	Method      string
	Service     string
	Mode        string
	Dir         string
	PackageName string
	Params      []goParam
	Result      *shape
	File        string
	Line        int
	Notes       []string
}

type goTypeDecl struct {
	name string
	spec *ast.TypeSpec
	file *goFile
	line int
	pos  token.Pos
}

type goConstDecl struct {
	name  string
	expr  ast.Expr
	file  *goFile
	value string // resolved string, when the const is a string literal
	ok    bool
}

type goFile struct {
	rel     string
	dir     string
	file    *ast.File
	imports map[string]string // local name -> import path
	pkg     *goPkg
	// localTypes indexes every type declaration visible from this file,
	// including the ones declared inside function bodies (Go registration code
	// routinely declares its argument struct right above the call).
	localTypes map[string][]*goTypeDecl
}

type goPkg struct {
	dir     string
	name    string
	files   []*goFile
	types   map[string]*goTypeDecl
	consts  map[string]*goConstDecl
	scanner *goScanner
}

type goScanner struct {
	repoRoot string
	module   string
	fset     *token.FileSet
	pkgs     map[string]*goPkg // by repo-relative dir
	lookups  map[string]string // lookup key -> wire field
	lookupAt map[string]string // lookup key -> evidence "file:line"
	// marshalers holds the declarations whose JSON shape is produced by a
	// custom MarshalJSON, so their struct tags say nothing about the wire.
	marshalers map[string]bool
	methods    []*goMethod
	problems   []dshProblem
	// curPos is the position of the registration being resolved, used to pick
	// the nearest preceding local type declaration.
	curPos token.Pos
}

func newGoScanner(repoRoot string) (*goScanner, error) {
	module, err := readModulePath(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		return nil, err
	}
	return &goScanner{
		repoRoot:   repoRoot,
		module:     module,
		fset:       token.NewFileSet(),
		pkgs:       map[string]*goPkg{},
		lookups:    map[string]string{},
		lookupAt:   map[string]string{},
		marshalers: map[string]bool{},
	}, nil
}

func readModulePath(goMod string) (string, error) {
	data, err := os.ReadFile(goMod)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "module "); ok {
			return strings.TrimSpace(rest), nil
		}
	}
	return "", fmt.Errorf("%s has no module line", goMod)
}

// packageNames maps every mirrored DSH package name declared by a Go
// PackageName constant to the directory that implements it.
func (s *goScanner) packageNames() map[string]string {
	out := map[string]string{}
	for dir, pkg := range s.pkgs {
		if cd := pkg.consts["PackageName"]; cd != nil && cd.ok {
			out[cd.value] = dir
		}
	}
	return out
}

// scanGo parses packages/** and returns the Remote registrations it found.
func scanGo(repoRoot string) ([]*goMethod, []dshProblem, map[string]string, error) {
	s, err := newGoScanner(repoRoot)
	if err != nil {
		return nil, nil, nil, err
	}
	methods, problems, err := s.run()
	if err != nil {
		return nil, nil, nil, err
	}
	return methods, problems, s.packageNames(), nil
}

func (s *goScanner) run() ([]*goMethod, []dshProblem, error) {
	if err := s.parsePackages(); err != nil {
		return nil, nil, err
	}
	s.collectLookups()
	s.collectMarshalers()
	s.collectRegistrations()
	sort.Slice(s.methods, func(i, j int) bool {
		if s.methods[i].Dir != s.methods[j].Dir {
			return s.methods[i].Dir < s.methods[j].Dir
		}
		return s.methods[i].Endpoint < s.methods[j].Endpoint
	})
	return s.methods, s.problems, nil
}

func (s *goScanner) parsePackages() error {
	root := filepath.Join(s.repoRoot, "packages")
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if name == "testdata" || name == "node_modules" || strings.HasPrefix(name, ".") {
			return filepath.SkipDir
		}
		return s.parseDir(p)
	})
}

func (s *goScanner) parseDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(s.repoRoot, dir)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	var parsed []*goFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		fileRel := path.Join(rel, entry.Name())
		file, err := parser.ParseFile(s.fset, filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			s.problems = append(s.problems, dshProblem{File: fileRel, Reason: "go/parser: " + err.Error()})
			continue
		}
		gf := &goFile{rel: fileRel, dir: rel, file: file, imports: map[string]string{}, localTypes: map[string][]*goTypeDecl{}}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			local := path.Base(importPath)
			if spec.Name != nil {
				local = spec.Name.Name
			}
			gf.imports[local] = importPath
		}
		parsed = append(parsed, gf)
	}
	if len(parsed) == 0 {
		return nil
	}
	pkg := &goPkg{
		dir:     rel,
		name:    parsed[0].file.Name.Name,
		files:   parsed,
		types:   map[string]*goTypeDecl{},
		consts:  map[string]*goConstDecl{},
		scanner: s,
	}
	for _, gf := range parsed {
		gf.pkg = pkg
	}
	s.pkgs[rel] = pkg
	for _, gf := range parsed {
		s.indexDecls(pkg, gf)
	}
	for _, gf := range parsed {
		s.indexLocalTypes(gf)
	}
	return nil
}

func (s *goScanner) indexLocalTypes(gf *goFile) {
	ast.Inspect(gf.file, func(n ast.Node) bool {
		sp, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		td := &goTypeDecl{
			name: sp.Name.Name,
			spec: sp,
			file: gf,
			line: s.fset.Position(sp.Pos()).Line,
			pos:  sp.Pos(),
		}
		// Package-level specs were already indexed by indexDecls.
		for _, existing := range gf.localTypes[td.name] {
			if existing.pos == td.pos {
				return true
			}
		}
		gf.localTypes[td.name] = append(gf.localTypes[td.name], td)
		return true
	})
	for name := range gf.localTypes {
		cands := gf.localTypes[name]
		sort.SliceStable(cands, func(i, j int) bool { return cands[i].pos < cands[j].pos })
	}
}

func (s *goScanner) indexDecls(pkg *goPkg, gf *goFile) {
	for _, decl := range gf.file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch sp := spec.(type) {
				case *ast.TypeSpec:
					td := &goTypeDecl{
						name: sp.Name.Name,
						spec: sp,
						file: gf,
						line: s.fset.Position(sp.Pos()).Line,
						pos:  sp.Pos(),
					}
					pkg.types[sp.Name.Name] = td
					gf.localTypes[td.name] = append(gf.localTypes[td.name], td)
				case *ast.ValueSpec:
					for i, name := range sp.Names {
						var expr ast.Expr
						if i < len(sp.Values) {
							expr = sp.Values[i]
						} else if len(sp.Values) == 1 {
							expr = sp.Values[0]
						}
						cd := &goConstDecl{name: name.Name, expr: expr, file: gf}
						if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if v, err := strconv.Unquote(lit.Value); err == nil {
								cd.value, cd.ok = v, true
							}
						}
						pkg.consts[name.Name] = cd
					}
				}
			}
		}
	}
}

// collectLookups resolves `gateway.LookupDefinition{Key: ..., Wire: ...}`
// declarations, which decide the wire name of lookup parameters.
func (s *goScanner) collectLookups() {
	for _, pkg := range s.pkgs {
		for _, gf := range pkg.files {
			ast.Inspect(gf.file, func(n ast.Node) bool {
				lit, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				sel, ok := lit.Type.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "LookupDefinition" {
					return true
				}
				var key, wire string
				for _, elt := range lit.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					name, ok := kv.Key.(*ast.Ident)
					if !ok {
						continue
					}
					value, ok := gf.stringConst(kv.Value)
					if !ok {
						continue
					}
					switch name.Name {
					case "Key":
						key = value
					case "Wire":
						wire = value
					}
				}
				if key != "" && wire != "" {
					s.lookups[key] = wire
					s.lookupAt[key] = fmt.Sprintf("%s:%d", gf.rel, s.fset.Position(lit.Pos()).Line)
				}
				return true
			})
		}
	}
}

// collectMarshalers records every type with a custom MarshalJSON. Those types
// serialize themselves (union variants, ordered session events), so their
// struct tags must not be read as the wire shape.
func (s *goScanner) collectMarshalers() {
	for _, pkg := range s.pkgs {
		for _, gf := range pkg.files {
			for _, decl := range gf.file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv == nil || fn.Name.Name != "MarshalJSON" || len(fn.Recv.List) == 0 {
					continue
				}
				recv := fn.Recv.List[0].Type
				saved := s.curPos
				s.curPos = fn.Pos()
				td, ok := s.resolveType(recv, gf)
				s.curPos = saved
				if ok {
					s.marshalers[declKey(td)] = true
				}
			}
		}
	}
}

func (s *goScanner) collectRegistrations() {
	for _, pkg := range s.pkgs {
		for _, gf := range pkg.files {
			ast.Inspect(gf.file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				mode, ok := s.gatewayConstructor(gf, call)
				if !ok {
					return true
				}
				if m := s.extractMethod(gf, call, mode); m != nil {
					s.methods = append(s.methods, m)
				}
				return true
			})
		}
	}
}

// gatewayConstructor reports whether call is `gateway.Unary(...)` or
// `gateway.Stream(...)` and which mode it is.
func (s *goScanner) gatewayConstructor(gf *goFile, call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	if !strings.HasSuffix(gf.imports[ident.Name], "/packages/api/gateway") && gf.imports[ident.Name] != s.module+"/packages/api/gateway" {
		return "", false
	}
	switch sel.Sel.Name {
	case "Unary":
		return "unary", true
	case "Stream":
		return "stream", true
	}
	return "", false
}

func (s *goScanner) extractMethod(gf *goFile, call *ast.CallExpr, mode string) *goMethod {
	saved := s.curPos
	s.curPos = call.Pos()
	defer func() { s.curPos = saved }()
	packageName := ""
	if cd := gf.pkg.consts["PackageName"]; cd != nil {
		packageName = cd.value
	}
	m := &goMethod{
		Mode:        mode,
		Dir:         gf.dir,
		PackageName: packageName,
		File:        gf.rel,
		Line:        s.fset.Position(call.Pos()).Line,
	}
	args := call.Args
	var typeArgs []ast.Expr
	switch fun := call.Fun.(type) {
	case *ast.IndexExpr:
		typeArgs = []ast.Expr{fun.Index}
	case *ast.IndexListExpr:
		typeArgs = fun.Indices
	}

	if len(args) < 3 {
		m.Notes = append(m.Notes, fmt.Sprintf("%s 调用的参数不足 3 个", call.Fun.(*ast.SelectorExpr).Sel.Name))
		m.Result = &shape{Kind: shapeUnknown, Note: "无法解析"}
		return m
	}
	if ns, ok := gf.stringConst(args[0]); ok {
		m.Namespace = ns
	} else if svc := s.optionService(gf, args[3:]); svc != "" {
		m.Namespace = svc
		m.Notes = append(m.Notes, "namespace 取自 WithService（第一个参数不是可解析的字符串常量）")
	} else {
		m.Notes = append(m.Notes, "namespace 无法静态解析")
	}
	if name, ok := gf.stringConst(args[1]); ok {
		m.Method = name
	} else {
		m.Notes = append(m.Notes, "method 无法静态解析")
	}
	if svc := s.optionService(gf, args[3:]); svc != "" {
		m.Service = svc
	}
	if m.Namespace == "" {
		m.Namespace = "?"
	}
	if m.Method == "" {
		m.Method = "?"
	}
	m.Endpoint = m.Namespace + "/" + m.Method

	// Handler signature: argument struct and result type.
	var argType, resultType ast.Expr
	sig := s.handlerSignature(gf, args[2])
	if sig != nil {
		if len(sig.Params.List) >= 2 {
			argType = sig.Params.List[1].Type
		}
		switch mode {
		case "unary":
			if len(sig.Results.List) > 0 {
				resultType = sig.Results.List[0].Type
			}
		case "stream":
			if len(sig.Params.List) >= 3 {
				if fn, ok := sig.Params.List[2].Type.(*ast.FuncType); ok && fn.Params != nil && len(fn.Params.List) > 0 {
					resultType = fn.Params.List[0].Type
				}
			}
		}
	} else {
		m.Notes = append(m.Notes, "handler 不是函数字面量或同包函数，无法取得签名")
	}
	if len(typeArgs) >= 1 {
		if argType == nil {
			argType = typeArgs[0]
		}
	}
	if len(typeArgs) >= 2 {
		resultType = typeArgs[1]
	}

	// Parameters: exported fields carrying a `remote` tag, in order.
	if argType == nil {
		m.Notes = append(m.Notes, "参数结构体无法静态解析")
	} else {
		fields, notes := s.argsFields(argType, gf)
		m.Notes = append(m.Notes, notes...)
		m.Params = fields
	}

	if resultType == nil {
		m.Result = &shape{Kind: shapeUnknown, Note: "结果类型无法静态解析"}
	} else {
		m.Result = s.shapeOf(resultType, gf, map[string]bool{}, 0)
	}
	return m
}

func (s *goScanner) optionService(gf *goFile, opts []ast.Expr) string {
	for _, opt := range opts {
		call, ok := opt.(*ast.CallExpr)
		if !ok {
			continue
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "WithService" || len(call.Args) == 0 {
			continue
		}
		if v, ok := gf.stringConst(call.Args[0]); ok {
			return v
		}
	}
	return ""
}

// handlerSignature returns the signature of the handler argument: a function
// literal, or a function declared in the same package.
func (s *goScanner) handlerSignature(gf *goFile, expr ast.Expr) *ast.FuncType {
	switch e := expr.(type) {
	case *ast.FuncLit:
		return e.Type
	case *ast.Ident:
		for _, file := range gf.pkg.files {
			for _, decl := range file.file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name.Name != e.Name || fn.Type.Params == nil {
					continue
				}
				return fn.Type
			}
		}
	}
	return nil
}

// argsFields reads the `remote:"..."` tags of an argument struct.
func (s *goScanner) argsFields(expr ast.Expr, gf *goFile) ([]goParam, []string) {
	var st *ast.StructType
	typeName := exprString(expr)
	if lit, ok := expr.(*ast.StructType); ok {
		st = lit
	} else {
		td, ok := s.resolveType(expr, gf)
		if !ok {
			return nil, []string{"参数结构体 " + exprString(expr) + " 无法解析"}
		}
		typeName = td.name
		body, ok := td.spec.Type.(*ast.StructType)
		if !ok {
			return nil, []string{"参数类型 " + td.name + " 不是结构体"}
		}
		st = body
		gf = td.file
	}
	var params []goParam
	var notes []string
	for _, field := range st.Fields.List {
		if field.Tag == nil {
			if len(field.Names) == 0 {
				notes = append(notes, "参数结构体 "+typeName+" 有匿名嵌入字段")
			}
			continue
		}
		tag, err := strconv.Unquote(field.Tag.Value)
		if err != nil {
			continue
		}
		remote, ok := reflectTag(tag, "remote")
		if !ok {
			continue
		}
		if len(field.Names) == 0 {
			notes = append(notes, "参数结构体 "+typeName+" 有带 remote 标签的嵌入字段")
			continue
		}
		for _, name := range field.Names {
			if !ast.IsExported(name.Name) {
				notes = append(notes, fmt.Sprintf("参数结构体 %s 的字段 %s 未导出但带 remote 标签（bindArgs 会跳过）", typeName, name.Name))
				continue
			}
			parts := strings.Split(remote, ",")
			wireName := name.Name
			if parts[0] != "" {
				wireName = parts[0]
			}
			p := goParam{Name: wireName, Wire: wireName}
			for _, option := range parts[1:] {
				switch {
				case option == "optional":
					p.Optional = true
				case option == "lookup":
					p.Lookup = p.Name
				case strings.HasPrefix(option, "lookup="):
					p.Lookup = strings.TrimPrefix(option, "lookup=")
				case strings.HasPrefix(option, "wire="):
					p.Wire = strings.TrimPrefix(option, "wire=")
				}
			}
			if p.Lookup != "" {
				if wire, ok := s.lookups[p.Lookup]; ok {
					p.Wire = wire
				} else {
					notes = append(notes, fmt.Sprintf("lookup %q 没有找到 LookupDefinition，wire 名未知", p.Lookup))
					p.Wire = ""
				}
			}
			params = append(params, p)
		}
	}
	return params, notes
}

// reflectTag extracts one key from a raw struct tag.
func reflectTag(tag, key string) (string, bool) {
	for tag != "" {
		tag = strings.TrimLeft(tag, " ")
		if tag == "" {
			break
		}
		name, rest, ok := strings.Cut(tag, ":")
		if !ok {
			break
		}
		value, rest, ok := cutQuoted(rest)
		if !ok {
			break
		}
		if name == key {
			return value, true
		}
		tag = rest
	}
	return "", false
}

func cutQuoted(s string) (value, rest string, ok bool) {
	if !strings.HasPrefix(s, `"`) {
		return "", s, false
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '"' {
			if v, err := strconv.Unquote(s[:i+1]); err == nil {
				return v, s[i+1:], true
			}
			return "", s[i+1:], false
		}
	}
	return "", s, false
}

// resolveType follows a type expression to its declaration, including named
// aliases, generic instantiations and types declared in an imported package.
func (s *goScanner) resolveType(expr ast.Expr, gf *goFile) (*goTypeDecl, bool) {
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
			continue
		case *ast.StarExpr:
			expr = e.X
			continue
		case *ast.IndexExpr:
			expr = e.X
			continue
		case *ast.IndexListExpr:
			expr = e.X
			continue
		case *ast.Ident:
			td, ok := s.lookupNamed(gf, e.Name)
			if !ok || seen[e.Name] {
				return nil, false
			}
			seen[e.Name] = true
			if td.spec.Assign.IsValid() {
				expr = td.spec.Type
				gf = td.file
				continue
			}
			return td, true
		case *ast.SelectorExpr:
			ident, ok := e.X.(*ast.Ident)
			if !ok {
				return nil, false
			}
			importPath, ok := gf.imports[ident.Name]
			if !ok {
				return nil, false
			}
			dep := s.pkgForImport(importPath)
			if dep == nil {
				return nil, false
			}
			td, ok := dep.types[e.Sel.Name]
			if !ok {
				return nil, false
			}
			if td.spec.Assign.IsValid() {
				expr = td.spec.Type
				gf = td.file
				continue
			}
			return td, true
		}
		return nil, false
	}
	return nil, false
}

// lookupNamed resolves a type name as the compiler would for the file at
// hand: the nearest preceding declaration in this file (which covers structs
// declared inside a function), else the package-level one.
func (s *goScanner) lookupNamed(gf *goFile, name string) (*goTypeDecl, bool) {
	if cands := gf.localTypes[name]; len(cands) > 0 {
		best := cands[0]
		if s.curPos != token.NoPos {
			for _, c := range cands {
				if c.pos <= s.curPos {
					best = c
				}
			}
		}
		return best, true
	}
	td, ok := gf.pkg.types[name]
	return td, ok
}

func (s *goScanner) pkgForImport(importPath string) *goPkg {
	rel, ok := strings.CutPrefix(importPath, s.module+"/")
	if !ok {
		return nil
	}
	return s.pkgs[rel]
}

// shapeOf converts a Go type expression into the wire shape its JSON encoding
// exposes. Unresolvable types become unknown shapes, never silent empties.
func (s *goScanner) shapeOf(expr ast.Expr, gf *goFile, visiting map[string]bool, depth int) *shape {
	if depth > 14 {
		return &shape{Kind: shapeUnknown, Note: "嵌套过深"}
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return s.shapeOf(e.X, gf, visiting, depth)
	case *ast.StarExpr:
		return s.shapeOf(e.X, gf, visiting, depth)
	case *ast.ArrayType:
		if ident, ok := e.Elt.(*ast.Ident); ok && ident.Name == "byte" {
			// []byte marshals as a base64 JSON string.
			return &shape{Kind: shapePrimitive, Prim: "string"}
		}
		return &shape{Kind: shapeArray, Item: s.shapeOf(e.Elt, gf, visiting, depth+1)}
	case *ast.MapType:
		return &shape{Kind: shapeOpaque}
	case *ast.InterfaceType:
		if e.Methods == nil || len(e.Methods.List) == 0 {
			return &shape{Kind: shapeOpaque}
		}
		return &shape{Kind: shapeUnknown, Note: "接口类型"}
	case *ast.StructType:
		return s.structShape(e, gf, visiting, depth)
	case *ast.IndexExpr:
		return s.shapeOf(e.X, gf, visiting, depth)
	case *ast.IndexListExpr:
		return s.shapeOf(e.X, gf, visiting, depth)
	case *ast.Ident:
		switch e.Name {
		case "any":
			return &shape{Kind: shapeOpaque}
		case "interface":
			return &shape{Kind: shapeOpaque}
		case "error":
			return &shape{Kind: shapeUnknown, Note: "error"}
		}
		if prim := primitives[e.Name]; prim != "" {
			return &shape{Kind: shapePrimitive, Prim: prim}
		}
		td, ok := s.lookupNamed(gf, e.Name)
		if !ok {
			return &shape{Kind: shapeUnknown, Note: "类型 " + e.Name}
		}
		if s.marshalers[declKey(td)] {
			return &shape{Kind: shapeUnknown, Note: "自定义 MarshalJSON：" + e.Name}
		}
		key := declKey(td)
		if visiting[key] {
			return &shape{Kind: shapeUnknown, Note: "递归类型 " + e.Name}
		}
		visiting[key] = true
		defer delete(visiting, key)
		return s.shapeOf(td.spec.Type, td.file, visiting, depth+1)
	case *ast.SelectorExpr:
		ident, ok := e.X.(*ast.Ident)
		if !ok {
			return &shape{Kind: shapeUnknown, Note: "类型 " + exprString(expr)}
		}
		if importPath, ok := gf.imports[ident.Name]; ok && strings.HasSuffix(importPath, "/packages/api/gateway") && e.Sel.Name == "Void" {
			return &shape{Kind: shapeVoid}
		}
		importPath, ok := gf.imports[ident.Name]
		if !ok {
			return &shape{Kind: shapeUnknown, Note: "类型 " + exprString(expr)}
		}
		if strings.HasSuffix(importPath, "/encoding/json") {
			switch e.Sel.Name {
			case "RawMessage":
				return &shape{Kind: shapeOpaque}
			case "Number":
				return &shape{Kind: shapePrimitive, Prim: "number"}
			}
		}
		if strings.HasSuffix(importPath, "/time") && e.Sel.Name == "Time" {
			return &shape{Kind: shapePrimitive, Prim: "string"}
		}
		dep := s.pkgForImport(importPath)
		if dep == nil {
			return &shape{Kind: shapeUnknown, Note: "外部类型 " + importPath + "." + e.Sel.Name}
		}
		td, ok := dep.types[e.Sel.Name]
		if !ok {
			return &shape{Kind: shapeUnknown, Note: "类型 " + exprString(expr)}
		}
		if s.marshalers[declKey(td)] {
			return &shape{Kind: shapeUnknown, Note: "自定义 MarshalJSON：" + exprString(expr)}
		}
		key := declKey(td)
		if visiting[key] {
			return &shape{Kind: shapeUnknown, Note: "递归类型 " + exprString(expr)}
		}
		visiting[key] = true
		defer delete(visiting, key)
		return s.shapeOf(td.spec.Type, td.file, visiting, depth+1)
	}
	return &shape{Kind: shapeUnknown, Note: "类型 " + exprString(expr)}
}

func (s *goScanner) structShape(st *ast.StructType, gf *goFile, visiting map[string]bool, depth int) *shape {
	out := &shape{Kind: shapeObject}
	for _, field := range st.Fields.List {
		if len(field.Names) == 0 {
			// Embedded struct: its fields are promoted, so the JSON object
			// carries them at this level.
			inner := s.shapeOf(field.Type, gf, visiting, depth+1)
			if inner.Kind == shapeObject {
				out.Fields = append(out.Fields, inner.Fields...)
			} else {
				out.Fields = append(out.Fields, shapeField{
					Name:     strings.ToLower(exprString(field.Type)),
					Optional: true,
					Shape:    &shape{Kind: shapeUnknown, Note: "嵌入字段"},
				})
			}
			continue
		}
		for _, name := range field.Names {
			if !ast.IsExported(name.Name) {
				continue
			}
			jsonName, omit, skip := jsonTag(field.Tag)
			if skip {
				continue
			}
			if jsonName == "" {
				jsonName = name.Name
			}
			// A pointer without omitempty still marshals as null, so presence
			// depends on omitempty alone.
			out.Fields = append(out.Fields, shapeField{Name: jsonName, Optional: omit, Shape: s.shapeOf(field.Type, gf, visiting, depth+1)})
		}
	}
	return out
}

func jsonTag(tag *ast.BasicLit) (name string, omitempty, skip bool) {
	if tag == nil {
		return "", false, false
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return "", false, false
	}
	value, ok := reflectTag(raw, "json")
	if !ok {
		return "", false, false
	}
	parts := strings.Split(value, ",")
	if parts[0] == "-" {
		return "", false, true
	}
	for _, option := range parts[1:] {
		if option == "omitempty" {
			omitempty = true
		}
	}
	return parts[0], omitempty, false
}

var primitives = map[string]string{
	"string": "string",
	"bool":   "boolean",
	"int":    "number", "int8": "number", "int16": "number", "int32": "number", "int64": "number",
	"uint": "number", "uint8": "number", "uint16": "number", "uint32": "number", "uint64": "number",
	"float32": "number", "float64": "number", "uintptr": "number", "byte": "number", "rune": "number",
}

// stringConst resolves a string-typed expression to its value, following
// package-level constants and concatenations.
// scannerPKG resolves an import path to the parsed package, when it is one of
// the scanned ones.
func (pkg *goPkg) scannerPKG(importPath string, gf *goFile) *goPkg {
	if pkg == nil || pkg.scanner == nil {
		return nil
	}
	return pkg.scanner.pkgForImport(importPath)
}

func (gf *goFile) stringConst(expr ast.Expr) (string, bool) {
	return gf.stringConstDepth(expr, 0)
}

func (gf *goFile) stringConstDepth(expr ast.Expr, depth int) (string, bool) {
	if expr == nil || depth > 8 {
		return "", false
	}
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.ParenExpr:
		return gf.stringConstDepth(e.X, depth+1)
	case *ast.Ident:
		cd, ok := gf.pkg.consts[e.Name]
		if !ok {
			return "", false
		}
		if cd.ok {
			return cd.value, true
		}
		if cd.expr == nil {
			return "", false
		}
		v, ok := cd.file.stringConstDepth(cd.expr, depth+1)
		return v, ok
	case *ast.SelectorExpr:
		// const Foo = otherpkg.Bar, with Bar a string constant there.
		ident, ok := e.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		dep := gf.pkg
		if importPath, ok := gf.imports[ident.Name]; ok {
			dep = gf.pkg.scannerPKG(importPath, gf)
		}
		if dep == nil {
			return "", false
		}
		cd, ok := dep.consts[e.Sel.Name]
		if !ok || cd.expr == nil {
			return "", false
		}
		return cd.file.stringConstDepth(cd.expr, depth+1)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		left, ok := gf.stringConstDepth(e.X, depth+1)
		if !ok {
			return "", false
		}
		right, ok := gf.stringConstDepth(e.Y, depth+1)
		if !ok {
			return "", false
		}
		return left + right, true
	}
	return "", false
}

func exprString(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return exprString(e.X) + "." + e.Sel.Name
	case *ast.StarExpr:
		return "*" + exprString(e.X)
	case *ast.ArrayType:
		return "[]" + exprString(e.Elt)
	case *ast.MapType:
		return "map[" + exprString(e.Key) + "]" + exprString(e.Value)
	case *ast.InterfaceType:
		return "interface{}"
	default:
		return "?"
	}
}

// declKey identifies one type declaration (a name can be reused by function-local
// declarations in the same file).
func declKey(td *goTypeDecl) string {
	return td.file.rel + ":" + fmt.Sprint(td.pos)
}
