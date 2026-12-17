package templates

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

const sampleUser = "0193a5c0-0000-7000-8000-0000000000aa" // 测试中 "$me" 的取值

// sampleUUID 是示例 ID 对应的确定性 UUID（测试中代替真实记录 ID）。
func sampleUUID(id string) string {
	h := sha256.Sum256([]byte(id))
	u, _ := uuid.FromBytes(h[:16])
	return u.String()
}

// nonPortable 是示例数据中不能写死值的逻辑类型（ID 不可跨部署移植）：人员只能写 "$me"，部门、附件不写。
var nonPortable = map[dsl.LogicalType]bool{dsl.TypeDepartment: true, dsl.TypeFile: true, dsl.TypeMultifile: true,
	dsl.TypeMultiuser: true}

// TestSamples：每个对象有 10–30 条示例记录（第 14.8.2 节、第 18 章 WP9）；_id 模板内唯一；
// 只写可写字段（不写计算字段、自动编号、状态字段、系统列）；引用 "@<_id>" 指向目标对象的示例记录；
// 换算相对时间后通过 create 的 inputSchema（含必填）；按写入管道的顺序（默认值 → 计算字段）求值后
// 满足对象与字段的 CEL 校验规则（新建时执行的规则）。真实写入在 test/e2e 中验证。
func TestSamples(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	checkAllSamples(t, time.Now(), loc)
}

// TestSamplesStableOverTime：示例数据只能用相对时间（$today±N、$now±N），不能写死日期；在一天中的不同时刻
// （零点刚过、午夜前，$now±Nh 跨日）以及若干年后，示例数据仍满足 create 的 inputSchema 与新建时的校验规则
// （例如 "不能早于今天"、"不晚于现在"、字段间先后）。
func TestSamplesStableOverTime(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	y, m, d := time.Now().In(loc).Date()
	for _, now := range []time.Time{
		time.Date(y, m, d, 0, 1, 0, 0, loc),
		time.Date(y, m, d, 23, 59, 0, 0, loc),
		time.Date(y+1, 2, 28, 23, 30, 0, 0, loc),
		time.Date(y+3, 12, 31, 0, 5, 0, 0, loc),
		time.Date(y+10, 6, 15, 12, 0, 0, 0, loc),
	} {
		t.Run(now.Format("2006-01-02T15:04"), func(t *testing.T) { checkAllSamples(t, now, loc) })
	}
	// 写死的日期会随时间失效：示例中的日期时间值只能是相对写法。
	abs := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
	for _, name := range Names() {
		samples, err := Samples(name)
		if err != nil {
			t.Fatal(err)
		}
		for obj, recs := range samples {
			for i, r := range recs {
				for k, v := range r.Fields {
					if _, ok := v.(time.Time); ok {
						t.Errorf("%s/%s[%d].%s = %v：日期应写为 $today±N 或 $now±N", name, obj, i, k, v)
					}
					if s, ok := v.(string); ok && abs.MatchString(s) {
						t.Errorf("%s/%s[%d].%s = %q：日期应写为 $today±N 或 $now±N", name, obj, i, k, s)
					}
				}
			}
		}
	}
}

func checkAllSamples(t *testing.T, now time.Time, loc *time.Location) {
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			app := mustApp(t, name)
			samples, err := Samples(name)
			if err != nil {
				t.Fatal(err)
			}
			owner := map[string]string{} // _id → 对象名
			for obj, recs := range samples {
				if app.Object(obj) == nil {
					t.Errorf("samples/%s.yaml：没有对象 %s", obj, obj)
				}
				for _, r := range recs {
					if r.ID == "" {
						continue
					}
					if prev, dup := owner[r.ID]; dup {
						t.Errorf("_id %q 重复（%s 与 %s）", r.ID, prev, obj)
					}
					owner[r.ID] = obj
				}
			}
			for _, o := range app.Objects {
				recs := samples[o.Metadata.Name]
				if len(recs) < 10 || len(recs) > 30 {
					t.Errorf("对象 %s 有 %d 条示例记录，应为 10–30 条", o.Metadata.Name, len(recs))
				}
				for i, r := range recs {
					checkSample(t, fmt.Sprintf("%s[%d]", o.Metadata.Name, i), o, r, owner, now, loc)
				}
			}
		})
	}
}

func checkSample(t *testing.T, where string, o *dsl.Object, r Sample, owner map[string]string, now time.Time, loc *time.Location) {
	t.Helper()
	var stateField string
	if o.Spec.StateMachine != nil {
		stateField = o.Spec.StateMachine.Field
	}
	rec := map[string]any{}
	for k, v := range r.Fields {
		f := o.Field(k)
		if f == nil {
			t.Errorf("%s：没有字段 %s", where, k)
			continue
		}
		lt, _ := f.LogicalType()
		switch {
		case f.ReadOnly != nil && *f.ReadOnly, k == stateField:
			t.Errorf("%s：不能写只读字段或状态字段 %s", where, k)
			continue
		case nonPortable[lt]:
			t.Errorf("%s：示例数据不能写 %s 类型的字段 %s", where, lt, k)
			continue
		case lt == dsl.TypeUser:
			if v != "$me" {
				t.Errorf("%s：人员字段 %s 只能写 \"$me\"", where, k)
			}
			rec[k] = sampleUser
			continue
		case lt == dsl.TypeRef || lt == dsl.TypeMultiref:
			ids := []any{v}
			if l, ok := v.([]any); ok {
				ids = l
			}
			var out []any
			for _, x := range ids {
				id, ok := SampleRef(x)
				if !ok || f.XRef == nil || owner[id] != f.XRef.Object {
					t.Errorf("%s：引用 %s = %v 应为 \"@<%s 的示例 _id>\"", where, k, x, refTarget(f))
				}
				out = append(out, sampleUUID(id))
			}
			if lt == dsl.TypeRef {
				rec[k] = out[0]
			} else {
				rec[k] = out
			}
			continue
		}
		rv, err := ResolveSampleValue(v, now, loc)
		if err != nil {
			t.Errorf("%s.%s: %v", where, k, err)
			continue
		}
		rec[k] = rv
	}
	// create 的 inputSchema（含必填与各字段约束）。
	in, err := dsl.CreateInputSchema(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	withDefaults := map[string]any{}
	for k, v := range rec {
		withDefaults[k] = v
	}
	for _, p := range o.Spec.Schema.Properties {
		if _, ok := withDefaults[p.Name]; ok || p.Schema.Default == nil {
			continue
		}
		switch d := p.Schema.Default.(type) {
		case string:
			switch d {
			case "$me":
				withDefaults[p.Name] = sampleUser
			case "$my_department":
				withDefaults[p.Name] = sampleUUID("dept")
			default:
				v, err := ResolveSampleValue(d, now, loc)
				if err != nil {
					t.Fatal(err)
				}
				withDefaults[p.Name] = v
			}
		default:
			withDefaults[p.Name] = d
		}
	}
	c := jsonfmt.NewCompiler()
	var doc any
	_ = json.Unmarshal(in.JSON, &doc)
	if err := c.AddResource("create.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("create.json")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(withDefaults)
	inst, _ := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err := sch.Validate(inst); err != nil {
		t.Errorf("%s：不符合 create 的 inputSchema：%v", where, err)
		return
	}
	checkSampleRules(t, where, o, withDefaults, now, loc)
}

func refTarget(f *dsl.Schema) string {
	if f.XRef == nil {
		return "?"
	}
	return f.XRef.Object
}

// checkSampleRules 模拟写入管道第 7–10 步：汇总字段 count / sum 取 0，公式按依赖反复求值至稳定，然后执行新建时的
// 校验规则（不引用 oldSelf、when 不为 update）。
func checkSampleRules(t *testing.T, where string, o *dsl.Object, raw map[string]any, now time.Time, loc *time.Location) {
	t.Helper()
	rd := sampleRecord(o)
	vals := map[string]any{}
	for k, v := range raw {
		vals[k] = v
	}
	for _, p := range o.Spec.Schema.Properties {
		if r := p.Schema.XRollup; r != nil && (r.Aggregate == "count" || r.Aggregate == "sum") {
			lt, _ := p.Schema.LogicalType()
			if lt == dsl.TypeInteger || p.Schema.Type == "integer" {
				vals[p.Name] = 0
			} else {
				vals[p.Name] = "0"
			}
		}
	}
	vals["created_at"] = now.Format(time.RFC3339)
	vals["updated_at"] = now.Format(time.RFC3339)
	vals["created_by"] = sampleUser
	vals["owner_id"] = sampleUser
	self, err := rd.Value(vals, loc)
	if err != nil {
		t.Errorf("%s：%v", where, err)
		return
	}
	ctx := context.Background()
	act := func() expr.Activation {
		return expr.Activation{Self: self, Now: now, User: &expr.User{ID: sampleUser}}
	}
	formulaEnv, err := engine.Env(expr.FormulaDecls(rd), loc)
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		for _, p := range o.Spec.Schema.Properties {
			if p.Schema.XFormula == "" {
				continue
			}
			prog, err := formulaEnv.Compile(p.Schema.XFormula, expr.AnyResult)
			if err != nil {
				t.Fatal(err)
			}
			v, err := prog.Eval(ctx, act())
			if err != nil {
				delete(self, p.Name) // 依赖的公式尚未求出，下一轮再试；最终仍出错时写 NULL（第 7.6 节）
				continue
			}
			self[p.Name] = v
		}
	}
	ruleEnv, err := engine.Env(expr.RecordRuleDecls(rd, expr.OldSelfNone), loc)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range o.Spec.Schema.XValidations {
		// 跨对象规则（ref / parent / children，ADR-062）只在服务端写入时求值，真实写入在 test/e2e 中验证
		if rule.When == "update" || strings.Contains(rule.Rule, "oldSelf") || crossObjectRule.MatchString(rule.Rule) {
			continue
		}
		prog, err := ruleEnv.Compile(rule.Rule, expr.BoolResult)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := prog.EvalBool(ctx, act()); err != nil || !ok {
			t.Errorf("%s：不满足校验规则 %q（%s）%v", where, rule.Rule, rule.Message, err)
		}
	}
	// 字段级规则：只在字段有值时执行。
	for _, p := range o.Spec.Schema.Properties {
		v, has := self[p.Name]
		if !has || len(p.Schema.XValidations) == 0 {
			continue
		}
		lt, _ := p.Schema.LogicalType()
		ft, ok := celLogical[dsl.LogicalTypes[lt].CELType]
		if !ok {
			continue
		}
		env, err := engine.Env(expr.Decls{SelfField: &expr.Field{Name: "self", Type: ft}}, loc)
		if err != nil {
			t.Fatal(err)
		}
		for _, rule := range p.Schema.XValidations {
			if rule.When == "update" || strings.Contains(rule.Rule, "oldSelf") {
				continue
			}
			prog, err := env.Compile(rule.Rule, expr.BoolResult)
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := prog.EvalBool(ctx, expr.Activation{Self: v, Now: now}); err != nil || !ok {
				t.Errorf("%s.%s：不满足字段规则 %q（%s）", where, p.Name, rule.Rule, rule.Message)
			}
		}
	}
}

var crossObjectRule = regexp.MustCompile(`\b(ref|parent|children)\.`)

// TestSampleOrder：示例数据之间的引用不成环（按依赖顺序写入，第 6.20.5 节第 2 条）。
func TestSampleOrder(t *testing.T) {
	for _, name := range Names() {
		app := mustApp(t, name)
		if _, err := SampleObjectOrder(app); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// SampleObjectOrder 返回写入示例数据的对象顺序：被引用的对象在前（只看必填引用以外也计入）。
func SampleObjectOrder(app *dsl.App) ([]string, error) {
	deps := map[string][]string{}
	var names []string
	for _, o := range app.Objects {
		names = append(names, o.Metadata.Name)
		for _, p := range o.Spec.Schema.Properties {
			if p.Schema.XRef != nil && p.Schema.XRef.Object != o.Metadata.Name {
				deps[o.Metadata.Name] = append(deps[o.Metadata.Name], p.Schema.XRef.Object)
			}
		}
	}
	sort.Strings(names)
	var out []string
	state := map[string]int{}
	var visit func(n string) error
	visit = func(n string) error {
		switch state[n] {
		case 1:
			return fmt.Errorf("对象引用成环：%s", n)
		case 2:
			return nil
		}
		state[n] = 1
		for _, d := range deps[n] {
			if err := visit(d); err != nil {
				return err
			}
		}
		state[n] = 2
		out = append(out, n)
		return nil
	}
	for _, n := range names {
		if err := visit(n); err != nil {
			return nil, err
		}
	}
	if !slices.Equal(sortedCopy(out), names) {
		return nil, fmt.Errorf("排序结果不完整")
	}
	return out, nil
}

// sampleRecord 按逻辑类型声明 self（date 与 datetime 区分），用于对示例数据求值。
func sampleRecord(o *dsl.Object) *expr.Record {
	sys := map[string]string{}
	for _, f := range expr.SystemFields() {
		sys[f.Name] = f.Type
	}
	fields := dsl.RecordFields(o)
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	r := &expr.Record{Name: "self"}
	for _, n := range names {
		f := fields[n]
		lt, ok := sys[n]
		if !ok {
			lt = f.Logical
		}
		if lt == "" {
			continue
		}
		r.Fields = append(r.Fields, expr.Field{Name: n, Type: lt, MaxLength: f.MaxLength, MaxItems: f.MaxItems})
	}
	return r
}
