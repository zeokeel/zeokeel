package workflow

import (
	_ "embed"
	"strings"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

//go:embed queries.sql
var queriesSQL string

var wq = sqlfile.Parse(queriesSQL)

// sqlq 返回 queries.sql 中的命名语句，{{sys}} 替换为应用的系统 schema（第 2.6 节：平台库 SQL 放在 .sql 文件中）。
func sqlq(name string, n store.AppNames) string {
	return strings.ReplaceAll(wq.Q(name), "{{sys}}", n.SysSchema)
}

// pq 返回不涉及应用 schema 的命名语句（platform.*）。
func pq(name string) string { return wq.Q(name) }
