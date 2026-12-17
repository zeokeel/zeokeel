package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/zeokeel/zeokeel/internal/expr"
)

// 评测集（第 14.4 节、第 17.4 节夜间任务）：每个用例包含初始 DSL、需求描述与对结果 DSL 的断言。
// 夜间任务在临时应用中发布初始 DSL，以需求调用助手，再取回草稿（dsl.draft.get）执行 CheckAssertions；
// 草稿须通过 dsl.draft.validate（Expect.Valid）。

// EvalCategories 是评测集必须覆盖的类别（第 14.4 节）。
var EvalCategories = []string{"field", "enum", "validation", "formula", "rollup", "state_machine", "approval", "automation", "role", "view"}

// ResourceRef 标识一个 DSL 资源。
type ResourceRef struct {
	Kind string `yaml:"kind" json:"kind"`
	Name string `yaml:"name" json:"name"`
}

// Assertion 是对结果 DSL 的一条断言。Type：
//   - resource：资源 Kind/Name 存在（Absent 时不存在）
//   - field：对象 Object 中按 Name 或 TitleContains 找到字段；可检查 LogicalType、Required、Enum（取值包含）、Absent
//   - path：资源 Kind/Name 中路径 Path 的值：Equals、Contains（列表元素或子串）、Exists；
//     路径以点分隔，段可带选择器 key[0] 或 key[name=win]
//   - transition：对象 Object 的状态机中按 Name 或 TitleContains 找到流转；可检查 From（包含）、To
//   - rules：对象 Object 的记录级校验规则（CEL，不含 oldSelf 的规则）在样例 Sample 上 Expect = pass（全部为 true）或 fail
//   - formula：对象 Object 中字段的公式在样例 Sample 上求值等于 Equals
//   - approval：存在 spec.object = Object 的 Approval
//   - complete_app：完整应用（每个对象有 Form 与 table 视图、至少一个非 admin 角色、Navigation 覆盖全部对象）
type Assertion struct {
	Type          string         `yaml:"type"`
	Kind          string         `yaml:"kind,omitempty"`
	Name          string         `yaml:"name,omitempty"`
	Object        string         `yaml:"object,omitempty"`
	TitleContains string         `yaml:"titleContains,omitempty"`
	LogicalType   string         `yaml:"logicalType,omitempty"`
	Required      *bool          `yaml:"required,omitempty"`
	Enum          []string       `yaml:"enum,omitempty"`
	Absent        bool           `yaml:"absent,omitempty"`
	Path          string         `yaml:"path,omitempty"`
	Equals        any            `yaml:"equals,omitempty"`
	Contains      any            `yaml:"contains,omitempty"`
	Exists        *bool          `yaml:"exists,omitempty"`
	From          []string       `yaml:"from,omitempty"`
	To            string         `yaml:"to,omitempty"`
	Sample        map[string]any `yaml:"sample,omitempty"`
	Expect        string         `yaml:"expect,omitempty"`
}

// EvalReference 是用例的参考答案（资源级补丁）：新增或修改的资源全文与删除的资源。
type EvalReference struct {
	Resources string        `yaml:"resources"`
	Removed   []ResourceRef `yaml:"removed,omitempty"`
}

// EvalCase 是一个评测用例。
type EvalCase struct {
	Name           string `yaml:"name"`
	Category       string `yaml:"category"`
	Request        string `yaml:"request"`
	Initial        string `yaml:"initial"` // 相对用例目录的多文档 YAML 文件
	AllowDataQuery bool   `yaml:"allowDataQuery,omitempty"`
	Expect         struct {
		Valid      bool        `yaml:"valid"`
		Assertions []Assertion `yaml:"assertions"`
	} `yaml:"expect"`
	Reference *EvalReference `yaml:"reference,omitempty"`

	InitialSource string `yaml:"-"`
	File          string `yaml:"-"`
}

// LoadEvalCases 读取目录下（不含子目录）的全部 *.yaml 用例，按文件名排序。
func LoadEvalCases(dir string) ([]*EvalCase, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	valid := map[string]bool{}
	for _, c := range EvalCategories {
		valid[c] = true
	}
	var out []*EvalCase
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		c := &EvalCase{File: f}
		if err := yaml.Unmarshal(b, c); err != nil {
			return nil, fmt.Errorf("评测用例 %s: %w", f, err)
		}
		switch {
		case c.Name == "" || c.Request == "":
			return nil, fmt.Errorf("评测用例 %s 缺少 name 或 request", f)
		case !valid[c.Category]:
			return nil, fmt.Errorf("评测用例 %s 的类别 %q 无效", f, c.Category)
		case len(c.Expect.Assertions) == 0:
			return nil, fmt.Errorf("评测用例 %s 没有断言", f)
		case c.Initial == "":
			return nil, fmt.Errorf("评测用例 %s 缺少 initial", f)
		}
		src, err := os.ReadFile(filepath.Join(dir, c.Initial))
		if err != nil {
			return nil, fmt.Errorf("评测用例 %s 的初始 DSL: %w", f, err)
		}
		c.InitialSource = string(src)
		out = append(out, c)
	}
	return out, nil
}

// ReferenceResources 返回初始 DSL 应用参考答案后的资源集。
func (c *EvalCase) ReferenceResources() (Resources, error) {
	if c.Reference == nil {
		return nil, fmt.Errorf("评测用例 %s 没有参考答案", c.Name)
	}
	r, err := ParseDSL(c.InitialSource)
	if err != nil {
		return nil, err
	}
	return r.Apply(c.Reference.Resources, c.Reference.Removed)
}

// Resources 是按 kind/name 索引的 DSL 资源（值为 JSON 归一化后的 map）。
type Resources map[string]map[string]any

func resKey(kind, name string) string { return kind + "/" + name }

// Get 返回资源；不存在时返回 nil。
func (r Resources) Get(kind, name string) map[string]any { return r[resKey(kind, name)] }

// ParseDSL 解析多文档 YAML DSL。
func ParseDSL(source string) (Resources, error) {
	out := Resources{}
	dec := yaml.NewDecoder(strings.NewReader(source))
	for {
		var doc any
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("解析 DSL: %w", err)
		}
		if doc == nil {
			continue
		}
		m, ok := normalize(doc).(map[string]any)
		if !ok {
			return nil, errors.New("DSL 文档必须是对象")
		}
		kind, _ := m["kind"].(string)
		meta, _ := m["metadata"].(map[string]any)
		name, _ := meta["name"].(string)
		if kind == "" || name == "" {
			return nil, errors.New("DSL 文档缺少 kind 或 metadata.name")
		}
		out[resKey(kind, name)] = m
	}
	return out, nil
}

// Apply 返回应用资源级补丁后的新资源集（原资源集不变）。
func (r Resources) Apply(patch string, removed []ResourceRef) (Resources, error) {
	out := Resources{}
	for k, v := range r {
		out[k] = v
	}
	for _, ref := range removed {
		k := resKey(ref.Kind, ref.Name)
		if _, ok := out[k]; !ok {
			return nil, fmt.Errorf("要删除的资源 %s 不存在", k)
		}
		delete(out, k)
	}
	add, err := ParseDSL(patch)
	if err != nil {
		return nil, err
	}
	for k, v := range add {
		out[k] = v
	}
	return out, nil
}

// normalize 经 JSON 往返把 YAML 值归一化（数字为 float64、键为字符串）。
func normalize(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	return out
}

// CheckAssertions 执行断言，返回全部失败说明（为空表示通过）。
func CheckAssertions(r Resources, as []Assertion) []string {
	var fails []string
	for i, a := range as {
		if err := checkOne(r, a); err != nil {
			fails = append(fails, fmt.Sprintf("断言 %d（%s）：%v", i+1, a.Type, err))
		}
	}
	return fails
}

func checkOne(r Resources, a Assertion) error {
	switch a.Type {
	case "resource":
		got := r.Get(a.Kind, a.Name) != nil
		if got == a.Absent {
			return fmt.Errorf("资源 %s/%s 存在 = %v", a.Kind, a.Name, got)
		}
		return nil
	case "field":
		return checkField(r, a)
	case "path":
		return checkPath(r, a)
	case "transition":
		return checkTransition(r, a)
	case "rules":
		return checkRules(r, a)
	case "formula":
		return checkFormula(r, a)
	case "complete_app":
		return checkCompleteApp(r)
	case "approval":
		for k, res := range r {
			if strings.HasPrefix(k, "Approval/") && dig(res, "spec", "object") == a.Object {
				return nil
			}
		}
		return fmt.Errorf("没有对象 %s 的审批", a.Object)
	}
	return fmt.Errorf("未知断言类型 %q", a.Type)
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func object(r Resources, name string) (map[string]any, error) {
	o := r.Get("Object", name)
	if o == nil {
		return nil, fmt.Errorf("对象 %s 不存在", name)
	}
	return o, nil
}

// findField 按名称或标题片段查找字段。
func findField(o map[string]any, name, title string) (string, map[string]any) {
	props, _ := dig(o, "spec", "schema", "properties").(map[string]any)
	if name != "" {
		p, _ := props[name].(map[string]any)
		if p == nil {
			return "", nil
		}
		return name, p
	}
	names := make([]string, 0, len(props))
	for n := range props {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p, _ := props[n].(map[string]any)
		if t, _ := p["title"].(string); title != "" && strings.Contains(t, title) {
			return n, p
		}
	}
	return "", nil
}

// logicalType 按第 5.5.4 节由 Schema 推导字段的逻辑类型。
func logicalType(p map[string]any) string {
	if t, ok := p["x-zeokeel-type"].(string); ok {
		return t
	}
	hasEnum := func(m map[string]any) bool { return m["oneOf"] != nil || m["enum"] != nil }
	switch p["type"] {
	case "string":
		switch p["format"] {
		case "date":
			return "date"
		case "date-time":
			return "datetime"
		}
		if hasEnum(p) {
			return "enum"
		}
		return "text"
	case "integer":
		return "integer"
	case "number":
		return "decimal"
	case "boolean":
		return "boolean"
	case "array":
		if items, _ := p["items"].(map[string]any); items != nil && hasEnum(items) {
			return "multienum"
		}
	}
	return "json"
}

func enumValues(p map[string]any) []string {
	if items, ok := p["items"].(map[string]any); ok && p["type"] == "array" {
		p = items
	}
	var out []string
	if list, ok := p["oneOf"].([]any); ok {
		for _, e := range list {
			if s, ok := dig(e, "const").(string); ok {
				out = append(out, s)
			}
		}
	}
	if list, ok := p["enum"].([]any); ok {
		for _, e := range list {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func containsAll(have []string, want []string) []string {
	set := map[string]bool{}
	for _, h := range have {
		set[h] = true
	}
	var missing []string
	for _, w := range want {
		if !set[w] {
			missing = append(missing, w)
		}
	}
	return missing
}

func checkField(r Resources, a Assertion) error {
	o, err := object(r, a.Object)
	if err != nil {
		return err
	}
	if a.Name == "" && a.TitleContains == "" {
		return errors.New("field 断言需要 name 或 titleContains")
	}
	name, p := findField(o, a.Name, a.TitleContains)
	if a.Absent {
		if p != nil {
			return fmt.Errorf("字段 %s 不应存在", name)
		}
		return nil
	}
	if p == nil {
		return fmt.Errorf("对象 %s 中找不到字段（name=%q titleContains=%q）", a.Object, a.Name, a.TitleContains)
	}
	if a.LogicalType != "" && logicalType(p) != a.LogicalType {
		return fmt.Errorf("字段 %s 的类型为 %s，期望 %s", name, logicalType(p), a.LogicalType)
	}
	if a.Required != nil {
		req := false
		if list, ok := dig(o, "spec", "schema", "required").([]any); ok {
			for _, x := range list {
				req = req || x == name
			}
		}
		if req != *a.Required {
			return fmt.Errorf("字段 %s 必填 = %v，期望 %v", name, req, *a.Required)
		}
	}
	if missing := containsAll(enumValues(p), a.Enum); len(missing) > 0 {
		return fmt.Errorf("字段 %s 缺少取值 %v", name, missing)
	}
	return nil
}

// walkPath 按路径取值。
func walkPath(v any, path string) (any, bool) {
	for _, seg := range strings.Split(path, ".") {
		key, sel, hasSel := strings.Cut(seg, "[")
		if key != "" {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, false
			}
			if v, ok = m[key]; !ok {
				return nil, false
			}
		}
		if !hasSel {
			continue
		}
		sel = strings.TrimSuffix(sel, "]")
		list, ok := v.([]any)
		if !ok {
			return nil, false
		}
		if i, err := strconv.Atoi(sel); err == nil {
			if i < 0 || i >= len(list) {
				return nil, false
			}
			v = list[i]
			continue
		}
		k, want, _ := strings.Cut(sel, "=")
		found := false
		for _, e := range list {
			if fmt.Sprint(dig(e, k)) == want {
				v, found = e, true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	return v, true
}

func checkPath(r Resources, a Assertion) error {
	res := r.Get(a.Kind, a.Name)
	if res == nil {
		return fmt.Errorf("资源 %s/%s 不存在", a.Kind, a.Name)
	}
	v, ok := walkPath(res, a.Path)
	if a.Exists != nil && ok != *a.Exists {
		return fmt.Errorf("路径 %s 存在 = %v，期望 %v", a.Path, ok, *a.Exists)
	}
	if a.Equals != nil {
		if !ok || !reflect.DeepEqual(v, normalize(a.Equals)) {
			return fmt.Errorf("路径 %s 的值为 %v，期望 %v", a.Path, v, a.Equals)
		}
	}
	if a.Contains != nil {
		want := normalize(a.Contains)
		found := false
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				found = found || reflect.DeepEqual(e, want)
			}
		case string:
			s, isStr := want.(string)
			found = isStr && strings.Contains(x, s)
		}
		if !ok || !found {
			return fmt.Errorf("路径 %s 的值 %v 不包含 %v", a.Path, v, a.Contains)
		}
	}
	return nil
}

func checkTransition(r Resources, a Assertion) error {
	o, err := object(r, a.Object)
	if err != nil {
		return err
	}
	list, _ := dig(o, "spec", "stateMachine", "transitions").([]any)
	for _, e := range list {
		t, _ := e.(map[string]any)
		name, _ := t["name"].(string)
		title, _ := t["title"].(string)
		if (a.Name != "" && name != a.Name) || (a.TitleContains != "" && !strings.Contains(title, a.TitleContains)) {
			continue
		}
		if a.Name == "" && a.TitleContains == "" {
			return errors.New("transition 断言需要 name 或 titleContains")
		}
		if a.To != "" && t["to"] != a.To {
			return fmt.Errorf("流转 %s 的目标状态为 %v，期望 %s", name, t["to"], a.To)
		}
		var from []string
		for _, f := range asList(t["from"]) {
			from = append(from, fmt.Sprint(f))
		}
		if missing := containsAll(from, a.From); len(missing) > 0 {
			return fmt.Errorf("流转 %s 的起始状态缺少 %v", name, missing)
		}
		return nil
	}
	return fmt.Errorf("对象 %s 中找不到流转（name=%q titleContains=%q）", a.Object, a.Name, a.TitleContains)
}

func asList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	if v == nil {
		return nil
	}
	return []any{v}
}

var evalEngine = expr.NewEngine(expr.EngineOptions{CacheSize: 1000})

// exprRecord 由对象 Schema 构造 CEL 记录结构。
func exprRecord(name string, o map[string]any) *expr.Record {
	rec := &expr.Record{Name: name, Fields: expr.SystemFields()}
	props, _ := dig(o, "spec", "schema", "properties").(map[string]any)
	names := make([]string, 0, len(props))
	for n := range props {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p, _ := props[n].(map[string]any)
		f := expr.Field{Name: n, Type: logicalType(p)}
		if ml, ok := p["maxLength"].(float64); ok {
			f.MaxLength = int(ml)
		}
		rec.Fields = append(rec.Fields, f)
	}
	return rec
}

func checkRules(r Resources, a Assertion) error {
	o, err := object(r, a.Object)
	if err != nil {
		return err
	}
	if a.Expect != "pass" && a.Expect != "fail" {
		return errors.New("rules 断言的 expect 应为 pass 或 fail")
	}
	rec := exprRecord(a.Object, o)
	env, err := evalEngine.Env(expr.RecordRuleDecls(rec, expr.OldSelfNone), nil)
	if err != nil {
		return err
	}
	self, err := rec.Value(normalize(a.Sample).(map[string]any), nil)
	if err != nil {
		return fmt.Errorf("样例无效: %w", err)
	}
	evaluated, failed := 0, []string{}
	for _, e := range asList(dig(o, "spec", "schema", "x-zeokeel-validations")) {
		src, _ := dig(e, "rule").(string)
		if src == "" || strings.Contains(src, "oldSelf") {
			continue
		}
		prog, err := env.Compile(src, expr.BoolResult)
		if err != nil {
			return fmt.Errorf("规则 %q 编译失败: %w", src, err)
		}
		ok, err := prog.EvalBool(context.Background(), expr.Activation{Self: self})
		if err != nil {
			return fmt.Errorf("规则 %q 求值失败: %w", src, err)
		}
		evaluated++
		if !ok {
			failed = append(failed, src)
		}
	}
	switch {
	case a.Expect == "pass" && len(failed) > 0:
		return fmt.Errorf("样例未通过规则 %v", failed)
	case a.Expect == "fail" && len(failed) == 0:
		return fmt.Errorf("样例通过了全部 %d 条规则，期望至少一条为 false", evaluated)
	}
	return nil
}

func checkFormula(r Resources, a Assertion) error {
	o, err := object(r, a.Object)
	if err != nil {
		return err
	}
	name, p := findField(o, a.Name, a.TitleContains)
	if p == nil {
		return fmt.Errorf("对象 %s 中找不到字段（name=%q titleContains=%q）", a.Object, a.Name, a.TitleContains)
	}
	src, _ := p["x-zeokeel-formula"].(string)
	if src == "" {
		return fmt.Errorf("字段 %s 不是公式字段", name)
	}
	rec := exprRecord(a.Object, o)
	env, err := evalEngine.Env(expr.FormulaDecls(rec), nil)
	if err != nil {
		return err
	}
	prog, err := env.Compile(src, expr.AnyResult)
	if err != nil {
		return fmt.Errorf("公式 %q 编译失败: %w", src, err)
	}
	self, err := rec.Value(normalize(a.Sample).(map[string]any), nil)
	if err != nil {
		return fmt.Errorf("样例无效: %w", err)
	}
	got, err := prog.Eval(context.Background(), expr.Activation{Self: self})
	if err != nil {
		return fmt.Errorf("公式 %q 求值失败: %w", src, err)
	}
	if !sameValue(got, a.Equals) {
		return fmt.Errorf("公式 %s 求值为 %v，期望 %v", name, got, a.Equals)
	}
	return nil
}

// sameValue 比较公式结果：数值按 1e-9 相对误差比较，其余按字符串表示比较。
func sameValue(got, want any) bool {
	gf, gok := toFloat(got)
	wf, wok := toFloat(normalize(want))
	if gok && wok {
		return math.Abs(gf-wf) <= 1e-9*math.Max(1, math.Abs(wf))
	}
	return fmt.Sprint(got) == fmt.Sprint(want)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	case uint64:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	if s, ok := v.(fmt.Stringer); ok {
		f, err := strconv.ParseFloat(s.String(), 64)
		return f, err == nil
	}
	return 0, false
}
