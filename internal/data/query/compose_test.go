package query

import (
	"context"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// <ref>.<field> 一级显示投影：按目标对象读谓词 LEFT JOIN，目标被 deny 的字段条件投影（第 7.2 节）。
func TestRefProjection(t *testing.T) {
	env := testEnv()
	o := env.App.Object("opportunity")
	p, err := CompileQuery(context.Background(), env, o, &Request{Fields: []string{"name", "customer.level", "customer.name"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(p.SQL, `LEFT JOIN "app_crm"."customer" x1 ON x1."id" = t."customer" AND x1."deleted_at" IS NULL`) != 1 {
		t.Fatalf("每个 ref 只 JOIN 一次：%s", p.SQL)
	}
	if !strings.Contains(p.SQL, `to_jsonb(x1."level") AS "customer.level"`) {
		t.Fatalf("SQL = %s", p.SQL)
	}
	page, err := p.decodeRows([][]any{{[]byte(`"01900000-0000-7000-8000-000000000001"`), []byte(`1`), []byte(`"甲"`), []byte(`"A"`), []byte(`"客户甲"`)}})
	if err != nil {
		t.Fatal(err)
	}
	if it := page.Items[0]; it["customer.level"] != "A" || it["customer.name"] != "客户甲" || it["name"] != "甲" {
		t.Fatalf("item = %v", it)
	}
	for _, bad := range []string{"customer.vip_note", "customer.ghost", "name.x", "contract.code"} {
		if _, err := CompileQuery(context.Background(), env, o, &Request{Fields: []string{bad}}); err == nil {
			t.Errorf("%s 应报错", bad)
		}
	}
}

// 组成明细的读取：父 ID 列表、明细读谓词、orderBy。
func TestCompileChildren(t *testing.T) {
	env := testEnv()
	cust := env.App.Object("customer")
	opp := env.App.Object("opportunity")
	rel := &model.Composition{Name: "deals", Parent: cust, ParentName: "customer", Child: opp, ChildName: "opportunity", FK: "customer", Max: 200,
		OrderBy: []string{"close_date"}}
	p, err := CompileChildren(context.Background(), env, rel, []string{"01900000-0000-7000-8000-000000000001"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.SQL, `t."customer" = ANY($`) || !strings.Contains(p.SQL, `t."deleted_at" IS NULL`) ||
		!strings.Contains(p.SQL, `ORDER BY t."customer", t."close_date", t."created_at", t."id"`) || !strings.Contains(p.SQL, `t."owner_id" = $`) {
		t.Fatalf("SQL = %s", p.SQL)
	}
	rel.Child = env.App.Object("contract")
	rel.FK = "code"
	if _, err := CompileChildren(context.Background(), env, rel, nil); err == nil {
		t.Fatal("无读权限应报错")
	}
}
