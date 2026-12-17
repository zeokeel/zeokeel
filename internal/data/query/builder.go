package query

import (
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// builder 累积绑定参数。所有值都是参数；标识符只来自模型并加引号（第 7.3 节第 3 步）。
type builder struct {
	args  []any
	alias int
}

// param 追加一个参数并返回其占位符。
func (b *builder) param(v any) string {
	b.args = append(b.args, v)
	return "$" + strconv.Itoa(len(b.args))
}

// newAlias 返回新的表别名 x1、x2……
func (b *builder) newAlias() string {
	b.alias++
	return "x" + strconv.Itoa(b.alias)
}

// frag 把参数从 $1 起编号的片段并入当前参数序列：重新编号占位符（跳过字符串字面量与带引号的标识符）。
// 空片段表示 true。
func (b *builder) frag(f sqlgen.Fragment) string {
	if strings.TrimSpace(f.SQL) == "" {
		return "true"
	}
	off := len(b.args)
	b.args = append(b.args, f.Args...)
	return rebase(f.SQL, off)
}

// rebase 把 SQL 中的 $n 改为 $(n+off)。
func rebase(sql string, off int) string {
	if off == 0 {
		return sql
	}
	var sb strings.Builder
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		switch c {
		case '\'', '"':
			j := i + 1
			for j < len(sql) {
				if sql[j] == c {
					if j+1 < len(sql) && sql[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			sb.WriteString(sql[i:min(j+1, len(sql))])
			i = j
		case '$':
			j := i + 1
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			if j == i+1 {
				sb.WriteByte(c)
				continue
			}
			n, _ := strconv.Atoi(sql[i+1 : j])
			sb.WriteString("$" + strconv.Itoa(n+off))
			i = j - 1
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// ident 引用一个标识符。
func ident(parts ...string) string { return pgx.Identifier(parts).Sanitize() }

// col 返回带表别名的列引用。
func col(alias, name string) string { return alias + "." + ident(name) }
