package adapt

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// ADR-505：DraftInputSchemas 按草稿生成本应用能力的 inputSchema（与运行时注册同源：physical → 数据模型 → 能力），
// 保存时据此检查流程调用本应用能力的参数。
func TestDraftInputSchemasCatchTemplateLimit(t *testing.T) {
	src, err := templates.Source("asset")
	if err != nil {
		t.Fatal(err)
	}
	src, _, ds := dsl.AssignIDs(src)
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	src = []byte(strings.Replace(string(src), "limit: 200", "limit: 500", 1)) // 模板修好后仍能复现
	if !strings.Contains(string(src), "limit: 500") {
		t.Fatal("测试替换未命中")
	}
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: "asset", Features: dsl.FeaturesAll,
		Expr: newChecker(), OwnCapabilities: DraftInputSchemas})
	var hit bool
	for _, d := range r.Diagnostics.Errors() {
		if d.Code == dsl.CodeCallArgs && strings.HasSuffix(d.Path, "/with/args/limit") && strings.Contains(d.Message, "200") {
			hit = true
		}
	}
	if !hit {
		t.Fatalf("应报告 limit 超过 200：\n%s", r.Diagnostics.Error())
	}
}

// 每个内置模板按自身能力定义检查参数都通过（模板里的流程参数必须在保存时就合法）。
func TestTemplatesFlowArgsValid(t *testing.T) {
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			src, err := templates.Source(name)
			if err != nil {
				t.Fatal(err)
			}
			src, _, ds := dsl.AssignIDs(src)
			if ds.HasErrors() {
				t.Fatal(ds.Error())
			}
			r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: name, Features: dsl.FeaturesAll,
				Expr: newChecker(), OwnCapabilities: DraftInputSchemas})
			for _, d := range r.Diagnostics.Errors() {
				t.Errorf("%s/%s %s：%s", d.Kind, d.Name, d.Path, d.Message)
			}
		})
	}
}

// ADR-512：按对象生成（DraftObjectInputSchemas）与整应用生成结果完全相同：每个内置模板的每个对象、
// 应用级能力（objects 为 nil，评论）都逐个比较。
func TestDraftObjectInputSchemasMatchFull(t *testing.T) {
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			src, err := templates.Source(name)
			if err != nil {
				t.Fatal(err)
			}
			src, _, ds := dsl.AssignIDs(src)
			if ds.HasErrors() {
				t.Fatal(ds.Error())
			}
			r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: name, Features: dsl.FeaturesAll})
			if r.App == nil {
				t.Fatal(r.Diagnostics.Error())
			}
			compareObjectInputs(t, r.App)
		})
	}
}

func compareObjectInputs(t *testing.T, app *dsl.App) {
	t.Helper()
	full := draftInputSchemasUncached(app)
	fb := draftObjectFallbacks.Load()
	defer func() {
		if n := draftObjectFallbacks.Load() - fb; n > 0 {
			t.Errorf("按对象生成退回整应用生成 %d 次", n)
		}
	}()
	got := map[string]json.RawMessage{}
	for id, s := range DraftObjectInputSchemas(app, nil) {
		got[id] = s
	}
	for _, o := range app.Objects {
		part := DraftObjectInputSchemas(app, []string{o.Metadata.Name})
		for id, s := range part {
			if !strings.HasPrefix(id, app.Key+"."+o.Metadata.Name+".") {
				t.Errorf("对象 %s 生成了不属于它的能力 %s", o.Metadata.Name, id)
			}
			got[id] = s
		}
	}
	if len(got) != len(full) {
		t.Errorf("能力数不同：按对象 %d，整应用 %d", len(got), len(full))
	}
	for id, s := range full {
		if string(got[id]) != string(s) {
			t.Errorf("能力 %s 的 inputSchema 不同：\n按对象 %s\n整应用 %s", id, got[id], s)
		}
	}
}

// 按对象生成的完整能力定义（不只 inputSchema）与整应用生成的相同（第 8 步按对象缓存能力定义的前提，ADR-512）。
func TestDraftObjectSpecsMatchFull(t *testing.T) {
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			src, err := templates.Source(name)
			if err != nil {
				t.Fatal(err)
			}
			src, _, ds := dsl.AssignIDs(src)
			if ds.HasErrors() {
				t.Fatal(ds.Error())
			}
			r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: name, Features: dsl.FeaturesAll})
			if r.App == nil {
				t.Fatal(r.Diagnostics.Error())
			}
			compareObjectSpecs(t, r.App)
		})
	}
}

func compareObjectSpecs(t *testing.T, app *dsl.App) {
	t.Helper()
	m, err := physical.Compile(app, physical.Options{Key: app.Key, Policies: allowAllPolicies{}})
	if err != nil {
		t.Fatal(err)
	}
	dm, err := BuildDataModel(context.Background(), app, m, DataModelOptions{APIGroup: app.Group(),
		Crypto: func(string) (model.FieldCrypto, error) { return noFieldCrypto{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	full := map[string]string{}
	svc := data.New(data.Deps{})
	for _, o := range dm.Objects {
		specs, err := svc.ObjectCapabilities(dm, o)
		if err != nil {
			t.Fatal(err)
		}
		for _, sp := range specs {
			full[sp.ID] = specText(t, sp)
		}
	}
	n := 0
	for _, o := range app.Objects {
		specs, err := DraftObjectSpecs(app, []string{o.Metadata.Name})
		if err != nil {
			t.Fatalf("对象 %s：%v", o.Metadata.Name, err)
		}
		for _, sp := range specs {
			n++
			if got := specText(t, sp); got != full[sp.ID] {
				t.Errorf("能力 %s 不同：\n按对象 %s\n整应用 %s", sp.ID, got, full[sp.ID])
			}
		}
	}
	if n != len(full) {
		t.Errorf("能力数不同：按对象 %d，整应用 %d", n, len(full))
	}
}

// specText 是能力定义去掉函数字段后的 JSON。
func specText(t *testing.T, sp contract.CapabilitySpec) string {
	t.Helper()
	v := reflect.ValueOf(sp)
	fields := map[string]any{}
	for i := 0; i < v.NumField(); i++ {
		if f := v.Field(i); f.Kind() == reflect.Func {
			fields[v.Type().Field(i).Name] = !f.IsNil()
		} else {
			fields[v.Type().Field(i).Name] = f.Interface()
		}
	}
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
