package main

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 运营视图（ADR-291）需要正式版的对象与业务角色显示名。
func TestUsageModelOf(t *testing.T) {
	obj := func(name, title string) *dsl.Object {
		o := &dsl.Object{}
		o.Metadata.Name, o.Metadata.Title = name, title
		return o
	}
	role := func(id, name, title string) *dsl.Role {
		r := &dsl.Role{}
		r.Metadata.ID, r.Metadata.Name, r.Metadata.Title = id, name, title
		return r
	}
	d := &dsl.App{Objects: []*dsl.Object{obj("customer", "客户"), obj("quote", "")},
		Roles: []*dsl.Role{role("r_sales", "sales", "销售"), role("", "manager", "经理")}}
	got := usageModelOf(d, func(name string) (string, bool) { return "id_" + name, name == "manager" })
	want := platform.AppUsageModelInfo{
		Objects: []platform.AppUsageObject{{Name: "customer", Title: "客户"}, {Name: "quote", Title: "quote"}},
		Roles:   []platform.AppUsageRole{{ID: "r_sales", Name: "sales", Title: "销售"}, {ID: "id_manager", Name: "manager", Title: "经理"}},
	}
	if len(got.Objects) != 2 || got.Objects[1] != want.Objects[1] || got.Objects[0] != want.Objects[0] ||
		len(got.Roles) != 2 || got.Roles[0] != want.Roles[0] || got.Roles[1] != want.Roles[1] {
		t.Fatalf("usageModelOf = %+v", got)
	}
	var _ platform.AppUsageModel = appInfo{}
}
