package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// fakeViewCatalog 模拟应用快照中的对象、视图与字段（生产由 cmd/zeokeel 以快照与 authz 实现）。
type fakeViewCatalog struct {
	objects []*ViewObject
}

func (f *fakeViewCatalog) ViewObject(_ context.Context, _ *contract.Principal, _ string, ref string) (*ViewObject, error) {
	for _, o := range f.objects {
		if o.Name == ref || o.ID == ref {
			return o, nil
		}
	}
	return nil, nil
}

func newViewCatalog() *fakeViewCatalog {
	return &fakeViewCatalog{objects: []*ViewObject{
		{ID: "obj_opportunity", Name: "opportunity", Readable: true,
			Views:  map[string]string{"open_deals": "viw_open_deals"},
			Fields: map[string]bool{"fld_name": true, "fld_amount": true, "fld_customer": true},
			Refs:   map[string]bool{"fld_customer": true}},
		{ID: "obj_salary", Name: "salary", Readable: false, Views: map[string]string{}, Fields: map[string]bool{}, Refs: map[string]bool{}},
	}}
}

func newSavedViewsEnv(t *testing.T) (*testEnv, *SavedViews, string) {
	t.Helper()
	e := newTestEnv(t)
	app := e.newAppWithSysTables(t)
	sv := NewSavedViews(SavedViewsOptions{DB: e.env.Runtime, Catalog: newViewCatalog()})
	return e, sv, app
}

func (e *testEnv) invokeSpec(t *testing.T, specs []contract.CapabilitySpec, p *contract.Principal, id string, args any) (*contract.Result, error) {
	t.Helper()
	for _, sp := range specs {
		if sp.ID == id {
			return e.invokeWith(t, sp, p, args)
		}
	}
	t.Fatalf("能力 %s 不存在", id)
	return nil, nil
}

func TestSavedViewSaveAndList(t *testing.T) {
	e, sv, app := newSavedViewsEnv(t)
	specs := sv.Specs(app)
	u := e.seedUser(t, uniq("sv"))
	p := principal(u)
	spec := map[string]any{
		"filter":   map[string]any{"and": []any{map[string]any{"field": "fld_amount", "op": "gt", "value": 1000}, map[string]any{"field": "fld_customer.level", "op": "eq", "value": "A"}}},
		"sort":     []any{map[string]any{"field": "updated_at", "desc": true}},
		"columns":  []any{map[string]any{"field": "fld_name", "width": 240}, map[string]any{"field": "id"}},
		"pageSize": 50,
	}
	l := e.listen(t)
	res, err := e.invokeSpec(t, specs, p, app+".view.save", map[string]any{"object": "opportunity", "baseView": "open_deals", "name": "大客户", "spec": spec, "isDefault": true})
	if err != nil {
		t.Fatal(err)
	}
	id := mustJSON(t, res.Value)["id"].(string)
	found := false
	for _, ev := range eventsOf(l.drain(t), store.EventCacheInvalidate) {
		found = found || (ev.Cache == "ui_manifest" && ev.Key == app+":"+u.String())
	}
	if !found {
		t.Fatal("保存后应通知 manifest 刷新")
	}
	if n := e.countApp(t, app, `SELECT count(*) FROM %s.saved_view WHERE true`); n != 0 {
		t.Fatal("RLS：系统上下文看不到他人的保存的视图")
	}
	if n := e.countApp(t, app, `SELECT count(*) FROM %s.audit WHERE capability_id = '`+app+`.view.save' AND object_id = 'obj_opportunity' AND chain_seq IS NOT NULL AND hash IS NOT NULL`); n != 1 {
		t.Fatal("应写应用审计并接入哈希链（第 10.8.1 节）")
	}

	items, err := sv.List(context.Background(), p, app)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("List: %+v", items)
	}
	it := items[0]
	if it.ID.String() != id || it.Object != "opportunity" || it.BaseView == nil || *it.BaseView != "open_deals" || !it.IsDefault || it.Name != "大客户" {
		t.Fatalf("manifest 项: %+v", it)
	}
	b, _ := json.Marshal(it)
	for _, k := range []string{`"id"`, `"object"`, `"baseView"`, `"name"`, `"spec"`, `"isDefault"`, `"updatedAt"`} {
		if !strings.Contains(string(b), k) {
			t.Fatalf("manifest 项缺少 %s: %s", k, b)
		}
	}
	if other, _ := sv.List(context.Background(), principal(e.seedUser(t, uniq("sv"))), app); len(other) != 0 {
		t.Fatal("只返回本人的保存的视图")
	}

	// 新的默认视图取消旧默认（同一用户、同一对象）
	res, err = e.invokeSpec(t, specs, p, app+".view.save", map[string]any{"object": "opportunity", "name": "我的", "spec": map[string]any{}, "isDefault": true})
	if err != nil {
		t.Fatal(err)
	}
	id2 := mustJSON(t, res.Value)["id"].(string)
	items, _ = sv.List(context.Background(), p, app)
	for _, it := range items {
		if it.IsDefault != (it.ID.String() == id2) {
			t.Fatalf("默认视图: %+v", items)
		}
	}
	// 按 id 覆盖：改名，省略 isDefault 时保持
	if _, err := e.invokeSpec(t, specs, p, app+".view.save", map[string]any{"id": id2, "object": "opportunity", "name": "我的2", "spec": map[string]any{"pageSize": 20}}); err != nil {
		t.Fatal(err)
	}
	items, _ = sv.List(context.Background(), p, app)
	for _, it := range items {
		if it.ID.String() == id2 && (it.Name != "我的2" || !it.IsDefault) {
			t.Fatalf("覆盖: %+v", it)
		}
	}
	// 他人不能覆盖或删除（RLS）
	q := principal(e.seedUser(t, uniq("sv")))
	_, err = e.invokeSpec(t, specs, q, app+".view.save", map[string]any{"id": id2, "object": "opportunity", "name": "x", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invokeSpec(t, specs, q, app+".view.delete", map[string]any{"id": id2})
	wantCode(t, err, contract.CodeNotFound)

	del, err := e.invokeSpec(t, specs, p, app+".view.delete", map[string]any{"id": id2})
	if err != nil || mustJSON(t, del.Value)["id"] != id2 {
		t.Fatalf("delete: %v %v", del, err)
	}
	if items, _ = sv.List(context.Background(), p, app); len(items) != 1 {
		t.Fatalf("删除后: %+v", items)
	}
}

func TestSavedViewValidation(t *testing.T) {
	e, sv, app := newSavedViewsEnv(t)
	specs := sv.Specs(app)
	p := principal(e.seedUser(t, uniq("sv")))
	save := func(args map[string]any) error {
		_, err := e.invokeSpec(t, specs, p, app+".view.save", args)
		return err
	}
	base := func(spec any) map[string]any {
		return map[string]any{"object": "opportunity", "name": uniq("v"), "spec": spec}
	}
	for i, spec := range []any{
		map[string]any{"sort": []any{map[string]any{"field": "name", "desc": false}}},                          // 字段名而不是稳定 ID
		map[string]any{"columns": []any{map[string]any{"field": "fld_secret"}}},                                // 不可读或不存在
		map[string]any{"filter": map[string]any{"field": "fld_name.x", "op": "eq", "value": 1}},                // 非 ref 字段不能有路径
		map[string]any{"filter": map[string]any{"field": "fld_customer.a.b", "op": "eq", "value": 1}},          // 只允许一层
		map[string]any{"filter": map[string]any{"field": "id.x", "op": "eq", "value": 1}},                      // 系统列没有路径
		map[string]any{"filter": map[string]any{"bogus": 1}},                                                   // 结构错误
		map[string]any{"columns": []any{map[string]any{"field": "fld_name", "width": strings.Repeat("9", 1)}}}, // width 类型错误
	} {
		if err := save(base(spec)); err == nil {
			t.Errorf("#%d 应拒绝: %v", i, spec)
		}
	}
	err := save(base(map[string]any{"filter": map[string]any{"field": "fld_name", "op": "eq", "value": strings.Repeat("x", 17*1024)}}))
	wantCode(t, err, contract.CodeValidationFailed)
	err = save(map[string]any{"object": "opportunity", "name": strings.Repeat("名", 65), "spec": map[string]any{}})
	wantCode(t, err, contract.CodeInvalidInput)
	err = save(map[string]any{"object": "opportunity", "name": "", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeInvalidInput)
	err = save(map[string]any{"object": "nosuch", "name": "x", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeValidationFailed)
	err = save(map[string]any{"object": "opportunity", "baseView": "nosuch", "name": "x", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeValidationFailed)
	err = save(map[string]any{"object": "salary", "name": "x", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeForbidden)
	// 同名
	if err := save(map[string]any{"object": "opportunity", "name": "重名", "spec": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	err = save(map[string]any{"object": "opportunity", "name": "重名", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeValidationFailed)
	// 只在界面暴露
	mcp := *p
	mcp.Channel = contract.ChannelMCP
	_, err = e.invokeSpec(t, specs, &mcp, app+".view.save", map[string]any{"object": "opportunity", "name": "m", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeNotFound)
}

func TestSavedViewLimitPerObject(t *testing.T) {
	e, sv, app := newSavedViewsEnv(t)
	specs := sv.Specs(app)
	u := e.seedUser(t, uniq("sv"))
	for i := range MaxSavedViewsPerObject - 1 {
		e.execAppAs(t, app, u, `INSERT INTO app_`+app+`_sys.saved_view (id, user_id, object_id, name, spec) VALUES ($1, $2, 'obj_opportunity', $3, '{}')`,
			uuid.Must(uuid.NewV7()), u, fmt.Sprintf("v%d", i))
	}
	p := principal(u)
	if _, err := e.invokeSpec(t, specs, p, app+".view.save", map[string]any{"object": "opportunity", "name": "第 50 个", "spec": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	_, err := e.invokeSpec(t, specs, p, app+".view.save", map[string]any{"object": "opportunity", "name": "第 51 个", "spec": map[string]any{}})
	wantCode(t, err, contract.CodeConflict)
}

// 删除同样要求对所属对象有 read 条目；对象已删除时允许清理残留的视图。审计记录对象 ID。
func TestSavedViewDeleteAuthorization(t *testing.T) {
	e, sv, app := newSavedViewsEnv(t)
	specs := sv.Specs(app)
	u := e.seedUser(t, uniq("sv"))
	hidden, gone := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.execAppAs(t, app, u, `INSERT INTO app_`+app+`_sys.saved_view (id, user_id, object_id, name, spec) VALUES ($1, $3, 'obj_salary', 'a', '{}'), ($2, $3, 'obj_removed', 'b', '{}')`,
		hidden, gone, u)
	_, err := e.invokeSpec(t, specs, principal(u), app+".view.delete", map[string]any{"id": hidden})
	wantCode(t, err, contract.CodeForbidden)
	if _, err := e.invokeSpec(t, specs, principal(u), app+".view.delete", map[string]any{"id": gone}); err != nil {
		t.Fatal(err)
	}
	if n := e.countApp(t, app, `SELECT count(*) FROM %s.audit WHERE capability_id = '`+app+`.view.delete' AND object_id = 'obj_removed'`); n != 1 {
		t.Fatal("删除的审计应记录对象 ID")
	}
}

// TestContractSavedViewSpecs 对 <app>.view.* 做契约测试：静态检查 + 在 PG 19 上执行每个示例并校验输出。
func TestContractSavedViewSpecs(t *testing.T) {
	e, sv, app := newSavedViewsEnv(t)
	u := e.seedUser(t, uniq("sv"))
	e.execAppAs(t, app, u, `INSERT INTO app_`+app+`_sys.saved_view (id, user_id, object_id, name, spec) VALUES ($1, $2, 'obj_opportunity', '旧名', '{}')`,
		uuid.MustParse(exSavedView), u)
	specs := sv.Specs(app)
	if len(specs) != 2 {
		t.Fatalf("specs: %d", len(specs))
	}
	for _, s := range specs {
		if s.Tier != contract.TierHidden || s.Expose.MCP || !s.Expose.UI || s.Kind != contract.KindMutation {
			t.Errorf("%s 应为仅界面的 hidden mutation", s.ID)
		}
		t.Run(s.ID, func(t *testing.T) { checkExamples(t, s, principal(u)) })
	}
}
