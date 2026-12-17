package fuzz

import (
	"strings"
	"testing"
)

func TestCheckSQLLexical(t *testing.T) {
	ok := []struct {
		sql      string
		maxParam int
	}{
		{`t."a" = $1::text`, 1},
		{`(t."a" > $1 AND t."b" < $2)`, 2},
		{`t."a" = 'it''s'`, 0},
		{`t."a" LIKE $1 ESCAPE E'\\'`, 1},
		{`t."x""y" = E'a\'b'`, 0},
		{`replace(x, E'\\', E'\\\\')`, 0},
		{`t."a" = ANY($3::text[]) OR $1 IS NULL OR $2 = 1`, 3},
		{`'a;b' = '--' AND '/*' = $1`, 1},
	}
	for _, c := range ok {
		max, err := checkSQLLexical(c.sql)
		if err != nil {
			t.Errorf("%s：不应报错：%v", c.sql, err)
		}
		if max != c.maxParam {
			t.Errorf("%s：最大参数 = %d，期望 %d", c.sql, max, c.maxParam)
		}
	}
	bad := map[string]string{
		`t."a" = 'x`:           "未结束",
		`t."a = 1`:             "未结束",
		`E'abc\'`:              "未结束",
		`(t."a" = 1`:           "括号",
		`t."a" = 1)`:           "括号",
		`t."a" = 1; DROP x`:    "分号",
		`t."a" = 1 -- x`:       "注释",
		`t."a" = 1 /* x */`:    "注释",
		`t."a" = $0`:           "参数",
		`t."a" = $`:            "参数",
		"t.\"a\" = 1\x00":      "NUL",
		`t."a" = $99999999999`: "参数",
	}
	for sql, want := range bad {
		_, err := checkSQLLexical(sql)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q：期望含 %q 的错误，得到 %v", sql, want, err)
		}
	}
}

func TestCheckPlaceholders(t *testing.T) {
	if err := checkPlaceholders(`$1 = $2`, 0, 2); err != nil {
		t.Fatal(err)
	}
	if err := checkPlaceholders(`$3 = $4`, 2, 2); err != nil {
		t.Fatal(err)
	}
	if err := checkPlaceholders(`$1 = $3`, 0, 2); err == nil {
		t.Fatal("引用了不存在的参数应报错")
	}
	if err := checkPlaceholders(`$1 = 1`, 0, 2); err == nil {
		t.Fatal("参数未被引用应报错")
	}
	if err := checkPlaceholders(`$1 = 1`, 1, 1); err == nil {
		t.Fatal("引用了偏移之前的参数应报错")
	}
}
