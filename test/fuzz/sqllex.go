// Package fuzz 是 Go 原生模糊测试（规格第 17.4 节：夜间每个目标 10 分钟）：
//
//   - FuzzCELToSQL：CEL → SQL 翻译（internal/expr/sqlgen，第 8.6 节）的三种位置；
//   - FuzzDSLParse：DSL 解析、校验、稳定 ID 分配与组名改写（internal/schema/dsl，第 5 章）；
//   - FuzzQueryFilter：查询编译器的 filter / sort / fields 输入（internal/data/query，第 7.2 节）；
//   - FuzzMCPRequest：MCP Streamable HTTP 请求解析（internal/mcpserver，第 10.10 节）。
//
// 运行单个目标：go test -tags ne -run '^$' -fuzz '^FuzzCELToSQL$' -fuzztime 10m ./test/fuzz
// 全部目标依次运行：test/fuzz/run.sh [每个目标的时长，默认 10m]。
// 不带 -fuzz 时 go test 只执行种子语料（普通测试的一部分）。
package fuzz

import (
	"fmt"
	"strconv"
)

// checkSQLLexical 对生成的 SQL 片段做词法检查：字符串字面量（'…'、E'…'）与带引号标识符（"…"）必须结束，
// 字面量之外不得出现分号、注释与 NUL，括号必须配对，$n 参数编号必须为正整数。返回最大的参数编号。
// 生成器的输出只要违反其中任一条，就说明调用方输入可能影响了 SQL 结构（第 16 章）。
func checkSQLLexical(sql string) (maxParam int, err error) {
	depth := 0
	n := len(sql)
	isIdent := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
	}
	for i := 0; i < n; i++ {
		c := sql[i]
		switch {
		case c == 0:
			return 0, fmt.Errorf("位置 %d 出现 NUL", i)
		case (c == 'E' || c == 'e') && i+1 < n && sql[i+1] == '\'' && (i == 0 || !isIdent(sql[i-1])):
			j, err := skipQuoted(sql, i+2, '\'', true)
			if err != nil {
				return 0, err
			}
			i = j
		case c == '\'':
			j, err := skipQuoted(sql, i+1, '\'', false)
			if err != nil {
				return 0, err
			}
			i = j
		case c == '"':
			j, err := skipQuoted(sql, i+1, '"', false)
			if err != nil {
				return 0, err
			}
			i = j
		case c == ';':
			return 0, fmt.Errorf("位置 %d 出现字面量之外的分号", i)
		case c == '-' && i+1 < n && sql[i+1] == '-', c == '/' && i+1 < n && sql[i+1] == '*':
			return 0, fmt.Errorf("位置 %d 出现注释", i)
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth < 0 {
				return 0, fmt.Errorf("位置 %d 括号不配对", i)
			}
		case c == '$':
			j := i + 1
			for j < n && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			v, err := strconv.Atoi(sql[i+1 : j])
			if err != nil || v <= 0 || v > 65535 {
				return 0, fmt.Errorf("位置 %d 参数编号不合法：%q", i, sql[i:j])
			}
			maxParam = max(maxParam, v)
			i = j - 1
		}
	}
	if depth != 0 {
		return 0, fmt.Errorf("括号不配对（差 %d）", depth)
	}
	return maxParam, nil
}

// skipQuoted 从 start 起跳过一个以 q 结束的引用（两个 q 表示一个 q；escape 为 true 时反斜杠转义下一个字符），
// 返回结束引号的位置。
func skipQuoted(s string, start int, q byte, escape bool) (int, error) {
	for i := start; i < len(s); i++ {
		switch {
		case s[i] == 0:
			return 0, fmt.Errorf("位置 %d 出现 NUL", i)
		case escape && s[i] == '\\':
			i++
		case s[i] == q:
			if i+1 < len(s) && s[i+1] == q {
				i++
				continue
			}
			return i, nil
		}
	}
	return 0, fmt.Errorf("位置 %d 起的引用未结束", start-1)
}

// checkPlaceholders 检查 SQL 中的 $n 恰好覆盖 $(offset+1)…$(offset+nargs)：不引用范围外的参数，也不遗漏任何参数。
func checkPlaceholders(sql string, offset, nargs int) error {
	used := map[int]bool{}
	for i := 0; i < len(sql); i++ {
		switch sql[i] {
		case '\'', '"':
			escape := sql[i] == '\'' && i > 0 && (sql[i-1] == 'E' || sql[i-1] == 'e')
			j, err := skipQuoted(sql, i+1, sql[i], escape)
			if err != nil {
				return err
			}
			i = j
		case '$':
			j := i + 1
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			v, err := strconv.Atoi(sql[i+1 : j])
			if err != nil {
				return fmt.Errorf("参数编号不合法：%q", sql[i:j])
			}
			if v <= offset || v > offset+nargs {
				return fmt.Errorf("引用了范围 [%d, %d] 之外的参数 $%d", offset+1, offset+nargs, v)
			}
			used[v] = true
			i = j - 1
		}
	}
	for v := offset + 1; v <= offset+nargs; v++ {
		if !used[v] {
			return fmt.Errorf("参数 $%d 没有被引用", v)
		}
	}
	return nil
}
