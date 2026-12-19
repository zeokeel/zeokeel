package main

// 源码守卫（第 17 章质量门禁，ADR-474）：在依赖方向之外，按 AST 检查运行时健壮性基线规则：
//   a. 禁止 http.DefaultClient 与 http.Get / Post / PostForm / Head；自建 http.Client 必须设 Timeout（白名单除外）；
//   b. 每个 http.Server 字面量必须设 ReadHeaderTimeout 与 IdleTimeout；
//   c. 包级 sync.Map / map 变量必须带 "// bounded:" 注释说明淘汰方式（只读常量表写明只读）；
//   d. run.Go 的 onErr 不得为 nil（后台 goroutine 的错误与 panic 不能被吞掉）。
// 扫描 internal/ 与 cmd/ 下的非测试 .go 文件（跳过 testdata）。

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const runPkg = "github.com/zeokeel/zeokeel/internal/run"

// httpClientAllow 是允许自建不设 Timeout 的 http.Client 的文件或目录（平台出站实现：超时由传输层 / 调用方的 ctx 控制）。
var httpClientAllow = []string{ // bounded: 只读常量表，初始化后不再写入
	"internal/outbound/",                   // 平台唯一出站客户端（按请求设置超时）
	"internal/platform/agent_web_fetch.go", // web_fetch：按次超时与大小上限
	"internal/federation/mcpclient.go",     // MCP 客户端：流式连接，按调用设 ctx 超时
	"internal/auth/oidc.go",                // Transport 委托 outbound.Client.Do
}

var httpGlobalFuncs = map[string]bool{"Get": true, "Post": true, "PostForm": true, "Head": true} // bounded: 只读常量表

// CheckGuards 返回一个文件的守卫违规（path 为相对仓库根目录的斜杠路径）。
func CheckGuards(fset *token.FileSet, path string, f *ast.File) []string {
	imports := map[string]string{} // 导入路径 → 本地名
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		name := p[strings.LastIndex(p, "/")+1:]
		if im.Name != nil {
			name = im.Name.Name
		}
		imports[p] = name
	}
	var out []string
	report := func(pos token.Pos, format string, args ...any) {
		out = append(out, fmt.Sprintf("%s:%d: %s", path, fset.Position(pos).Line, fmt.Sprintf(format, args...)))
	}
	isSel := func(e ast.Expr, pkg, name string) bool {
		local, ok := imports[pkg]
		if !ok {
			return false
		}
		s, ok := e.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		id, ok := s.X.(*ast.Ident)
		return ok && id.Name == local && id.Obj == nil && s.Sel.Name == name
	}
	allowClient := false
	for _, a := range httpClientAllow {
		if path == a || (strings.HasSuffix(a, "/") && strings.HasPrefix(path, a)) {
			allowClient = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if isSel(n, "net/http", "DefaultClient") {
				report(n.Pos(), "禁止使用 http.DefaultClient（没有超时）；出站请求用 internal/outbound")
			}
			for fn := range httpGlobalFuncs {
				if isSel(n, "net/http", fn) {
					report(n.Pos(), "禁止使用 http.%s（使用 http.DefaultClient，没有超时）；出站请求用 internal/outbound", fn)
				}
			}
		case *ast.CompositeLit:
			switch {
			case isSel(n.Type, "net/http", "Client") && !allowClient && !hasKey(n, "Timeout"):
				report(n.Pos(), "自建 http.Client 必须设 Timeout（或使用 internal/outbound）")
			case isSel(n.Type, "net/http", "Server"):
				for _, k := range []string{"ReadHeaderTimeout", "IdleTimeout"} {
					if !hasKey(n, k) {
						report(n.Pos(), "http.Server 必须设 %s", k)
					}
				}
			}
		case *ast.CallExpr:
			if isSel(n.Fun, runPkg, "Go") && len(n.Args) == 4 {
				if id, ok := n.Args[3].(*ast.Ident); ok && id.Name == "nil" {
					report(n.Pos(), "run.Go 的 onErr 不得为 nil（后台 goroutine 的错误与 panic 会被吞掉）")
				}
			}
		}
		return true
	})
	isMapType := func(e ast.Expr) bool {
		if s, ok := e.(*ast.StarExpr); ok {
			e = s.X
		}
		_, isMap := e.(*ast.MapType)
		return isMap || isSel(e, "sync", "Map")
	}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.VAR {
			continue
		}
		for _, s := range g.Specs {
			vs := s.(*ast.ValueSpec)
			isMap := vs.Type != nil && isMapType(vs.Type)
			for _, v := range vs.Values {
				switch v := v.(type) {
				case *ast.CompositeLit:
					isMap = isMap || (v.Type != nil && isMapType(v.Type))
				case *ast.UnaryExpr:
					if c, ok := v.X.(*ast.CompositeLit); ok && c.Type != nil && isMapType(c.Type) {
						isMap = true
					}
				case *ast.CallExpr:
					if id, ok := v.Fun.(*ast.Ident); ok && (id.Name == "make" || id.Name == "new") && len(v.Args) > 0 && isMapType(v.Args[0]) {
						isMap = true
					}
				}
			}
			if isMap && !mentionsBounded(g.Doc, vs.Doc, vs.Comment) {
				report(vs.Pos(), "包级 map / sync.Map 变量 %s 必须带 \"// bounded:\" 注释说明淘汰方式（只读常量表写明只读）", vs.Names[0].Name)
			}
		}
	}
	return out
}

func hasKey(c *ast.CompositeLit, key string) bool {
	for _, e := range c.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == key {
				return true
			}
		}
	}
	return false
}

func mentionsBounded(groups ...*ast.CommentGroup) bool {
	for _, g := range groups {
		if g == nil {
			continue
		}
		for _, c := range g.List {
			if strings.Contains(c.Text, "bounded:") {
				return true
			}
		}
	}
	return false
}

// scanGuards 扫描 root 下 internal/ 与 cmd/ 的非测试 .go 文件。
func scanGuards(root string) ([]string, int, error) {
	var out []string
	n := 0
	fset := token.NewFileSet()
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return fmt.Errorf("解析 %s: %w", p, err)
			}
			rel, _ := filepath.Rel(root, p)
			n++
			out = append(out, CheckGuards(fset, filepath.ToSlash(rel), f)...)
			return nil
		})
		if err != nil {
			return nil, n, err
		}
	}
	sort.Strings(out)
	return out, n, nil
}
