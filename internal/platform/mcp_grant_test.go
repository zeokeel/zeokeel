package platform

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// tool_filter 的输入规范化：去空白、去重、排序；allow:[] 保留为空白名单（全部不允许），nil/省略表示不限；非法条目 validation_failed。
func TestNormalizeGrantToolFilter(t *testing.T) {
	if f, err := normalizeGrantToolFilter(nil); err != nil || f != nil {
		t.Fatalf("nil => nil：%v %v", f, err)
	}
	if f, err := normalizeGrantToolFilter(&GrantToolFilter{}); err != nil || f != nil {
		t.Fatalf("空 filter => nil：%v %v", f, err)
	}
	if f, err := normalizeGrantToolFilter(&GrantToolFilter{Allow: []string{}, Deny: []string{}}); err != nil || f == nil || f.Allow == nil || len(f.Allow) != 0 {
		t.Fatalf("allow:[] 应保留为空白名单（全部不允许）：%+v %v", f, err)
	}
	if f, err := normalizeGrantToolFilter(&GrantToolFilter{Deny: []string{}}); err != nil || f != nil {
		t.Fatalf("仅 deny:[] 视为不限（nil）：%v %v", f, err)
	}
	f, err := normalizeGrantToolFilter(&GrantToolFilter{Allow: []string{" b ", "a", "a"}, Deny: []string{"crm.opportunity.delete", "crm.opportunity.delete"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Allow) != 2 || f.Allow[0] != "a" || f.Allow[1] != "b" {
		t.Fatalf("allow 应去空白/去重/排序：%v", f.Allow)
	}
	if len(f.Deny) != 1 || f.Deny[0] != "crm.opportunity.delete" {
		t.Fatalf("deny 应去重：%v", f.Deny)
	}
	// 只有 deny 时 Allow 保持 nil（不限），不能变成空切片（空切片表示全部不允许）。
	f, err = normalizeGrantToolFilter(&GrantToolFilter{Deny: []string{"tool_x"}})
	if err != nil || f == nil || f.Allow != nil || len(f.Deny) != 1 || f.Deny[0] != "tool_x" {
		t.Fatalf("仅 deny：%+v %v", f, err)
	}
	for _, bad := range [][]string{{""}, {"bad name"}, {strings.Repeat("a", 129)}, {"tool*"}} {
		_, err := normalizeGrantToolFilter(&GrantToolFilter{Allow: bad})
		ce := contract.AsError(err)
		if ce == nil || ce.Code != contract.CodeValidationFailed || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "toolFilter" {
			t.Errorf("非法条目 %v 应 validation_failed：%v", bad, err)
		}
	}
}

// tool_filter 的 JSON 表示必须区分 Allow=nil（不限，省略 allow 字段）与非 nil 空切片（允许列表为空，输出 []），
// 否则「两条 grant 的 allow 交集为空」会被误显示/误传输为「不限制」。
func TestGrantToolFilterJSON(t *testing.T) {
	cases := []struct {
		f    *GrantToolFilter
		want string
	}{
		{nil, `null`},
		{&GrantToolFilter{}, `{}`},
		{&GrantToolFilter{Deny: []string{"x"}}, `{"deny":["x"]}`},
		{&GrantToolFilter{Allow: []string{"a", "b"}}, `{"allow":["a","b"]}`},
		{&GrantToolFilter{Allow: []string{}}, `{"allow":[]}`},
		{&GrantToolFilter{Allow: []string{}, Deny: []string{"x"}}, `{"allow":[],"deny":["x"]}`},
	}
	for _, c := range cases {
		b, err := json.Marshal(c.f)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("Marshal(%+v) = %s，want %s", c.f, b, c.want)
		}
	}
	// 反序列化保留 nil 与空切片的区别（数据库 jsonb 读回时依赖这一点）。
	var f GrantToolFilter
	if err := json.Unmarshal([]byte(`{"allow":[]}`), &f); err != nil || f.Allow == nil || len(f.Allow) != 0 {
		t.Fatalf("allow:[] 应反序列化为非 nil 空切片：%+v %v", f, err)
	}
	f = GrantToolFilter{}
	if err := json.Unmarshal([]byte(`{"deny":["x"]}`), &f); err != nil || f.Allow != nil {
		t.Fatalf("缺省 allow 应为 nil：%+v %v", f, err)
	}
}

// 多条 grant 的 allow 交集：互不相交时返回非 nil 空切片，绝不退化为 nil（不限）。
func TestIntersectGrantNames(t *testing.T) {
	if got := intersectGrantNames([]string{"a", "b"}, []string{"b", "c"}); len(got) != 1 || got[0] != "b" {
		t.Fatalf("交集：%v", got)
	}
	got := intersectGrantNames([]string{"a"}, []string{"b"})
	if got == nil || len(got) != 0 {
		t.Fatalf("空交集应为非 nil 空切片：%#v", got)
	}
	if got := intersectGrantNames([]string{}, []string{"a"}); got == nil || len(got) != 0 {
		t.Fatalf("左空交集：%#v", got)
	}
}

// 授权项输出：app 为 null 表示全部应用；toolFilter 为 null 表示不限；工具过滤按能力 ID / 工具名 / 外部工具键。
func TestMCPGrantOutputAndToolMatch(t *testing.T) {
	app := "crm"
	g := mcpGrantOut{SubjectType: "user", SubjectName: "张三", App: &app, MaxStage: "readonly"}
	b, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["app"] != "crm" || m["toolFilter"] != nil {
		t.Fatalf("输出字段：%s", b)
	}
	g2 := mcpGrantOut{SubjectType: "department", App: nil}
	b, _ = json.Marshal(g2)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["app"]; !ok || v != nil {
		t.Fatalf("app 为 null 应显式输出：%s", b)
	}

	// GrantToolAllowed：deny 优先、Allow nil 不限、Allow 非 nil 空表示全部不允许。
	if GrantToolAllowed([]string{"crm.opportunity.query", "opportunity_query"}, []string{"crm.opportunity.create"}, "crm.opportunity.query", "opportunity_query") != true {
		t.Fatal("allow 命中应允许")
	}
	if GrantToolAllowed([]string{"crm.opportunity.query"}, []string{"crm.opportunity.query"}, "crm.opportunity.query") {
		t.Fatal("deny 优先于 allow")
	}
	if GrantToolAllowed([]string{}, nil, "crm.opportunity.query") {
		t.Fatal("Allow 为空切片应全部不允许")
	}
	if !GrantToolAllowed(nil, nil, "crm.opportunity.query") {
		t.Fatal("Allow nil 且无 deny 应允许")
	}
}
