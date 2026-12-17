package platform

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"testing"
)

// M3 新增的平台文件不内联 SQL：语句放在同名 .sql 文件中以 embed 加载（CLAUDE.md 约定），且引用的语句名都存在。
func TestM3PlatformSQLEmbedded(t *testing.T) {
	sqlWord := regexp.MustCompile(`\b(SELECT|INSERT INTO|UPDATE|DELETE FROM)\b`)
	accessors := map[string]map[string]string{"positionQ": positionSQL, "handoverQ": handoverSQL, "delegateQ": delegateSQL}
	for _, file := range []string{"positions.go", "handover.go", "delegate.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind == token.STRING && sqlWord.MatchString(x.Value) {
					t.Errorf("%s 中有内联 SQL：%.60s", file, x.Value)
				}
			case *ast.CallExpr:
				id, ok := x.Fun.(*ast.Ident)
				if !ok || len(x.Args) != 1 {
					return true
				}
				m, ok := accessors[id.Name]
				lit, isLit := x.Args[0].(*ast.BasicLit)
				if !ok || !isLit {
					return true
				}
				name, _ := strconv.Unquote(lit.Value)
				if _, ok := m[name]; !ok {
					t.Errorf("%s 引用了不存在的语句 %s(%q)", file, id.Name, name)
				}
			}
			return true
		})
	}
}
