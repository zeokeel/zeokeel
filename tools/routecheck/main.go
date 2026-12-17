// Command routecheck 检查后端只注册规格第 10.12 节白名单中的 HTTP 路由（第 17.4 节检查阶段）。
// 用法：go run ./tools/routecheck [-root 仓库根目录]。
//
// 扫描 cmd/ 与 internal/ 下非测试 Go 文件中 Handle / HandleFunc 调用的字符串字面量模式
// （net/http.ServeMux 的 "[方法 ][主机]/路径" 语法）。挂载点（以 / 结尾、且是白名单条目前缀的模式，
// 如 "/api/" 交给 httpapi 的子路由）允许注册，子路由本身同样被扫描检查。
package main

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/tools/internal/specmd"
)

// ParseWhitelist 从第 10 章读取第 10.12 节第一张表（路由白名单）。
func ParseWhitelist(md string) ([]string, error) {
	var out []string
	in, row, done := false, 0, false
	for _, line := range strings.Split(md, "\n") {
		if m := specmd.HeadingRE.FindStringSubmatch(line); m != nil {
			in = m[1] == "10.12"
			continue
		}
		if !in || done {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			if row > 0 {
				done = true // 只读第一张表
			}
			continue
		}
		row++
		if row <= 2 {
			continue
		}
		cell := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")[0]
		if i := strings.Index(cell, "（"); i >= 0 {
			cell = cell[:i]
		}
		for _, m := range specmd.TickRE.FindAllStringSubmatch(cell, -1) {
			if strings.HasPrefix(m[1], "/") {
				out = append(out, m[1])
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("未找到第 10.12 节的路由白名单表")
	}
	return out, nil
}

// Allowed 判断 ServeMux 模式是否在白名单内。
func Allowed(pattern string, whitelist []string) error {
	p := pattern
	if i := strings.IndexByte(p, ' '); i >= 0 {
		p = strings.TrimSpace(p[i+1:])
	}
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("路由 %q 带主机名或不是路径，不在第 10.12 节白名单中", pattern)
	}
	p = strings.TrimSuffix(p, "{$}")
	for _, w := range whitelist {
		if prefix, ok := strings.CutSuffix(w, "*"); ok {
			if strings.HasPrefix(p, prefix) {
				return nil
			}
			continue
		}
		if p == w {
			return nil
		}
	}
	if strings.HasSuffix(p, "/") && p != "/" && !strings.Contains(p, "{") {
		for _, w := range whitelist {
			if strings.HasPrefix(w, p) {
				return nil // 挂载点
			}
		}
	}
	return fmt.Errorf("路由 %q 不在第 10.12 节白名单中", pattern)
}

// Route 是源码中注册的一个路由。
type Route struct {
	Pattern string
	Pos     string // 相对路径:行号
}

// Scan 扫描 root 下各目录中非测试 Go 文件的路由注册。
func Scan(root string, dirs ...string) ([]Route, error) {
	var out []Route
	fset := token.NewFileSet()
	for _, d := range dirs {
		err := filepath.WalkDir(filepath.Join(root, d), func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if e.IsDir() {
				if n := e.Name(); n == "node_modules" || n == "testdata" || (strings.HasPrefix(n, ".") && path != filepath.Join(root, d)) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return fmt.Errorf("解析 %s: %w", path, err)
			}
			rel, _ := filepath.Rel(root, path)
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 2 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
					return true
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil || !strings.Contains(s, "/") {
					return true
				}
				out = append(out, Route{Pattern: s, Pos: fmt.Sprintf("%s:%d", filepath.ToSlash(rel), fset.Position(lit.Pos()).Line)})
				return true
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	return out, nil
}

// Run 返回违规描述与扫描到的路由数。
func Run(root string) ([]string, int, error) {
	md, err := os.ReadFile(filepath.Join(root, "docs", "spec", "10-capabilities-mcp.md"))
	if err != nil {
		return nil, 0, fmt.Errorf("读取第 10 章: %w", err)
	}
	wl, err := ParseWhitelist(string(md))
	if err != nil {
		return nil, 0, err
	}
	rs, err := Scan(root, "cmd", "internal")
	if err != nil {
		return nil, 0, err
	}
	var out []string
	for _, r := range rs {
		if err := Allowed(r.Pattern, wl); err != nil {
			out = append(out, fmt.Sprintf("%s: %v", r.Pos, err))
		}
	}
	return out, len(rs), nil
}

func main() {
	root := flag.String("root", ".", "仓库根目录")
	flag.Parse()
	v, n, err := Run(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "routecheck:", err)
		os.Exit(2)
	}
	for _, s := range v {
		fmt.Println(s)
	}
	if len(v) > 0 {
		fmt.Println("routecheck: 新增路由必须先修改规格第 10.12 节并通过评审")
		os.Exit(1)
	}
	fmt.Printf("routecheck: %d 个路由均在第 10.12 节白名单中\n", n)
}
