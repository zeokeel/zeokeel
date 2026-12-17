package dsl

import (
	"slices"
	"testing"
)

func ptrBool(b bool) *bool { return &b }

// TestObjectSearchFields：声明了 search.fields 时按声明；未声明 search 时以标题字段与自动编号字段兜底（ADR-103），
// 敏感、加密与非文本字段不参与；显式声明空的 search.fields 表示不参与检索。
func TestObjectSearchFields(t *testing.T) {
	obj := func(title string, search *ObjectSearch) *Object {
		return &Object{Spec: ObjectSpec{TitleField: title, Search: search, Schema: &Schema{Properties: Properties{
			{Name: "name", Schema: &Schema{Type: "string"}},
			{Name: "code", Schema: &Schema{Type: "string", XType: TypeAutonumber}},
			{Name: "amount", Schema: &Schema{Type: "integer"}},
			{Name: "secret_no", Schema: &Schema{Type: "string", XType: TypeAutonumber, XSensitive: ptrBool(true)}},
			{Name: "owner", Schema: &Schema{Type: "string", Format: "uuid", XType: TypeUser}},
		}}}}
	}
	if got := obj("name", &ObjectSearch{Fields: []string{"name", "amount"}}).SearchFields(); !slices.Equal(got, []string{"name", "amount"}) {
		t.Fatalf("声明的字段: %v", got)
	}
	if got := obj("name", nil).SearchFields(); !slices.Equal(got, []string{"name", "code"}) {
		t.Fatalf("兜底：标题 + 自动编号: %v", got)
	}
	if got := obj("code", nil).SearchFields(); !slices.Equal(got, []string{"code"}) {
		t.Fatalf("标题即编号时不重复: %v", got)
	}
	if got := obj("owner", nil).SearchFields(); !slices.Equal(got, []string{"code"}) {
		t.Fatalf("非文本标题字段不参与: %v", got)
	}
	if got := obj("name", &ObjectSearch{}).SearchFields(); len(got) != 0 {
		t.Fatalf("显式声明空字段表示不检索: %v", got)
	}
}

// TestSearchToolTier：声明了 search 的应用 search 工具在 core 层；只有兜底检索时在 extended 层，不挤占 core 层上限（ADR-103）。
func TestSearchToolTier(t *testing.T) {
	obj := func(search *ObjectSearch) *Object {
		o := &Object{Spec: ObjectSpec{TitleField: "name", Search: search, Schema: &Schema{Properties: Properties{
			{Name: "name", Schema: &Schema{Type: "string"}},
		}}}}
		o.Metadata.Name = "customer"
		return o
	}
	tierOf := func(a *App) Tier {
		for _, tl := range a.Tools() {
			if tl.Capability == "crm.search" {
				return tl.Tier
			}
		}
		return ""
	}
	if got := tierOf(&App{Key: "crm", Objects: []*Object{obj(&ObjectSearch{Fields: []string{"name"}})}}); got != TierCore {
		t.Fatalf("声明 search: %q", got)
	}
	if got := tierOf(&App{Key: "crm", Objects: []*Object{obj(nil)}}); got != TierExtended {
		t.Fatalf("兜底检索: %q", got)
	}
	if o := obj(nil); o.DeclaresSearch() {
		t.Fatal("未声明 search")
	}
}

// TestSearchToolTierCoreBudget：声明了 search 但 core 层已满 MaxCoreTools 时，search 工具放在 extended 层（ADR-103）。
func TestSearchToolTierCoreBudget(t *testing.T) {
	var objs []*Object
	for i := 0; i < 10; i++ { // 每个对象 query/get/aggregate 3 个 core，加上应用级 core 工具已超过 30
		o := &Object{Spec: ObjectSpec{TitleField: "name", Search: &ObjectSearch{Fields: []string{"name"}}, Schema: &Schema{Properties: Properties{
			{Name: "name", Schema: &Schema{Type: "string"}},
		}}}}
		o.Metadata.Name = "o" + string(rune('a'+i))
		objs = append(objs, o)
	}
	a := &App{Key: "crm", Objects: objs}
	core := 0
	var tier Tier
	for _, tl := range a.Tools() {
		if tl.Tier == TierCore {
			core++
		}
		if tl.Capability == "crm.search" {
			tier = tl.Tier
		}
	}
	if tier != TierExtended {
		t.Fatalf("core 已满时 search 应为 extended，得到 %q（core %d）", tier, core)
	}
	if got := a.SearchTier(); got != TierExtended {
		t.Fatalf("SearchTier: %q", got)
	}
}
