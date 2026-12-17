package sqlfile

import (
	"fmt"
	"maps"
	"strings"
	"testing"
)

func TestParseDefault(t *testing.T) {
	// 默认保留段内注释与末尾分号（与改造前 auth/oauth/platform/workflow 的解析结果一致）。
	src := "-- 头部注释\n-- name: a\nSELECT 1;\n\n-- name: b\n-- 说明\nSELECT 2\nFROM x;\n"
	got := Parse(src)
	want := Set{
		"a": "SELECT 1;",
		"b": "-- 说明\nSELECT 2\nFROM x;",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got.Q("a") != "SELECT 1;" {
		t.Fatalf("Q(a) = %q", got.Q("a"))
	}
}

func TestParseHeaderVariants(t *testing.T) {
	src := "-- 文件注释\n" +
		"-- name: a\nSELECT 1;\n" +
		"-- name:b\n-- 说明\nSELECT 2\n  FROM y;\n\n" +
		"  -- name: c\nSELECT 3;\n"
	got := Parse(src)
	want := Set{
		"a": "SELECT 1;",
		"b": "-- 说明\nSELECT 2\n  FROM y;",
		"c": "SELECT 3;",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseStripCommentsAndSemicolon(t *testing.T) {
	// authz/botchannel/federation 原语义：忽略整行 -- 注释，去掉段末分号；行内注释保留。
	src := "-- 文件注释\n" +
		"-- name: a\n-- 段注释\nSELECT 1\n  FROM x;\n\n" +
		"-- name: b\nSELECT\n  2;\n" +
		"-- name: c\n-- 只有注释\n\n" +
		"-- name: d\nSELECT 3 -- 行内注释\nFROM t;\n"
	got := ParseWith(src, Options{StripComments: true, TrimSemicolon: true})
	want := Set{
		"a": "SELECT 1\n  FROM x",
		"b": "SELECT\n  2",
		"c": "",
		"d": "SELECT 3 -- 行内注释\nFROM t",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseStripCommentsKeepsSemicolon(t *testing.T) {
	// platform 原语义：忽略整行 -- 注释，但保留末尾分号。
	src := "-- 文件注释\n-- name: a\n-- 段注释\nSELECT 1;\n\n-- name: b\nSELECT 2\n"
	got := ParseWith(src, Options{StripComments: true})
	want := Set{
		"a": "SELECT 1;",
		"b": "SELECT 2",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseEmptyAndIgnored(t *testing.T) {
	if got := Parse(""); len(got) != 0 {
		t.Fatalf("空文件应变空集合：%q", got)
	}
	if got := Parse("-- 只有文件注释\n"); len(got) != 0 {
		t.Fatalf("无节头应变空集合：%q", got)
	}
	if got := Parse("-- name: a\n"); !maps.Equal(got, Set{"a": ""}) {
		t.Fatalf("空段应保留空串：%q", got)
	}
	// 段名为空（"-- name:"）的节忽略，直到下一个节头。
	got := Parse("-- name:\nSELECT 1\n-- name: b\nSELECT 2\n")
	if !maps.Equal(got, Set{"b": "SELECT 2"}) {
		t.Fatalf("空段名应被忽略：%q", got)
	}
}

func TestParseDuplicateNameLastWins(t *testing.T) {
	got := Parse("-- name: a\nSELECT 1;\n-- name: a\nSELECT 2;\n")
	if !maps.Equal(got, Set{"a": "SELECT 2;"}) {
		t.Fatalf("重复节名应以后者为准：%q", got)
	}
}

func TestParsePreservesPlaceholders(t *testing.T) {
	src := "-- name: cols\nid, title\n-- name: list\nSELECT {{cols}} FROM {{sys}}.t;\n"
	got := Parse(src)
	if got["cols"] != "id, title" || got["list"] != "SELECT {{cols}} FROM {{sys}}.t;" {
		t.Fatalf("%q", got)
	}
	// 替换由调用方完成，解析器不改写占位符。
	if s := strings.ReplaceAll(got["list"], "{{cols}}", got["cols"]); s != "SELECT id, title FROM {{sys}}.t;" {
		t.Fatalf("替换后 %q", s)
	}
}

func TestParseCRLF(t *testing.T) {
	got := Parse("-- name: a\r\nSELECT 1;\r\n-- name: b\r\nSELECT 2\r\n")
	if !maps.Equal(got, Set{"a": "SELECT 1;", "b": "SELECT 2"}) {
		t.Fatalf("%q", got)
	}
}

func TestQMissingPanics(t *testing.T) {
	s := Parse("-- name: a\nSELECT 1;")
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("未定义的名称应 panic")
		}
		if !strings.Contains(fmt.Sprint(r), "nope") {
			t.Fatalf("panic 消息应包含查询名：%v", r)
		}
	}()
	s.Q("nope")
}
