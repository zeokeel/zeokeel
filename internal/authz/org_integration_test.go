package authz

import (
	"context"
	"testing"

	"github.com/zeokeel/zeokeel/internal/expr"
)

var _ expr.Org = (*Org)(nil)

// Org 基于汇报关系闭包与部门闭包判定（与 sqlgen 中 isSubordinateOf / inDepartment 的翻译一致，第 8.6 节）。
func TestIntegrationOrg(t *testing.T) {
	e := newITEnv(t)
	org := NewOrg(e.env.Runtime)
	ctx := context.Background()
	u, d := e.users, e.depts
	sub := []struct {
		user, mgr string
		want      bool
	}{
		{u["A"].String(), u["M"].String(), true}, // M 是 A 的上级
		{u["M"].String(), u["A"].String(), false},
		{u["A"].String(), u["A"].String(), false}, // 本人不是自己的下属（depth > 0）
		{u["V"].String(), u["M"].String(), false},
		{"not-a-uuid", u["M"].String(), false},
	}
	for _, c := range sub {
		got, err := org.IsSubordinateOf(ctx, c.user, c.mgr)
		if err != nil || got != c.want {
			t.Errorf("IsSubordinateOf(%s, %s) = %v, %v", c.user, c.mgr, got, err)
		}
	}
	dept := []struct {
		user, dept string
		want       bool
	}{
		{u["A"].String(), d["d2"].String(), true},
		{u["A"].String(), d["d1"].String(), true}, // d2 是 d1 的下级部门
		{u["M"].String(), d["d2"].String(), false},
		{u["A"].String(), d["d3"].String(), false},
		{u["N"].String(), d["d1"].String(), false},
		{u["A"].String(), "", false},
	}
	for _, c := range dept {
		got, err := org.InDepartment(ctx, c.user, c.dept)
		if err != nil || got != c.want {
			t.Errorf("InDepartment(%s, %s) = %v, %v", c.user, c.dept, got, err)
		}
	}
	// 写判定中的 when 使用注入的 Org（第 8.7 节）
	app := crmApp(e.key)
	app.role("sales").Permissions[3].When = "isSubordinateOf(user.id, '" + u["M"].String() + "')"
	pol, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	a := e.subject(t, "A")
	chk, err := pol.ActionCheck(a, "opportunity", "win", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	// 只让 sales 条目（第一个授予 win 的条目）的行谓词成立，结果取决于 when
	flags := make([]bool, len(chk.Grants))
	flags[0] = chk.Grants[0].RoleID == roleSales
	dec, err := pol.DecideWrite(ctx, chk, WriteInput{Subject: a, Flags: flags, Self: map[string]any{}, Org: org})
	if err != nil || !dec.Allowed {
		t.Fatalf("%+v %v", dec, err)
	}
	app.role("sales").Permissions[3].When = "isSubordinateOf(user.id, '" + u["V"].String() + "')"
	if pol, err = Compile(CompileInput{App: app, Engine: testEngine}); err != nil {
		t.Fatal(err)
	}
	if chk, err = pol.ActionCheck(a, "opportunity", "win", "t", 0); err != nil {
		t.Fatal(err)
	}
	dec, err = pol.DecideWrite(ctx, chk, WriteInput{Subject: a, Flags: flags, Self: map[string]any{}, Org: org})
	if err != nil || dec.Allowed {
		t.Fatalf("A 不是 V 的下属：%+v %v", dec, err)
	}
}

var _ expr.DeptOrg = (*Org)(nil)

// DeptUnder：部门本身或其下级（ADR-077，与 sqlgen 的 deptUnder 翻译一致）。
func TestIntegrationOrgDeptUnder(t *testing.T) {
	e := newITEnv(t)
	org := NewOrg(e.env.Runtime)
	ctx := context.Background()
	d := e.depts
	for _, c := range []struct {
		dept, anc string
		want      bool
	}{
		{d["d2"].String(), d["d1"].String(), true},
		{d["d1"].String(), d["d1"].String(), true},
		{d["d1"].String(), d["d2"].String(), false},
		{d["d3"].String(), d["d1"].String(), false},
		{"x", d["d1"].String(), false},
	} {
		got, err := org.DeptUnder(ctx, c.dept, c.anc)
		if err != nil || got != c.want {
			t.Errorf("DeptUnder(%s, %s) = %v, %v", c.dept, c.anc, got, err)
		}
	}
}
