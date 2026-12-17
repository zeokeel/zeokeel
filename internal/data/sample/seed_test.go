package sample

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

func text(name string) *model.Field {
	return &model.Field{ID: "fld_" + name, Name: name, Title: name, Type: model.TypeText}
}

func ref(name, target string) *model.Field {
	return &model.Field{ID: "fld_" + name, Name: name, Title: name, Type: model.TypeRef, Ref: &model.Ref{Object: target}}
}

func TestOrderDependencies(t *testing.T) {
	a := &model.Object{Name: "line", Fields: []*model.Field{text("name"), ref("order", "order"), ref("product", "product")}}
	b := &model.Object{Name: "order", Fields: []*model.Field{text("name"), ref("customer", "customer")}}
	c := &model.Object{Name: "customer", Fields: []*model.Field{text("name"), ref("parent", "customer")}}
	d := &model.Object{Name: "product", Fields: []*model.Field{text("name")}}
	got := order([]*model.Object{a, b, c, d})
	pos := map[string]int{}
	for i, o := range got {
		pos[o.Name] = i
	}
	if len(got) != 4 || pos["customer"] > pos["order"] || pos["order"] > pos["line"] || pos["product"] > pos["line"] {
		t.Fatalf("%v", names(got))
	}
}

func names(os []*model.Object) []string {
	var out []string
	for _, o := range os {
		out = append(out, o.Name)
	}
	return out
}

// 环形引用（第 6.20.5 节第 2 条）：先写可空引用为空的记录，再回填。
func TestCyclicReferences(t *testing.T) {
	dept := &model.Object{Name: "team", Fields: []*model.Field{text("name"), ref("leader", "person")}, Required: []string{"name"}}
	person := &model.Object{Name: "person", Fields: []*model.Field{text("name"), ref("team", "team"), ref("mentor", "person")}, Required: []string{"name", "team"}}
	app := &model.App{Key: "cyc", Objects: []*model.Object{dept, person}}
	w := newValidatingWriter(t, app)
	res, err := Run(context.Background(), app, w, nil, testEnv(1), Options{PerObject: 5})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["team"] != 5 || res.Created["person"] != 5 || res.Skipped["team"]+res.Skipped["person"] != 0 {
		t.Fatalf("%+v", res)
	}
	// person.team 必填 → team 先写，team.leader 为空后回填。
	for i, rec := range w.records["team"] {
		if rec["leader"] == nil {
			t.Fatalf("第 %d 条 team 未回填 leader：%v", i, rec)
		}
	}
	for _, rec := range w.records["person"] {
		if rec["team"] == nil {
			t.Fatalf("%v", rec)
		}
	}
	if w.updates != 5 {
		t.Fatalf("回填次数 %d", w.updates)
	}
}

func TestSamplesFirstThenGenerated(t *testing.T) {
	cust := &model.Object{Name: "customer", Fields: []*model.Field{text("name"), {Name: "owner", Type: model.TypeUser},
		{Name: "total", Type: model.TypeMoney, ReadOnly: true, Formula: "1.0"}, {Name: "stage", Type: model.TypeEnum, Enum: []string{"new", "old"}}},
		StateMachine: &model.StateMachine{Field: "stage", Initial: "new"}}
	contact := &model.Object{Name: "contact", Fields: []*model.Field{text("name"), ref("customer", "customer"),
		{Name: "tags", Type: model.TypeMultiref, Ref: &model.Ref{Object: "customer"}}}}
	app := &model.App{Key: "s", Objects: []*model.Object{contact, cust}}
	samples := map[string][]Record{
		"customer": {
			{ID: "acme", Fields: map[string]any{"name": "华东机械", "owner": Me, "total": "9", "stage": "old", "obsolete": "x"}},
			{ID: "beta", Fields: map[string]any{"name": "北方贸易"}},
		},
		"contact": {
			{Fields: map[string]any{"name": "张三", "customer": Ref("acme"), "tags": []any{Ref("acme"), Ref("beta")}}},
			{Fields: map[string]any{"name": "李四", "customer": Ref("missing")}},
		},
	}
	w := newValidatingWriter(t, app)
	res, err := Run(context.Background(), app, w, samples, testEnv(2), Options{PerObject: 3})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["customer"] != 3 || res.Created["contact"] != 3 {
		t.Fatalf("%+v", res)
	}
	first := w.records["customer"][0]
	if first["name"] != "华东机械" || first["owner"] != actor.String() {
		t.Fatalf("%v", first)
	}
	for _, k := range []string{"total", "stage", "obsolete"} {
		if _, ok := first[k]; ok {
			t.Fatalf("应忽略 %s：%v", k, first)
		}
	}
	c0 := w.records["contact"][0]
	if c0["customer"] != w.ids["customer"][0].String() {
		t.Fatalf("引用应换成实际记录 ID：%v", c0)
	}
	if tags, _ := c0["tags"].([]any); len(tags) != 2 || tags[1] != w.ids["customer"][1].String() {
		t.Fatalf("%v", c0)
	}
	if _, ok := w.records["contact"][1]["customer"]; ok {
		t.Fatalf("无法解析的引用应忽略：%v", w.records["contact"][1])
	}
	// 示例多于 perObject 时全部写入（保持引用一致）。
	w2 := newValidatingWriter(t, app)
	res, err = Run(context.Background(), app, w2, samples, testEnv(2), Options{PerObject: 1})
	if err != nil || res.Created["customer"] != 2 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRetryAndSkip(t *testing.T) {
	app := &model.App{Key: "r", Objects: []*model.Object{{Name: "a", Fields: []*model.Field{text("name")}}, {Name: "b", Fields: []*model.Field{text("name")}}}}
	w := newValidatingWriter(t, app)
	w.fail = func(object string, attempt int) error {
		if object == "b" {
			return contract.Errorf(contract.CodeValidationFailed, "b 总是失败 %d", attempt)
		}
		if attempt%3 != 0 { // 每条记录前两次失败
			return contract.Errorf(contract.CodeRuleViolated, "暂时失败")
		}
		return nil
	}
	res, err := Run(context.Background(), app, w, nil, testEnv(3), Options{PerObject: 25})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["a"] != 25 || res.Skipped["a"] != 0 {
		t.Fatalf("%+v", res)
	}
	if res.Created["b"] != 0 || res.Skipped["b"] != 25 || w.calls["b"] != 25*6 {
		t.Fatalf("每条最多重试 5 次：%+v calls=%d", res, w.calls["b"])
	}
	if len(res.Errors) != 20 || res.Errors[0].Object != "b" || res.Errors[0].Message == "" {
		t.Fatalf("errors 只保留前 20 条：%+v", res.Errors)
	}
}

func TestFatalErrorAborts(t *testing.T) {
	app := &model.App{Key: "f", Objects: []*model.Object{{Name: "a", Fields: []*model.Field{text("name")}}}}
	w := newValidatingWriter(t, app)
	w.fail = func(string, int) error { return errBoom }
	res, err := Run(context.Background(), app, w, nil, testEnv(4), Options{PerObject: 3})
	if !errors.Is(err, errBoom) || res == nil {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestObjectsOption(t *testing.T) {
	cust := &model.Object{Name: "customer", Fields: []*model.Field{text("name")}}
	opp := &model.Object{Name: "opp", Fields: []*model.Field{text("name"), ref("customer", "customer")}, Required: []string{"customer"}}
	ext := &model.Object{Name: "erp", Fields: []*model.Field{text("name")}, External: &model.External{Table: "t"}}
	app := &model.App{Key: "o", Objects: []*model.Object{cust, opp, ext}}
	w := newValidatingWriter(t, app)
	existing := uuid.Must(uuid.NewV7())
	w.ids["customer"] = []uuid.UUID{existing}
	w.records["customer"] = []map[string]any{{"name": "已有"}}
	res, err := Run(context.Background(), app, w, nil, testEnv(5), Options{Objects: []string{"opp", "nope"}, PerObject: 4})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["opp"] != 4 || len(w.records["customer"]) != 1 {
		t.Fatalf("只写入指定对象：%+v", res)
	}
	for _, r := range w.records["opp"] {
		if r["customer"] != existing.String() {
			t.Fatalf("引用应取已有记录：%v", r)
		}
	}
	if len(res.Errors) != 1 || res.Errors[0].Object != "nope" {
		t.Fatalf("%+v", res.Errors)
	}
	// 默认全部对象，外部对象不写。
	res, err = Run(context.Background(), app, newValidatingWriter(t, app), nil, testEnv(6), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created["customer"] != DefaultPerObject || res.Created["opp"] != DefaultPerObject {
		t.Fatalf("%+v", res)
	}
	if _, ok := res.Created["erp"]; ok {
		t.Fatalf("%+v", res)
	}
}

// 引用字段优先取本字段尚未用过的目标记录（避免 "每个商机只能有一份合同" 一类的唯一索引冲突）。
func TestRefPrefersUnusedTargets(t *testing.T) {
	opp := &model.Object{Name: "opp", Fields: []*model.Field{text("name")}}
	ctr := &model.Object{Name: "contract", Fields: []*model.Field{text("name"), ref("opp", "opp")}, Required: []string{"opp"}}
	app := &model.App{Key: "u", Objects: []*model.Object{opp, ctr}}
	samples := map[string][]Record{"opp": {{ID: "o1", Fields: map[string]any{"name": "a"}}},
		"contract": {{Fields: map[string]any{"name": "c1", "opp": Ref("o1")}}}}
	w := newValidatingWriter(t, app)
	if _, err := Run(context.Background(), app, w, samples, testEnv(8), Options{PerObject: 6}); err != nil {
		t.Fatal(err)
	}
	seen := map[any]bool{}
	for _, r := range w.records["contract"] {
		if seen[r["opp"]] {
			t.Fatalf("重复引用：%v", w.records["contract"])
		}
		seen[r["opp"]] = true
	}
}
