package platform

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"testing"
)

// 待办、通知偏好与全局搜索范围的平台文件不内联 SQL（CLAUDE.md 约定：放在同名 .sql 文件中以 embed 加载）。
func TestTodoNotifySQLEmbedded(t *testing.T) {
	sqlWord := regexp.MustCompile(`\b(SELECT|INSERT INTO|UPDATE|DELETE FROM)\b`)
	for _, file := range []string{"todos.go", "notifyprefs.go", "searchapps.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if x, ok := n.(*ast.BasicLit); ok && x.Kind == token.STRING && sqlWord.MatchString(x.Value) {
				t.Errorf("%s 中有内联 SQL：%.60s", file, x.Value)
			}
			return true
		})
	}
	for _, m := range []map[string]string{todoSQL, notifyPrefSQL, searchAppsSQL} {
		if len(m) == 0 {
			t.Error("SQL 文件没有命名语句")
		}
	}
}
