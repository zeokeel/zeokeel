package oauth

import (
	_ "embed"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

//go:embed queries.sql
var queriesSQL string

// queries 是 queries.sql 中按名称切分的语句（保留段内注释与末尾分号）。
var queries = sqlfile.Parse(queriesSQL)

// q 返回命名查询；名称不存在属于编程错误。
func q(name string) string {
	s, ok := queries[name]
	if !ok {
		panic(fmt.Sprintf("oauth: 未定义的查询 %s", name))
	}
	return s
}
