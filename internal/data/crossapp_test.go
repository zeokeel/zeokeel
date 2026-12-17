package data

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// fakeInvoker 记录调用并按记录 ID 返回结果。
type fakeInvoker struct {
	calls []string
	args  []map[string]any
	recs  map[string]map[string]any // id → 记录；不存在时返回 forbidden
	fail  error
}

func (f *fakeInvoker) Invoke(_ context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	var a map[string]any
	_ = json.Unmarshal(raw, &a)
	f.calls = append(f.calls, p.UserID.String()+" "+id)
	f.args = append(f.args, a)
	if f.fail != nil {
		return nil, f.fail
	}
	rec, ok := f.recs[a["id"].(string)]
	if !ok {
		return nil, contract.Errorf(contract.CodeForbidden, "无权读取")
	}
	return &contract.Result{Value: rec}, nil
}

func crossAppService(inv *fakeInvoker) *Service {
	hr := &model.App{Key: "hr", Objects: []*model.Object{{Name: "employee", TitleField: "full_name"}}}
	return New(Deps{CrossApp: inv, Snapshot: func(_ context.Context, app string) (*model.App, error) {
		if app == "hr" {
			return hr, nil
		}
		return nil, contract.Errorf(contract.CodeNotFound, "应用 %s 不存在", app)
	}})
}

const (
	empA = "01900000-0000-7000-8000-0000000000e1"
	empB = "01900000-0000-7000-8000-0000000000e2"
)

// 跨应用 expand（第 5.5.3 节）：通过 <目标应用>.<对象>.get 以当前用户身份取数；无权读取时展开为 null。
func TestExpandCrossApp(t *testing.T) {
	inv := &fakeInvoker{recs: map[string]map[string]any{empA: {"id": empA, "full_name": "张三"}}}
	s := crossAppService(inv)
	p := &contract.Principal{UserID: contract.SystemUserID}
	f := &model.Field{Name: "contact", Type: model.TypeRef, Ref: &model.Ref{Object: "employee", App: "hr"}}
	items := []map[string]any{{"contact": empA}, {"contact": empB}, {"contact": empA}, {"id": "x"}}
	if err := s.expandCrossApp(context.Background(), p, []*model.Field{f}, items); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(items[0]["contact"], map[string]any{"id": empA, "title": "张三"}) || items[1]["contact"] != nil ||
		!reflect.DeepEqual(items[2]["contact"], items[0]["contact"]) {
		t.Fatalf("items = %v", items)
	}
	if _, ok := items[1]["contact"]; !ok {
		t.Fatal("无权读取时保留键、值为 null")
	}
	if _, ok := items[3]["contact"]; ok {
		t.Fatal("未返回的字段不应补出")
	}
	if len(inv.calls) != 2 || inv.calls[0] != contract.SystemUserID.String()+" hr.employee.get" {
		t.Fatalf("同一目标只调用一次：%v", inv.calls)
	}
	if !reflect.DeepEqual(inv.args[0]["fields"], []any{"full_name"}) {
		t.Fatalf("args = %v", inv.args[0])
	}
}

// 目标应用不存在或不可用、未注入 Invoker 时展开为 null；非能力错误向上返回。
func TestExpandCrossAppUnavailable(t *testing.T) {
	f := &model.Field{Name: "contact", Type: model.TypeRef, Ref: &model.Ref{Object: "employee", App: "gone"}}
	items := []map[string]any{{"contact": empA}}
	s := crossAppService(&fakeInvoker{})
	if err := s.expandCrossApp(context.Background(), &contract.Principal{}, []*model.Field{f}, items); err != nil || items[0]["contact"] != nil {
		t.Fatalf("%v %v", err, items)
	}
	items = []map[string]any{{"contact": empA}}
	s = New(Deps{})
	f.Ref.App = "hr"
	if err := s.expandCrossApp(context.Background(), &contract.Principal{}, []*model.Field{f}, items); err != nil || items[0]["contact"] != nil {
		t.Fatalf("%v %v", err, items)
	}
	items = []map[string]any{{"contact": empA}}
	s = crossAppService(&fakeInvoker{fail: errors.New("连接断开")})
	if err := s.expandCrossApp(context.Background(), &contract.Principal{}, []*model.Field{f}, items); err == nil {
		t.Fatal("非能力错误应返回")
	}
}

// 过滤字段的 Schema 不允许 <跨应用 ref>.<字段>（查询编译器拒绝，见 query.TestCrossAppRefPathFilterRejected）。
func TestFilterFieldSchemaExcludesCrossAppRef(t *testing.T) {
	o := &model.Object{Name: "opp", Fields: []*model.Field{
		{Name: "customer", Type: model.TypeRef, Ref: &model.Ref{Object: "customer"}},
		{Name: "contact", Type: model.TypeRef, Ref: &model.Ref{Object: "employee", App: "hr"}},
	}}
	alts := filterFieldSchema(o)["anyOf"].([]any)
	if pat := alts[1].(obj)["pattern"]; pat != `^(customer)\.[a-z][a-z0-9_]*$` {
		t.Fatalf("pattern = %v", pat)
	}
	o.Fields = o.Fields[1:]
	if alts := filterFieldSchema(o)["anyOf"].([]any); len(alts) != 1 {
		t.Fatalf("只有跨应用引用时不给出路径模式：%v", alts)
	}
}

// 导出包排序只考虑同应用引用：跨应用引用指向其他应用的同名对象，不影响本应用对象的顺序。
func TestOrderedObjectsIgnoresCrossAppRef(t *testing.T) {
	opp := &model.Object{Name: "opp", Fields: []*model.Field{
		{Name: "customer", Type: model.TypeRef, Ref: &model.Ref{Object: "customer", App: "hr"}}}}
	cust := &model.Object{Name: "customer", Fields: []*model.Field{
		{Name: "main_opp", Type: model.TypeRef, Ref: &model.Ref{Object: "opp"}}}}
	out := orderedObjects(&model.App{Objects: []*model.Object{cust, opp}})
	if len(out) != 2 || out[0] != opp || out[1] != cust {
		t.Fatalf("顺序 = %s, %s", out[0].Name, out[1].Name)
	}
}
