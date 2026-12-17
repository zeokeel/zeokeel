package workflow

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// sqlKeywordRe 匹配 Go 字符串字面量中的 SQL 关键字（大写）。
var sqlKeywordRe = regexp.MustCompile(`\b(SELECT|INSERT INTO|UPDATE|DELETE FROM|WHERE|JOIN|ON CONFLICT|SAVEPOINT|ROLLBACK TO|RELEASE SAVEPOINT)\b`)

// 第 2.6 节：平台库 SQL 放在包内 .sql 文件中（embed 加载），Go 代码中不得出现 SQL 字面量或拼接 SQL。
func TestNoSQLInGoSources(t *testing.T) {
	var bad []string
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if ok && lit.Kind == token.STRING && sqlKeywordRe.MatchString(lit.Value) {
				bad = append(bad, fset.Position(lit.Pos()).String())
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Fatalf("Go 源码中有 %d 处 SQL 字面量，应移到 .sql 文件：\n%s", len(bad), strings.Join(bad, "\n"))
	}
}
