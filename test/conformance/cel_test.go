// Package conformance 是 CEL 一致性测试（规格第 17.1 节）：同一组用例在 Go（cel-go）与
// JS（cel-js）两端求值结果一致；第 8.6 节 CEL → SQL 子集的翻译在 PG 19 上与 Go 求值一致。
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// minCases 是用例数下限（规格第 17.1 节要求 ≥ 500）。
const minCases = 600

type fieldSpec struct {
	Type      string `yaml:"type"`
	MaxLength int    `yaml:"maxLength"`
	MaxItems  int    `yaml:"maxItems"`
}

type userSpec struct {
	ID                string   `yaml:"id"`
	Roles             []string `yaml:"roles"`
	Departments       []string `yaml:"departments"`
	PrimaryDepartment string   `yaml:"primaryDepartment"`
	Level             int      `yaml:"level"`
	Company           string   `yaml:"company"`
	Companies         []string `yaml:"companies"`
}

type fixtures struct {
	Defaults struct {
		TZ     string   `yaml:"tz"`
		Now    string   `yaml:"now"`
		Env    string   `yaml:"env"`
		Object string   `yaml:"object"`
		User   userSpec `yaml:"user"`
	} `yaml:"defaults"`
	Objects map[string]yaml.MapSlice `yaml:"objects"`
	Org     struct {
		Managers    map[string]string   `yaml:"managers"`
		Departments map[string]string   `yaml:"departments"`
		Members     map[string][]string `yaml:"members"`
	} `yaml:"org"`

	records map[string]*expr.Record
}

type celCase struct {
	Name      string         `yaml:"name"`
	Expr      string         `yaml:"expr"`
	Env       string         `yaml:"env"`
	Object    string         `yaml:"object"`
	Field     string         `yaml:"field"`
	TZ        string         `yaml:"tz"`
	Now       string         `yaml:"now"`
	User      *userSpec      `yaml:"user"`
	Self      any            `yaml:"self"`
	OldSelf   any            `yaml:"oldSelf"`
	Child     map[string]any `yaml:"child"`
	Input     any            `yaml:"input"`
	Vars      map[string]any `yaml:"vars"`
	Expect    map[string]any `yaml:"expect"`
	SQL       string         `yaml:"sql"`
	SQLReject bool           `yaml:"sqlReject"`

	file string
}

func loadFixtures(t *testing.T) *fixtures {
	t.Helper()
	b, err := os.ReadFile("cel/fixtures.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var f fixtures
	if err := yaml.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	f.records = map[string]*expr.Record{}
	for name, node := range f.Objects {
		// 保持字段声明顺序
		rec := &expr.Record{Name: name, Fields: expr.SystemFields()}
		for _, item := range node {
			raw, err := yaml.Marshal(item.Value)
			if err != nil {
				t.Fatal(err)
			}
			var fs fieldSpec
			if err := yaml.Unmarshal(raw, &fs); err != nil {
				t.Fatal(err)
			}
			rec.Fields = append(rec.Fields, expr.Field{Name: fmt.Sprint(item.Key), Type: fs.Type, MaxLength: fs.MaxLength, MaxItems: fs.MaxItems})
		}
		f.records[name] = rec
	}
	return &f
}

func loadCases(t *testing.T) []*celCase {
	t.Helper()
	files, err := filepath.Glob("cel/*.cases.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("没有用例文件：%v", err)
	}
	sch := compileSchema(t)
	var all []*celCase
	seen := map[string]bool{}
	for _, fn := range files {
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		var raw any
		if err := yaml.Unmarshal(b, &raw); err != nil {
			t.Fatalf("%s：%v", fn, err)
		}
		if err := sch.Validate(jsonRoundTrip(t, raw)); err != nil {
			t.Fatalf("%s 不符合 case.schema.json：%v", fn, err)
		}
		var doc struct {
			Cases []*celCase `yaml:"cases"`
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatalf("%s：%v", fn, err)
		}
		for _, c := range doc.Cases {
			if seen[c.Name] {
				t.Fatalf("用例名重复：%s", c.Name)
			}
			seen[c.Name] = true
			c.file = filepath.Base(fn)
			all = append(all, c)
		}
	}
	return all
}

func compileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	b, err := os.ReadFile("cel/case.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("case.schema.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("case.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// jsonRoundTrip 把 YAML 解出的值转换为 JSON 数据模型（供 Schema 校验）。
func jsonRoundTrip(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jsonschema.UnmarshalJSON(strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// ---- 组织关系 ----

type org struct {
	userClosure map[[2]string]int // (ancestor, descendant) → depth
	deptClosure map[[2]string]int
	members     map[string][]string
}

func newOrg(f *fixtures) *org {
	o := &org{userClosure: map[[2]string]int{}, deptClosure: map[[2]string]int{}, members: f.Org.Members}
	users := map[string]bool{}
	for u, m := range f.Org.Managers {
		users[u], users[m] = true, true
	}
	for u := range f.Org.Members {
		users[u] = true
	}
	for u := range users {
		o.userClosure[[2]string{u, u}] = 0
		for d, cur := 1, f.Org.Managers[u]; cur != ""; d, cur = d+1, f.Org.Managers[cur] {
			o.userClosure[[2]string{cur, u}] = d
		}
	}
	for dpt := range f.Org.Departments {
		o.deptClosure[[2]string{dpt, dpt}] = 0
		for d, cur := 1, f.Org.Departments[dpt]; cur != ""; d, cur = d+1, f.Org.Departments[cur] {
			o.deptClosure[[2]string{cur, dpt}] = d
		}
	}
	return o
}

func (o *org) IsSubordinateOf(_ context.Context, u, m string) (bool, error) {
	d, ok := o.userClosure[[2]string{m, u}]
	return ok && d > 0, nil
}

func (o *org) DeptUnder(_ context.Context, dept, ancestor string) (bool, error) {
	_, ok := o.deptClosure[[2]string{ancestor, dept}]
	return ok, nil
}

func (o *org) InDepartment(_ context.Context, u, dept string) (bool, error) {
	for _, ud := range o.members[u] {
		if _, ok := o.deptClosure[[2]string{dept, ud}]; ok {
			return true, nil
		}
	}
	return false, nil
}

// ---- 求值 ----

var engine = expr.NewEngine(expr.EngineOptions{})

type prepared struct {
	c    *celCase
	rec  *expr.Record
	loc  *time.Location
	now  time.Time
	prog *expr.Program
	act  expr.Activation
	cerr error
}

func prepare(t *testing.T, f *fixtures, o *org, c *celCase) *prepared {
	t.Helper()
	p := &prepared{c: c}
	envName := or(c.Env, f.Defaults.Env)
	objName := or(c.Object, f.Defaults.Object)
	p.rec = f.records[objName]
	if p.rec == nil {
		t.Fatalf("未知对象 %s", objName)
	}
	var err error
	if p.loc, err = time.LoadLocation(or(c.TZ, f.Defaults.TZ)); err != nil {
		t.Fatal(err)
	}
	if p.now, err = time.Parse(time.RFC3339Nano, or(c.Now, f.Defaults.Now)); err != nil {
		t.Fatal(err)
	}
	var d expr.Decls
	var fieldSpec *expr.Field
	switch envName {
	case "record":
		d = expr.FormulaDecls(p.rec)
	case "condition":
		d = expr.ConditionDecls(p.rec)
	case "rule":
		d = expr.RecordRuleDecls(p.rec, expr.OldSelfPlain)
	case "ruleOptional":
		d = expr.RecordRuleDecls(p.rec, expr.OldSelfOptional)
	case "field", "fieldOptional":
		for _, x := range p.rec.Fields {
			if x.Name == c.Field {
				fieldSpec = &x
			}
		}
		if fieldSpec == nil {
			t.Fatalf("未知字段 %s", c.Field)
		}
		mode := expr.OldSelfPlain
		if envName == "fieldOptional" {
			mode = expr.OldSelfOptional
		}
		d = expr.FieldRuleDecls(*fieldSpec, mode)
	case "rollup":
		d = expr.RollupFilterDecls(p.rec)
	case "dyn":
		d = expr.Decls{DynSelf: true}
	case "workflow":
		d = expr.WorkflowDecls()
	default:
		t.Fatalf("未知 env %s", envName)
	}
	env, err := engine.Env(d, p.loc)
	if err != nil {
		t.Fatal(err)
	}
	p.prog, p.cerr = env.Compile(c.Expr, expr.AnyResult)

	u := f.Defaults.User
	if c.User != nil {
		u = *c.User
	}
	p.act = expr.Activation{
		User: &expr.User{ID: u.ID, Roles: u.Roles, Departments: u.Departments, PrimaryDepartment: u.PrimaryDepartment, Level: u.Level,
			Company: u.Company, Companies: u.Companies},
		Now: p.now, Input: normalizeYAML(c.Input), Org: o,
	}
	if c.Vars != nil {
		p.act.Vars = normalizeYAML(c.Vars).(map[string]any)
	}
	conv := func(v any) any {
		if v == nil {
			return nil
		}
		v = normalizeYAML(v)
		if fieldSpec != nil {
			fv, err := expr.FieldValue(*fieldSpec, v, p.loc)
			if err != nil {
				t.Fatal(err)
			}
			return fv
		}
		if envName == "dyn" {
			return v
		}
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("记录值必须是对象：%v", v)
		}
		rv, err := p.rec.Value(m, p.loc)
		if err != nil {
			t.Fatal(err)
		}
		return rv
	}
	p.act.Self = conv(c.Self)
	if p.act.Self == nil && fieldSpec == nil && envName != "workflow" && envName != "rollup" {
		p.act.Self = map[string]any{}
	}
	p.act.OldSelf = conv(c.OldSelf)
	if c.Child != nil || envName == "rollup" {
		cv := conv(c.Child)
		if cv == nil {
			cv = map[string]any{}
		}
		p.act.Child = cv.(map[string]any)
	}
	return p
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// normalizeYAML 把 YAML 解码出的值规范化：各种整数类型一律转为 int64（超出 int64
// 范围的无符号数保留 uint64），浮点转为 float64，map / list 递归处理。
// 输入变量、记录字段值与期望值都须经过它，使用例语义不依赖 YAML 库的解码细节。
func normalizeYAML(v any) any {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int8:
		return int64(x)
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case uint:
		return normalizeUint(uint64(x))
	case uint8:
		return int64(x)
	case uint16:
		return int64(x)
	case uint32:
		return int64(x)
	case uint64:
		return normalizeUint(x)
	case float32:
		return float64(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = normalizeYAML(e)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[fmt.Sprint(k)] = normalizeYAML(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalizeYAML(e)
		}
		return out
	}
	return v
}

func normalizeUint(n uint64) any {
	if n > math.MaxInt64 {
		return n
	}
	return int64(n)
}

// typed 把期望值（单键带类型对象）转换为 Go 值。
func typed(t *testing.T, m map[string]any) any {
	t.Helper()
	m = normalizeYAML(m).(map[string]any)
	if len(m) != 1 {
		t.Fatalf("期望值必须恰好一个键：%v", m)
	}
	for k, v := range m {
		switch k {
		case "bool":
			return v.(bool)
		case "int":
			return toInt64(t, v)
		case "double":
			switch n := v.(type) {
			case float64:
				return n
			default:
				return float64(toInt64(t, n))
			}
		case "string":
			return v.(string)
		case "timestamp":
			ts, err := time.Parse(time.RFC3339Nano, v.(string))
			if err != nil {
				t.Fatal(err)
			}
			return ts
		case "null":
			return nil
		case "list":
			var out []any
			for _, e := range v.([]any) {
				out = append(out, typed(t, e.(map[string]any)))
			}
			if out == nil {
				out = []any{}
			}
			return out
		case "map":
			out := map[string]any{}
			for mk, e := range v.(map[string]any) {
				out[mk] = typed(t, e.(map[string]any))
			}
			return out
		}
	}
	t.Fatalf("无法识别的期望值：%v", m)
	return nil
}

func equal(a, b any) bool {
	switch x := a.(type) {
	case time.Time:
		y, ok := b.(time.Time)
		return ok && x.Equal(y)
	case float64:
		y, ok := b.(float64)
		return ok && (x == y || (math.IsNaN(x) && math.IsNaN(y)))
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equal(x[i], y[i]) {
				return false
			}
		}
		return true
	case []string:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k := range x {
			if !equal(x[k], y[k]) {
				return false
			}
		}
		return true
	}
	return a == b
}

// eval 求值；返回 (值, 是否出错)。
func (p *prepared) eval() (any, error) {
	return p.prog.Eval(context.Background(), p.act)
}

func TestCELConformance(t *testing.T) {
	f := loadFixtures(t)
	o := newOrg(f)
	cases := loadCases(t)
	if len(cases) < minCases {
		t.Fatalf("用例数 %d 少于 %d", len(cases), minCases)
	}
	stats := map[string]int{}
	for _, c := range cases {
		t.Run(c.file+"/"+c.Name, func(t *testing.T) {
			p := prepare(t, f, o, c)
			if e, ok := c.Expect["error"]; ok {
				stats["error"]++
				switch e {
				case "compile":
					var ce *expr.CompileError
					if !errors.As(p.cerr, &ce) {
						t.Fatalf("期望编译错误，得到 %v", p.cerr)
					}
					return
				case "eval":
					if p.cerr != nil {
						t.Fatalf("编译：%v", p.cerr)
					}
					if v, err := p.eval(); err == nil {
						t.Fatalf("期望求值错误，得到 %#v", v)
					}
				}
			} else {
				if p.cerr != nil {
					t.Fatalf("编译：%v", p.cerr)
				}
				want := typed(t, c.Expect)
				got, err := p.eval()
				if err != nil {
					t.Fatalf("求值：%v", err)
				}
				if !equal(got, want) {
					t.Fatalf("结果 %#v，期望 %#v", got, want)
				}
			}
			if c.SQL != "" {
				stats["sql"]++
				_, err := sqlgen.Translate(p.prog, sqlOptions(c.SQL, p, false))
				if c.SQLReject {
					var ce *expr.CompileError
					if !errors.As(err, &ce) {
						t.Fatalf("期望翻译被拒绝，得到 %v", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("翻译：%v", err)
				}
			}
		})
	}
	t.Logf("用例 %d 条，其中期望出错 %d 条，涉及 SQL %d 条", len(cases), stats["error"], stats["sql"])
}

func sqlOptions(mode string, p *prepared, rls bool) sqlgen.Options {
	o := sqlgen.Options{
		AppKey:   "conf",
		TimeZone: p.loc.String(),
		Columns: func(f string) (sqlgen.Column, bool) {
			for _, x := range p.rec.Fields {
				if x.Name == f {
					return sqlgen.Column{Name: x.Name, Type: x.Type}, true
				}
			}
			return sqlgen.Column{}, false
		},
	}
	switch mode {
	case "row":
		o.Mode = sqlgen.RowFilter
		if rls {
			o.Inline = true // RLS 策略：内联字面量 + 会话变量
		} else {
			o.Alias = "t"
			u := p.act.User
			o.User = &sqlgen.UserValues{ID: u.ID, DeptIDs: u.Departments}
		}
	case "rollup":
		o.Mode = sqlgen.RollupFilter
		o.Alias = "c"
		o.Inline = true
	case "using":
		o.Mode = sqlgen.Using
		o.Inline = true
	}
	return o
}

// sortedKeys 用于稳定输出。
func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// toInt64 把 YAML 解码出的各种整数类型统一为 int64。
func toInt64(t *testing.T, v any) int64 {
	t.Helper()
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case uint64:
		if n > math.MaxInt64 {
			t.Fatalf("整数超出 int64：%d", n)
		}
		return int64(n)
	}
	t.Fatalf("不是整数：%T %v", v, v)
	return 0
}
