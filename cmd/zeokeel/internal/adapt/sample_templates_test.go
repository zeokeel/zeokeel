package adapt

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/sample"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// 内置模板的数据模型（与测试环境快照相同的转换：DSL → physical → model）。
func templateDataModel(t *testing.T, name string) *model.App {
	t.Helper()
	src, err := templates.Source(name)
	if err != nil {
		t.Fatal(err)
	}
	src, _, ds := dsl.AssignIDs(src) // 从模板新建时分配稳定 ID（第 14.8 节）
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: name, Features: dsl.FeaturesAll, Expr: newChecker()})
	if !r.OK() {
		t.Fatalf("%s：%s", name, r.Diagnostics.Errors().Error())
	}
	docs, ds := dsl.Parse(src)
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	m, err := physical.Compile(r.App, physical.Options{Key: name, Content: dsl.Content(docs), Policies: &PolicyCompiler{Engine: newChecker().Engine}})
	if err != nil {
		t.Fatal(err)
	}
	app, err := DataModel(r.App, m, 1, dsl.ExampleAPIGroup, "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	return app
}

var (
	seedActor = uuid.MustParse("01900000-0000-7000-8000-00000000aa01")
	seedDept  = uuid.MustParse("01900000-0000-7000-8000-00000000dd01")
)

// pipelineWriter 按写入管道新建记录（第 7.5 节）：create inputSchema → 默认值 → 汇总取 0 → 公式 → 必填、枚举与 CEL 校验。
type pipelineWriter struct {
	app     *model.App
	calc    *calc.Calc
	schemas map[string]*jsonschema.Schema
	ids     map[string][]uuid.UUID
	calls   map[string]int
	created map[string]int
	recs    map[string]map[string]map[string]any // 对象 → ID → 已写入记录（供跨对象变量取值）
	now     time.Time
}

func newPipelineWriter(t *testing.T, app *model.App, now time.Time) *pipelineWriter {
	w := &pipelineWriter{app: app, calc: calc.New(expr.NewEngine(expr.EngineOptions{}), app.Location()),
		schemas: map[string]*jsonschema.Schema{}, ids: map[string][]uuid.UUID{}, calls: map[string]int{}, created: map[string]int{}, recs: map[string]map[string]map[string]any{}, now: now}
	for _, o := range app.Objects {
		if len(o.CreateInput) == 0 {
			continue
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(o.CreateInput))
		if err != nil {
			t.Fatal(err)
		}
		c := jsonfmt.NewCompiler()
		if err := c.AddResource("urn:"+o.Name, doc); err != nil {
			t.Fatal(err)
		}
		if w.schemas[o.Name], err = c.Compile("urn:" + o.Name); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *pipelineWriter) Create(ctx context.Context, object string, values map[string]any) (uuid.UUID, error) {
	w.calls[object]++
	o := w.app.Object(object)
	if s := w.schemas[object]; s != nil {
		b, _ := json.Marshal(values)
		v, _ := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err := s.Validate(v); err != nil {
			return uuid.Nil, contract.Errorf(contract.CodeValidationFailed, "%v", err)
		}
	}
	rec := map[string]any{}
	for _, f := range o.Fields {
		switch d := f.Default; d {
		case nil:
		case "$today":
			rec[f.Name] = w.now.In(w.app.Location()).Format(time.DateOnly)
		case "$now":
			rec[f.Name] = w.now.UTC().Format(time.RFC3339Nano)
		case "$me":
			rec[f.Name] = seedActor.String()
		case "$my_department":
			rec[f.Name] = seedDept.String()
		default:
			rec[f.Name] = d
		}
		if r := f.Rollup; r != nil && (r.Aggregate == "count" || r.Aggregate == "sum") {
			if f.Type == model.TypeInteger {
				rec[f.Name] = 0
			} else {
				rec[f.Name] = "0"
			}
		}
	}
	for k, v := range values {
		rec[k] = v
	}
	rec["owner_id"] = seedActor.String()
	if sm := o.StateMachine; sm != nil {
		rec[sm.Field] = sm.Initial
	}
	user := &expr.User{ID: seedActor.String()}
	if _, err := w.calc.Formulas(ctx, o, rec, user, w.now); err != nil {
		return uuid.Nil, err
	}
	x := w.cross(o, rec)
	errs := w.calc.ValidateX(ctx, o, rec, nil, true, user, w.now, x)
	if len(errs) == 0 {
		errs = w.calc.Constraints(ctx, o, rec, rec, w.now, x)
	}
	if len(errs) > 0 {
		e := contract.Errorf(contract.CodeValidationFailed, "校验失败：%s", errs[0].Message)
		e.FieldErrors = errs
		return uuid.Nil, e
	}
	id := uuid.Must(uuid.NewV7())
	if w.recs[object] == nil {
		w.recs[object] = map[string]map[string]any{}
	}
	w.recs[object][id.String()] = rec
	w.ids[object] = append(w.ids[object], id)
	w.created[object]++
	return id, nil
}

// cross 按写入管道准备跨对象变量（ADR-062）：同应用 ref 的目标记录、组成父记录；新建时明细为空。
func (w *pipelineWriter) cross(o *model.Object, rec map[string]any) *calc.Cross {
	x := &calc.Cross{Refs: map[string]*model.Object{}, Children: map[string]*model.Object{},
		RefVals: map[string]map[string]any{}, ChildVals: map[string][]map[string]any{}}
	for _, f := range o.Fields {
		if f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp() {
			continue
		}
		if t := w.app.Object(f.Ref.Object); t != nil {
			x.Refs[f.Name] = t
			if id, ok := rec[f.Name].(string); ok && w.recs[t.Name][id] != nil {
				x.RefVals[f.Name] = w.recs[t.Name][id]
			}
		}
	}
	for _, c := range o.Compositions {
		if c.Child != nil {
			x.Children[c.Name] = c.Child
		}
	}
	if rel := o.Parent; rel != nil && rel.Parent != nil {
		x.Parent = rel.Parent
		if id, ok := rec[rel.FK].(string); ok {
			x.ParentVal = w.recs[rel.Parent.Name][id]
		}
	}
	return x
}

func (w *pipelineWriter) Update(context.Context, string, uuid.UUID, map[string]any) error { return nil }

func (w *pipelineWriter) IDs(_ context.Context, object string, limit int) ([]uuid.UUID, error) {
	ids := w.ids[object]
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return append([]uuid.UUID(nil), ids...), nil
}

// templateRecords 换算模板示例数据（与 cmd/zeokeel 的 sampleRecords 相同：'@<_id>' → Ref，相对时间按应用时区换算）。
func templateRecords(t *testing.T, name string, now time.Time, loc *time.Location) map[string][]sample.Record {
	in, err := templates.Samples(name)
	if err != nil {
		t.Fatal(err)
	}
	var conv func(v any) any
	conv = func(v any) any {
		if id, ok := templates.SampleRef(v); ok {
			return sample.Ref(id)
		}
		switch x := v.(type) {
		case []any:
			out := make([]any, len(x))
			for i := range x {
				out[i] = conv(x[i])
			}
			return out
		case string:
			if x == sample.Me {
				return x
			}
		}
		r, err := templates.ResolveSampleValue(v, now, loc)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	out := map[string][]sample.Record{}
	for obj, list := range in {
		for _, s := range list {
			fields := map[string]any{}
			for k, v := range s.Fields {
				fields[k] = conv(v)
			}
			out[obj] = append(out[obj], sample.Record{ID: s.ID, Fields: fields})
		}
	}
	return out
}

func seedEnv(seed uint64, now time.Time) sample.Env {
	return sample.Env{Now: now, Users: []uuid.UUID{seedActor}, Departments: []uuid.UUID{seedDept}, Rand: rand.New(rand.NewPCG(seed, 0x5eed))}
}

// 稳定性测试中偶发失败的三个模板对象（字段间比较规则：月薪上下限、预计到达 / 离开、申请 / 付款日期）：
// 先按模板示例数据 + 生成补齐写入一遍作为引用候选，再用 2000 个固定种子各生成一条记录，
// 每条第一次写入就通过（不依赖重试）。
func TestTemplateFieldOrderRules_Seeds(t *testing.T) {
	if testing.Short() {
		t.Skip("2000 个种子")
	}
	for _, c := range []struct{ tpl, object string }{
		{"recruit", "job_requisition"}, {"visitor", "visit"}, {"expense", "expense_claim"},
	} {
		t.Run(c.tpl+"."+c.object, func(t *testing.T) {
			app := templateDataModel(t, c.tpl)
			now := time.Now()
			w := newPipelineWriter(t, app, now)
			res, err := sample.Run(context.Background(), app, w, templateRecords(t, c.tpl, now, app.Location()), seedEnv(1, now), sample.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for obj, n := range res.Skipped {
				if n != 0 {
					t.Fatalf("%s 跳过 %d 条：%v", obj, n, res.Errors)
				}
			}
			calls := w.calls[c.object]
			for seed := range uint64(2000) {
				res, err := sample.Run(context.Background(), app, w, nil, seedEnv(seed, now), sample.Options{Objects: []string{c.object}, PerObject: 1})
				if err != nil {
					t.Fatal(err)
				}
				if res.Skipped[c.object] != 0 {
					t.Fatalf("种子 %d：%v", seed, res.Errors)
				}
			}
			if n := w.calls[c.object] - calls; n != 2000 {
				t.Fatalf("应一次通过（不靠重试）：2000 条记录写入了 %d 次", n)
			}
		})
	}
}

// 全部内置模板：示例数据 + 生成补齐（每对象 20 条）在若干种子下每条记录第一次写入就通过（e2e 11 的单元级版本）。
func TestTemplateSeedNoSkips(t *testing.T) {
	if testing.Short() {
		t.Skip("全部模板")
	}
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			app := templateDataModel(t, name)
			now := time.Now()
			for seed := range uint64(20) {
				w := newPipelineWriter(t, app, now)
				res, err := sample.Run(context.Background(), app, w, templateRecords(t, name, now, app.Location()), seedEnv(seed, now), sample.Options{})
				if err != nil {
					t.Fatal(err)
				}
				for obj, n := range res.Skipped {
					if n != 0 {
						t.Fatalf("种子 %d：%s 跳过 %d 条：%v", seed, obj, n, res.Errors)
					}
					if w.calls[obj] != w.created[obj] {
						t.Fatalf("种子 %d：%s 应一次通过（不靠重试）：写入 %d 次，成功 %d 条", seed, obj, w.calls[obj], w.created[obj])
					}
				}
			}
		})
	}
}

// recordingWriter 记录写入成功的值。
type recordingWriter struct {
	*pipelineWriter
	recs map[string][]map[string]any
}

func (w *recordingWriter) Create(ctx context.Context, object string, values map[string]any) (uuid.UUID, error) {
	id, err := w.pipelineWriter.Create(ctx, object, values)
	if err == nil {
		w.recs[object] = append(w.recs[object], values)
	}
	return id, err
}

// 全部内置模板的规则生成数据（不含模板示例）在业务上可信：编码为“前缀 + 数字”、资产应用中没有其他领域的文案、
// 初始状态的记录不填写只有后续流转才需要的字段（第 6.20.5 节第 2 条）。
func TestTemplateGeneratedDataPlausible(t *testing.T) {
	codeRe := regexp.MustCompile(`^[A-Z]{1,4}-?\d{2,12}$`)
	banned := []string{"客户", "报价", "价格优惠", "招聘", "餐饮", "差旅"}
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			app := templateDataModel(t, name)
			now := time.Now()
			w := &recordingWriter{newPipelineWriter(t, app, now), map[string][]map[string]any{}}
			if _, err := sample.Run(context.Background(), app, w, nil, seedEnv(3, now), sample.Options{PerObject: 15}); err != nil {
				t.Fatal(err)
			}
			for _, o := range app.Objects {
				later := map[string]bool{}
				if sm := o.StateMachine; sm != nil {
					initial := map[string]bool{}
					for _, tr := range sm.Transitions {
						for _, f := range tr.RequiredFields {
							if tr.AllowsFrom(sm.Initial) {
								initial[f] = true
							} else {
								later[f] = true
							}
						}
					}
					for f := range initial {
						delete(later, f)
					}
					for _, f := range o.Required {
						delete(later, f)
					}
				}
				for _, rec := range w.recs[o.Name] {
					for k, v := range rec {
						s, isStr := v.(string)
						if later[k] {
							t.Errorf("%s.%s：初始状态的记录不应填写后续流转的字段（%v）", o.Name, k, v)
						}
						if !isStr {
							continue
						}
						if (k == "code" || strings.HasSuffix(k, "_no")) && !codeRe.MatchString(s) {
							t.Errorf("%s.%s 应为前缀 + 数字：%q", o.Name, k, s)
						}
						if name == "asset" {
							for _, b := range banned {
								if strings.Contains(s, b) {
									t.Errorf("资产应用 %s.%s 出现其他领域的词“%s”：%q", o.Name, k, b, s)
								}
							}
						}
					}
				}
			}
		})
	}
}
