package dsl

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

func TestTools(t *testing.T) {
	r := validate(t, m1App, Options{Expr: fakeExpr{}})
	tools := r.App.Tools()
	byName := map[string]Tool{}
	for _, tl := range tools {
		byName[tl.Name] = tl
	}
	if tl := byName["opportunity_query"]; tl.Capability != "crm.opportunity.query" || tl.Tier != TierCore {
		t.Fatalf("%+v", tl)
	}
	if tl := byName["opportunity_create"]; tl.Tier != TierCore {
		t.Fatal("对象 tier: core 时 create 为 core")
	}
	if tl := byName["customer_create"]; tl.Tier != TierExtended {
		t.Fatal("默认 extended")
	}
	if _, ok := byName["opportunity_bulk_delete"]; ok {
		t.Fatal("disabled 的能力不生成")
	}
	if _, ok := byName["customer_history"]; !ok {
		t.Fatal("history 默认开启")
	}
	if _, ok := byName["catalog_search"]; !ok {
		t.Fatal("progressive 时有 catalog_*")
	}
	if tl := byName["dsl_draft_save"]; tl.Capability != "crm.dsl.draft.save" {
		t.Fatal("领域能力")
	}
	// 第 10.4.2 节中暴露给 MCP 的应用级能力都有工具名。
	for name, tier := range map[string]Tier{"dsl_adopt": TierExtended, "dsl_alias_expire": TierExtended, "ui_manifest": TierExtended} {
		if tl, ok := byName[name]; !ok || tl.Tier != tier {
			t.Fatalf("%s: %+v", name, tl)
		}
	}
	if _, ok := byName["sql_query"]; ok {
		t.Fatal("未开启 BI 时没有 sql_query")
	}
}

func TestToolsSQLQueryWithBI(t *testing.T) {
	r := validate(t, m1App, Options{Expr: fakeExpr{}})
	r.App.Application.Spec.BI = &AppBI{Enabled: true}
	for _, tl := range r.App.Tools() {
		if tl.Name == "sql_query" {
			if tl.Capability != "crm.sql.query" || tl.Tier != TierExtended {
				t.Fatalf("%+v", tl)
			}
			return
		}
	}
	t.Fatal("BI 开启时应有 sql_query")
}

func TestStep4Names(t *testing.T) {
	cases := []struct {
		src, code, path, msg string
	}{
		{replace(m1App, "  name: crm\n", "  name: platform\n"), CodeName, "/metadata/name", "保留名"},
		{replace(m1App, "  name: customer\n", "  name: Customer\n"), CodeName, "/metadata/name", "不合法"},
		{replace(m1App, "  name: customer\n", "  name: approval\n"), CodeReserved, "/metadata/name", "领域"},
		{replace(m1App, "      won: {type", "      created_at: {type"), CodeReserved, "/spec/schema/properties/created_at", "系统列"},
		{replace(m1App, "      won: {type", "      xmin: {type"), CodeReserved, "/spec/schema/properties/xmin", "系统列"},
		{replace(m1App, "      won: {type", "      Won: {type"), CodeName, "/spec/schema/properties/Won", "不合法"},
		{replace(m1App, "  name: sales\n", "  name: admin\n"), CodeReserved, "/metadata/name", "admin"},
		{replace(m1App, "  name: sales\n", "  name: customer\n"), "", "", ""}, // 不同 kind 可以同名
		{replace(m1App, "  name: opportunity\n", "  name: customer\n"), CodeDuplicate, "/metadata/name", "重名"},
		{replace(m1App, "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430", "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401"), CodeID, "/metadata/id", "前缀"},
		{replace(m1App, "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430", "rol_admin"), CodeID, "/metadata/id", "rol_admin"},
		{replace(m1App, "fld_01JF8Z6X3T8ZK4MNT9Q2W7E414", "fld_01JF8Z6X3T8ZK4MNT9Q2W7E413"), CodeID, "/spec/schema/properties/quantity/x-zeokeel-id", "重复"},
		{replace(m1App, "idx_01JF8Z6X3T8ZK4MNT9Q2W7E421", "fld_01JF8Z6X3T8ZK4MNT9Q2W7E421"), CodeID, "/spec/indexes/1/id", "前缀"},
	}
	for i, c := range cases {
		r := validate(t, c.src, Options{Expr: fakeExpr{}})
		if c.code == "" {
			if !r.OK() {
				t.Errorf("#%d 应通过：%s", i, r.Diagnostics.Error())
			}
			continue
		}
		t.Run(fmt.Sprint(i), func(t *testing.T) { expectDiag(t, r, 4, c.code, c.path, c.msg) })
	}
}

func TestStep4AppKey(t *testing.T) {
	r := validate(t, m1App, Options{AppKey: "oa"})
	expectDiag(t, r, 4, CodeName, "/metadata/name", "应用 key")
}

func TestStep4RequireIDs(t *testing.T) {
	src := replace(m1App, "  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E430\n", "")
	src = replace(src, ", x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}", "}")
	src = replace(src, "    - id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420\n      fields", "    - fields")
	r := validate(t, src, Options{RequireIDs: true})
	expectDiag(t, r, 4, CodeID, "/metadata", "缺少稳定 ID")
	expectDiag(t, r, 4, CodeID, "/spec/schema/properties/won", "缺少稳定 ID")
	expectDiag(t, r, 4, CodeID, "/spec/indexes/0", "缺少稳定 ID")
	r = validate(t, src, Options{Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatalf("不要求 ID 时可省略：%s", r.Diagnostics.Error())
	}
}

func TestStep4PreviousIDs(t *testing.T) {
	r := validate(t, m1App, Options{PreviousIDs: map[string]string{"Role/sales": "rol_01JF8Z6X3T8ZK4MNT9Q2W7E499"}})
	expectDiag(t, r, 4, CodeID, "/metadata/id", "不可修改")
}

func TestStep4NameReuse(t *testing.T) {
	now := time.Now()
	holds := []naming.NameHold{
		{Table: "customer", OwnerID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E499", Until: now.Add(48 * time.Hour), Reason: naming.HoldTrash},
		{Table: "opportunity", Column: "won", OwnerID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E499", Until: now.Add(time.Hour), Reason: naming.HoldAlias},
	}
	r := validate(t, m1App, Options{NameHolds: holds, Now: now})
	expectDiag(t, r, 4, CodeNameReuse, "/metadata/name", "回收站")
	expectDiag(t, r, 4, CodeNameReuse, "/spec/schema/properties/won", "别名")
}

func TestStep4ToolNames(t *testing.T) {
	// 对象 a_b 的 query 与对象 a 的动作 b_query 冲突
	src := m1App + `---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: customer_level, title: 等级}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
  mcp:
    names: {get: customer_query}
`
	r := validate(t, src, Options{})
	expectDiag(t, r, 4, CodeToolName, "", "customer_query")
	long := strings.Repeat("a", 44)
	r = validate(t, replace(m1App, "  name: customer\n", "  name: "+long+"\n"), Options{})
	expectDiag(t, r, 4, CodeToolName, "/metadata/name", "48")
	r = validate(t, replace(m1App, "      query: 查询商机", "      query: 查询商机\n    names: {query: Opp-Q}"), Options{})
	expectDiag(t, r, 4, CodeToolName, "/spec/mcp/names/query", "[a-z0-9_]")
}

func TestStep4InputSchemaSize(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&b, "      f%d: {type: string, title: %s}\n", i, strings.Repeat("标", 10))
	}
	r := validate(t, replace(m1App, "      won: {type", b.String()+"      won: {type"), Options{})
	expectDiag(t, r, 4, CodeSchemaSize, "/spec/schema", "8 KB")
}

func TestStep4CoreToolsWarning(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&b, "---\napiVersion: paas.example.com/v1\nkind: Object\nmetadata: {name: o%d, title: O}\nspec:\n  titleField: name\n  schema: {type: object, properties: {name: {type: string, title: N}}}\n", i)
	}
	r := validate(t, m1App+b.String(), Options{Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	expectDiag(t, r, 4, CodeCoreTools, "", "30")
}

func TestStep4BIViewName(t *testing.T) {
	name := strings.Repeat("o", 40)
	src := replace(m1App, "  name: opportunity\n", "  name: "+name+"\n")
	src = replace(src, "won: {type: boolean, title: 已赢单,", "won_with_a_very_long_name_x: {type: array, title: 标签, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: customer},")
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 4, CodeName, "/spec/schema/properties/won_with_a_very_long_name_x", "63")
}
