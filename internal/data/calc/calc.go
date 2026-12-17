// Package calc 是写入管道的计算部分（规格第 7.5 节第 9、10 步，第 7.6、7.10 节）：
// 同行公式（按依赖顺序）、校验规则（x-zeokeel-validations、必填、枚举）与自动编号格式。
package calc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// Warning 是写入成功但需要提示的问题，例如公式求值出错（第 7.6 节）。
type Warning struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Calc 求值公式与校验规则。
type Calc struct {
	eng *expr.Engine
	loc *time.Location
}

// New 创建 Calc；loc 为应用时区。
func New(eng *expr.Engine, loc *time.Location) *Calc {
	if loc == nil {
		loc = time.UTC
	}
	return &Calc{eng: eng, loc: loc}
}

// Record 返回对象记录在 CEL 中的结构：系统列 + 全部字段。
func Record(o *model.Object) *expr.Record {
	fs := expr.SystemFields()
	for _, f := range o.Fields {
		fs = append(fs, celField(f))
	}
	return &expr.Record{Name: o.Name, Fields: fs}
}

func celField(f *model.Field) expr.Field {
	return expr.Field{Name: f.Name, Type: string(f.Type), MaxLength: f.MaxLength, MaxItems: f.MaxItems}
}

// celValue 把记录（JSON 表示）转换为 CEL 值：只保留记录结构中的字段，值为 NULL 的字段不出现。
func (c *Calc) celValue(o *model.Object, rec map[string]any) (map[string]any, error) {
	r := Record(o)
	known := map[string]bool{}
	for _, f := range r.Fields {
		known[f.Name] = true
	}
	in := make(map[string]any, len(rec))
	for k, v := range rec {
		if known[k] {
			in[k] = v
		}
	}
	return r.Value(in, c.loc)
}

// Formulas 按依赖顺序计算同行公式并写回 rec（JSON 表示）。求值出错时字段写 NULL 并返回警告（第 7.6 节）。
func (c *Calc) Formulas(ctx context.Context, o *model.Object, rec map[string]any, user *expr.User, now time.Time) ([]Warning, error) {
	order, progs, err := c.formulaOrder(o)
	if err != nil {
		return nil, err
	}
	var warns []Warning
	for _, f := range order {
		self, err := c.celValue(o, rec)
		if err != nil {
			return nil, err
		}
		v, err := progs[f.Name].Eval(ctx, expr.Activation{Self: self, User: user, Now: now})
		if err == nil {
			v, err = c.toJSON(f, v)
		}
		if err != nil {
			rec[f.Name] = nil
			warns = append(warns, Warning{Code: "formula_error", Field: f.Name, Message: err.Error()})
			continue
		}
		rec[f.Name] = v
	}
	return warns, nil
}

// FormulasDependingOn 按依赖顺序只重算（直接或间接）依赖 changed 中字段的公式，写回 rec，返回重算的字段名（第 7.7 节：
// 汇总变化后重算依赖它的公式）。求值出错的处理同 Formulas。
func (c *Calc) FormulasDependingOn(ctx context.Context, o *model.Object, rec map[string]any, changed []string, user *expr.User, now time.Time) ([]string, []Warning, error) {
	order, progs, err := c.formulaOrder(o)
	if err != nil {
		return nil, nil, err
	}
	dirty := map[string]bool{}
	for _, n := range changed {
		dirty[n] = true
	}
	var fields []string
	var warns []Warning
	for _, f := range order {
		hit := false
		for _, dep := range progs[f.Name].SelfFields() {
			if dirty[dep] {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		dirty[f.Name] = true
		fields = append(fields, f.Name)
		self, err := c.celValue(o, rec)
		if err != nil {
			return nil, nil, err
		}
		v, err := progs[f.Name].Eval(ctx, expr.Activation{Self: self, User: user, Now: now})
		if err == nil {
			v, err = c.toJSON(f, v)
		}
		if err != nil {
			rec[f.Name] = nil
			warns = append(warns, Warning{Code: "formula_error", Field: f.Name, Message: err.Error()})
			continue
		}
		rec[f.Name] = v
	}
	return fields, warns, nil
}

// formulaOrder 编译公式并按依赖拓扑排序（第 7.6 节）；有环时报错。
func (c *Calc) formulaOrder(o *model.Object) ([]*model.Field, map[string]*expr.Program, error) {
	env, err := c.eng.Env(expr.FormulaDecls(Record(o)), c.loc)
	if err != nil {
		return nil, nil, err
	}
	progs := map[string]*expr.Program{}
	var fs []*model.Field
	for _, f := range o.Fields {
		if f.Formula == "" {
			continue
		}
		p, err := env.Compile(f.Formula, expr.FieldResult(string(f.Type)))
		if err != nil {
			return nil, nil, fmt.Errorf("编译公式 %s: %w", f.Name, err)
		}
		progs[f.Name] = p
		fs = append(fs, f)
	}
	done := map[string]bool{}
	var order []*model.Field
	for len(order) < len(fs) {
		progressed := false
		for _, f := range fs {
			if done[f.Name] {
				continue
			}
			ready := true
			for _, dep := range progs[f.Name].SelfFields() {
				if _, isFormula := progs[dep]; isFormula && !done[dep] {
					ready = false
					break
				}
			}
			if ready {
				done[f.Name] = true
				order = append(order, f)
				progressed = true
			}
		}
		if !progressed {
			return nil, nil, errors.New("公式存在依赖环")
		}
	}
	return order, progs, nil
}

// toJSON 把公式结果转换为字段的 JSON 表示：decimal / money 按 scale 银行家舍入（第 5.5.4 节）。
func (c *Calc) toJSON(f *model.Field, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	num := func() (float64, bool) {
		switch x := v.(type) {
		case float64:
			return x, true
		case int64:
			return float64(x), true
		case uint64:
			return float64(x), true
		}
		return 0, false
	}
	switch f.Type {
	case model.TypeDecimal, model.TypeMoney:
		x, ok := num()
		if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("公式 %s 的结果不是有限数值", f.Name)
		}
		scale := f.Scale
		if scale == 0 && f.Type == model.TypeMoney {
			scale = 2
		} else if scale == 0 && f.Type == model.TypeDecimal {
			scale = 6
		}
		return RoundHalfEven(x, scale), nil
	case model.TypePercent:
		x, ok := num()
		if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("公式 %s 的结果不是有限数值", f.Name)
		}
		return json.Number(RoundHalfEven(x, 6)), nil
	case model.TypeInteger:
		switch x := v.(type) {
		case int64:
			return x, nil
		case float64:
			if x == math.Trunc(x) {
				return int64(x), nil
			}
		}
		return nil, fmt.Errorf("公式 %s 的结果不是整数", f.Name)
	case model.TypeDate:
		if t, ok := v.(time.Time); ok {
			return t.In(c.loc).Format(time.DateOnly), nil
		}
	case model.TypeDatetime:
		if t, ok := v.(time.Time); ok {
			return t.Format(time.RFC3339Nano), nil
		}
	case model.TypeBoolean:
		if b, ok := v.(bool); ok {
			return b, nil
		}
	default:
		if s, ok := v.(string); ok {
			return s, nil
		}
		if f.Type.IsArray() {
			return v, nil
		}
	}
	return nil, fmt.Errorf("公式 %s 的结果类型 %T 与字段类型 %s 不符", f.Name, v, f.Type)
}

// RoundHalfEven 把 x 按 scale 位小数做银行家舍入，返回十进制字符串。舍入基于 x 的最短十进制表示。
func RoundHalfEven(x float64, scale int) string {
	s := strconv.FormatFloat(x, 'f', -1, 64)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac, _ := strings.Cut(s, ".")
	if len(frac) <= scale {
		frac += strings.Repeat("0", scale-len(frac))
		return sign(neg, intPart, frac)
	}
	keep, rest := frac[:scale], frac[scale:]
	digits := []byte(intPart + keep)
	up := false
	switch {
	case rest[0] > '5':
		up = true
	case rest[0] == '5':
		if strings.Trim(rest[1:], "0") != "" {
			up = true
		} else {
			up = (digits[len(digits)-1]-'0')%2 == 1
		}
	}
	if up {
		i := len(digits) - 1
		for ; i >= 0; i-- {
			if digits[i] == '9' {
				digits[i] = '0'
				continue
			}
			digits[i]++
			break
		}
		if i < 0 {
			digits = append([]byte{'1'}, digits...)
		}
	}
	ip := string(digits[:len(digits)-scale])
	fp := string(digits[len(digits)-scale:])
	return sign(neg, ip, fp)
}

func sign(neg bool, ip, fp string) string {
	out := ip
	if fp != "" {
		out += "." + fp
	}
	if neg && strings.Trim(ip+fp, "0") != "" {
		out = "-" + out
	}
	return out
}

var seqRe = regexp.MustCompile(`\{seq(?::(\d+))?\}`)

// FormatAutonumber 按格式生成编号（第 7.10 节）：{yyyy} {yy} {mm} {dd} {seq:N}；t 为应用时区的当前时间。
func FormatAutonumber(format string, t time.Time, seq int64) string {
	r := strings.NewReplacer("{yyyy}", t.Format("2006"), "{yy}", t.Format("06"), "{mm}", t.Format("01"), "{dd}", t.Format("02"))
	s := r.Replace(format)
	return seqRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := seqRe.FindStringSubmatch(m)
		n, _ := strconv.Atoi(sub[1])
		return fmt.Sprintf("%0*d", n, seq)
	})
}

// ScopeKey 返回计数器的作用域键：never 为 ""，yearly 为 "2026"，monthly 为 "2026-12"（应用时区）。
func ScopeKey(reset string, t time.Time) string {
	switch reset {
	case "yearly":
		return t.Format("2006")
	case "monthly":
		return t.Format("2006-01")
	}
	return ""
}

// Cross 是跨对象变量 ref / parent / children 的声明与取值（ADR-062）。声明决定 CEL 环境，取值为记录的 JSON 表示，
// 求值前按目标对象的记录结构转换。为 nil 时不声明跨对象变量。
type Cross struct {
	Refs     map[string]*model.Object // ref 字段名 → 目标对象
	Parent   *model.Object            // 组成明细的父对象
	Children map[string]*model.Object // 关系名 → 明细对象
	ChildMax map[string]int           // 关系名 → 组成关系的 maxItems（children 列表的成本上界，第 5.15.3 节）

	RefVals   map[string]map[string]any   // ref 字段名 → 目标记录（缺失表示空值或已删除）
	ParentVal map[string]any              // 父记录
	ChildVals map[string][]map[string]any // 关系名 → 明细记录
}

// Options 返回声明跨对象变量的选项。
func (x *Cross) Options() []expr.DeclOption {
	if x == nil {
		return nil
	}
	var opts []expr.DeclOption
	if len(x.Refs) > 0 {
		m := make(map[string]*expr.Record, len(x.Refs))
		for k, o := range x.Refs {
			m[k] = Record(o)
		}
		opts = append(opts, expr.WithRefs(m))
	}
	if x.Parent != nil {
		opts = append(opts, expr.WithParent(Record(x.Parent)))
	}
	if len(x.Children) > 0 {
		m := make(map[string]*expr.Record, len(x.Children))
		for k, o := range x.Children {
			r := Record(o)
			r.MaxItems = x.ChildMax[k]
			m[k] = r
		}
		opts = append(opts, expr.WithChildren(m))
	}
	return opts
}

// Bind 把跨对象取值转换为 CEL 值写入 act。
func (c *Calc) Bind(x *Cross, act *expr.Activation) error {
	if x == nil {
		return nil
	}
	if len(x.Refs) > 0 {
		act.Refs = map[string]map[string]any{}
		for k, o := range x.Refs {
			if v := x.RefVals[k]; v != nil {
				cv, err := c.celValue(o, v)
				if err != nil {
					return err
				}
				act.Refs[k] = cv
			}
		}
	}
	if x.Parent != nil && x.ParentVal != nil {
		cv, err := c.celValue(x.Parent, x.ParentVal)
		if err != nil {
			return err
		}
		act.Parent = cv
	}
	if len(x.Children) > 0 {
		act.Children = map[string][]map[string]any{}
		for k, o := range x.Children {
			rows := make([]map[string]any, 0, len(x.ChildVals[k]))
			for _, r := range x.ChildVals[k] {
				cv, err := c.celValue(o, r)
				if err != nil {
					return err
				}
				rows = append(rows, cv)
			}
			act.Children[k] = rows
		}
	}
	return nil
}

// Validate 执行第 7.5 节第 10 步：必填、枚举、字段级与对象级 x-zeokeel-validations，收集全部错误。
// rec 是写入后的记录，old 是写入前的记录（新建或没有旧记录时为 nil）。
func (c *Calc) Validate(ctx context.Context, o *model.Object, rec, old map[string]any, create bool, user *expr.User, now time.Time) []contract.FieldError {
	return c.ValidateX(ctx, o, rec, old, create, user, now, nil)
}

// Constraints 执行对象级约束 spec.constraints（ADR-063）：变量 self、oldSelf（变化前；新建时等于 self）、now 与跨对象变量，
// 不含 user。返回全部失败的约束（Field 为约束名）。约束是不变式：求值出错（含访问空值字段）视为违反。
func (c *Calc) Constraints(ctx context.Context, o *model.Object, rec, old map[string]any, now time.Time, x *Cross) []contract.FieldError {
	if len(o.Constraints) == 0 {
		return nil
	}
	self, err := c.celValue(o, rec)
	if err != nil {
		return []contract.FieldError{{Reason: "Constraint", Message: err.Error()}}
	}
	oldSelf := self
	if old != nil {
		if oldSelf, err = c.celValue(o, old); err != nil {
			return []contract.FieldError{{Reason: "Constraint", Message: err.Error()}}
		}
	}
	var errs []contract.FieldError
	d := expr.ConstraintDecls(Record(o), x.Options()...)
	for _, v := range o.Constraints {
		v.OptionalOldSelf = false
		v.When = ""
		if msg, failed := c.rule(ctx, v, d, self, oldSelf, true, false, nil, now, x, true); failed {
			errs = append(errs, contract.FieldError{Field: fieldOf(v, ""), Reason: "Constraint", Message: msg})
		}
	}
	return errs
}

// ValidateX 同 Validate，对象级规则可使用跨对象变量 x（ADR-062）。
func (c *Calc) ValidateX(ctx context.Context, o *model.Object, rec, old map[string]any, create bool, user *expr.User, now time.Time, x *Cross) []contract.FieldError {
	var errs []contract.FieldError
	add := func(field, reason, msg string) {
		errs = append(errs, contract.FieldError{Field: field, Reason: reason, Message: msg})
	}
	for _, n := range o.Required {
		if isEmpty(rec[n]) {
			add(n, "FieldValueRequired", "字段 "+n+" 必填")
		}
	}
	for _, f := range o.Fields {
		v, ok := rec[f.Name]
		if !ok || v == nil || len(f.Enum) == 0 {
			continue
		}
		vals := []any{v}
		if arr, isArr := v.([]any); isArr {
			vals = arr
		}
		for _, x := range vals {
			if s, _ := x.(string); !slices.Contains(f.Enum, s) {
				add(f.Name, "FieldValueInvalid", fmt.Sprintf("字段 %s 没有选项 %v", f.Name, x))
			}
		}
	}
	self, err := c.celValue(o, rec)
	if err != nil {
		add("", "FieldValueInvalid", err.Error())
		return errs
	}
	var oldSelf map[string]any
	if old != nil {
		if oldSelf, err = c.celValue(o, old); err != nil {
			add("", "FieldValueInvalid", err.Error())
			return errs
		}
	}
	hasOld := old != nil && !create
	// 字段级规则：只在该字段有值时执行。
	for _, f := range o.Fields {
		sv, ok := self[f.Name]
		if !ok || len(f.Validations) == 0 {
			continue
		}
		for _, v := range f.Validations {
			var ov any
			if hasOld {
				ov = oldSelf[f.Name]
			}
			if msg, failed := c.rule(ctx, v, expr.FieldRuleDecls(celField(f), oldMode(v)), sv, ov, hasOld, create, user, now, nil, false); failed {
				add(fieldOf(v, f.Name), reasonOf(v), msg)
			}
		}
	}
	for _, v := range o.Validations {
		var ov any
		if hasOld {
			ov = oldSelf
		}
		if msg, failed := c.rule(ctx, v, expr.RecordRuleDecls(Record(o), oldMode(v), x.Options()...), self, ov, hasOld, create, user, now, x, false); failed {
			add(fieldOf(v, ""), reasonOf(v), msg)
		}
	}
	return errs
}

func oldMode(v model.Validation) expr.OldSelfMode {
	if v.OptionalOldSelf {
		return expr.OldSelfOptional
	}
	return expr.OldSelfPlain
}

// rule 执行一条规则；返回 (消息, 是否失败)。求值出错视为失败，但因访问值为空（NULL）的
// 字段而出错时跳过该规则（视为通过；必填由 required 单独检查）（第 5.5.5 节）。
func (c *Calc) rule(ctx context.Context, v model.Validation, d expr.Decls, self, old any, hasOld, create bool, user *expr.User, now time.Time, x *Cross, strict bool) (string, bool) {
	switch v.When {
	case "create":
		if !create {
			return "", false
		}
	case "update":
		if create {
			return "", false
		}
	}
	env, err := c.eng.Env(d, c.loc)
	if err != nil {
		return v.Message, true
	}
	p, err := env.Compile(v.Rule, expr.BoolResult)
	if err != nil {
		return v.Message, true
	}
	act := expr.Activation{Self: self, User: user, Now: now}
	if err := c.Bind(x, &act); err != nil {
		return v.Message, true
	}
	if p.UsesVar("oldSelf") {
		switch {
		case v.OptionalOldSelf:
			if hasOld {
				act.OldSelf = old
			}
		case !hasOld || old == nil:
			return "", false // 状态转换规则：新建时不执行
		default:
			act.OldSelf = old
		}
	}
	ok, err := p.EvalBool(ctx, act)
	if err == nil && ok {
		return "", false
	}
	if err != nil && expr.IsRecordNullField(err) && !strict {
		return "", false
	}
	msg := v.Message
	if act.OldSelf == nil && hasOld && old != nil && !v.OptionalOldSelf {
		act.OldSelf = old // messageExpression 可引用 oldSelf（规则本身未引用时同样绑定）
	}
	if v.MessageExpression != "" {
		if mp, err := env.Compile(v.MessageExpression, expr.StringResult); err == nil {
			if s, err := mp.EvalString(ctx, act); err == nil && s != "" {
				msg = s
			}
		}
	}
	return msg, true
}

func fieldOf(v model.Validation, def string) string {
	if v.FieldPath != "" {
		return strings.TrimPrefix(v.FieldPath, ".")
	}
	return def
}

func reasonOf(v model.Validation) string {
	if v.Reason != "" {
		return v.Reason
	}
	return "FieldValueInvalid"
}

// isEmpty 报告值是否为空：NULL、空字符串、空数组（第 5.5.7 节 requiredFields 的 "有值"）。
func isEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	}
	return false
}

// IsEmpty 是 isEmpty 的导出形式。
func IsEmpty(v any) bool { return isEmpty(v) }

// Self 把记录（JSON 表示）转换为 CEL 中 self 的值。
func (c *Calc) Self(o *model.Object, rec map[string]any) (map[string]any, error) {
	return c.celValue(o, rec)
}
