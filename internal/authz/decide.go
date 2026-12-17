package authz

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// Allowed 报告 Subject 在对象上是否存在授予 action 的条目（能力级授权，第 10.5 节第 ⑤ 步；
// 行级、字段级、when 由 handler 判定）。对象不存在时为 false。
func (p *Policy) Allowed(s Subject, object, action string) bool {
	o, ok := p.objects[object]
	return ok && len(o.grantsFor(s, action)) > 0
}

// AppActionAllowed 报告 Subject 能否执行应用级 Action（第 8.4 节）：任一有效角色的 appActions
// 含该动作名或 "*"；应用 admin 可执行全部应用级动作。
func (p *Policy) AppActionAllowed(s Subject, name string) bool {
	if !p.appActions[name] {
		return false
	}
	for _, id := range s.RoleIDs {
		if r, ok := p.roles[id]; ok && (r.AllAppActions || slices.Contains(r.AppActions, name)) {
			return true
		}
	}
	return false
}

// FieldMode 是字段在查询投影中的可读方式（第 8.8 节读规则第 3 条）。
type FieldMode int

const (
	// FieldHidden：对任何条目都不可读（请求该字段返回 forbidden）。
	FieldHidden FieldMode = iota
	// FieldPlain：直接投影。
	FieldPlain
	// FieldConditional：投影为 CASE WHEN Cond THEN t.f END，并投影 __f_visible。
	FieldConditional
)

// FieldRead 是一个字段的读规则。
type FieldRead struct {
	Mode FieldMode
	// Cond 是 FieldConditional 时的条件（与 ReadPlan.Where 共用参数），结果不为 NULL，可直接投影为 __f_visible。
	Cond string
}

// notNull 把谓词包成不为 NULL 的布尔值（列为 NULL 时比较结果为 NULL），供投影使用。
func notNull(pred string) string {
	if pred == "true" || pred == "false" {
		return pred
	}
	return "coalesce(" + pred + ", false)"
}

// ReadPlan 是查询编译器需要的读权限：行谓词与字段读规则。Where 与各 Cond 共用 Args。
type ReadPlan struct {
	Where  string
	Args   []any
	Fields map[string]FieldRead // DSL 字段（系统列总是可读）

	filterable map[string]bool
}

// Filterable 报告字段能否用于过滤、排序、游标、聚合与检索（第 8.8 节读规则第 4 条）：
// 在所有授予 read 的条目中都未被 deny。系统列总是可以。
func (rp *ReadPlan) Filterable(field string) bool { return rp.filterable[field] }

// ReadPlan 计算 Subject 对对象的读权限（第 8.8 节读规则）。
func (p *Policy) ReadPlan(s Subject, object, alias string, argOffset int) (*ReadPlan, error) {
	o, err := p.lookup(s, object, alias)
	if err != nil {
		return nil, err
	}
	grants := o.grantsFor(s, ActionRead)
	b := p.binder(alias, argOffset, &s)
	where, err := b.readTerms(o, grants)
	if err != nil {
		return nil, err
	}
	rp := &ReadPlan{Where: where, Fields: map[string]FieldRead{}, filterable: map[string]bool{}}
	for c := range o.columns {
		if !o.HasField(c) && len(grants) > 0 {
			rp.filterable[c] = true
		}
	}
	for _, f := range o.Fields {
		var allow []*Grant
		deniedAll := len(grants) > 0
		for _, g := range grants {
			if g.Deny[f] {
				continue
			}
			allow = append(allow, g)
			deniedAll = false
		}
		switch {
		case len(grants) == 0:
			rp.Fields[f] = FieldRead{Mode: FieldHidden}
		case len(allow) == len(grants):
			rp.Fields[f] = FieldRead{Mode: FieldPlain}
			rp.filterable[f] = true
		default:
			var terms []string
			for _, g := range allow {
				if hasAll(g) {
					terms = []string{"true"}
					break
				}
				t, err := b.grantRows(o, g, true)
				if err != nil {
					return nil, err
				}
				terms = append(terms, t)
			}
			// 共享记录上的可读字段 = 被共享者所有 read 条目 deny 的交集之外（第 8.9 节）
			if !deniedAll && !slices.Contains(terms, "true") {
				terms = append(terms, b.share(o, ""))
			}
			cond := orTerms(terms)
			switch cond {
			case "true":
				rp.Fields[f] = FieldRead{Mode: FieldPlain}
			case "false":
				rp.Fields[f] = FieldRead{Mode: FieldHidden}
			default:
				rp.Fields[f] = FieldRead{Mode: FieldConditional, Cond: notNull(cond)}
			}
		}
	}
	rp.Args = b.args
	return rp, nil
}

// ActionCheck 是写入管道第 2 步需要投影的 rows(e) 列（第 8.8 节写规则第 2 条）。
type ActionCheck struct {
	Object string
	Action string
	// Grants 是 Subject 的有效角色中授予 Action 的条目；Columns[i] 是 Grants[i] 的 rows(e) 谓词
	// （结果不为 NULL，可直接投影为布尔列）。
	Grants  []*Grant
	Columns []string
	Args    []any
}

// ActionCheck 返回授予 action 的条目及其行谓词（共用 Args，从 $(argOffset+1) 编号）。
func (p *Policy) ActionCheck(s Subject, object, action, alias string, argOffset int) (*ActionCheck, error) {
	o, err := p.lookup(s, object, alias)
	if err != nil {
		return nil, err
	}
	c := &ActionCheck{Object: object, Action: action, Grants: o.grantsFor(s, action)}
	b := p.binder(alias, argOffset, &s)
	for _, g := range c.Grants {
		sql, err := b.grantRows(o, g, childAction(action) != ActionUpdate)
		if err != nil {
			return nil, err
		}
		c.Columns = append(c.Columns, notNull(sql))
	}
	c.Args = b.args
	return c, nil
}

// EditSharePredicate 返回 "记录上存在对 Subject 有效的 edit 级共享" 的谓词（第 8.9 节），
// 供写入管道第 2 步投影。
func (p *Policy) EditSharePredicate(s Subject, object, alias string, argOffset int) (sqlgen.Fragment, error) {
	o, err := p.lookup(s, object, alias)
	if err != nil {
		return sqlgen.Fragment{}, err
	}
	b := p.binder(alias, argOffset, &s)
	sql := b.share(o, "edit")
	return sqlgen.Fragment{SQL: sql, Args: b.args}, nil
}

// WriteInput 是写判定的输入。
type WriteInput struct {
	Subject Subject
	// Flags[i] 是第 2 步投影的 ActionCheck.Columns[i] 的值（create 不需要）。
	Flags []bool
	// Self 是 when 中的 self：现有记录（create 时为请求中提供的字段），JSON 表示（第 5.5.4 节）。
	Self  map[string]any
	Input any
	Now   time.Time
	Org   expr.Org
	// EditShared 表示记录上存在对用户有效的 edit 级共享（仅 update 生效）。
	EditShared bool
}

// WriteDecision 是写判定结果。
type WriteDecision struct {
	Allowed bool
	// Writable 是可写的 DSL 字段（已去掉永不可写的字段，第 8.8 节）。
	Writable map[string]bool
}

// DecideWrite 判定 update / delete / restore / assign / 流转 / 对象级动作（第 8.8 节写规则第 1、3 条，
// 第 8.7 节）。不满足时调用方按记录是否可读返回 forbidden 或 not_found。
func (p *Policy) DecideWrite(ctx context.Context, c *ActionCheck, in WriteInput) (WriteDecision, error) {
	o, ok := p.objects[c.Object]
	if !ok {
		return WriteDecision{}, fmt.Errorf("应用 %s 没有对象 %s", p.AppKey, c.Object)
	}
	if len(in.Flags) != len(c.Grants) {
		return WriteDecision{}, fmt.Errorf("rows(e) 列数 %d 与条目数 %d 不符", len(in.Flags), len(c.Grants))
	}
	d := WriteDecision{Writable: map[string]bool{}}
	var ok2 []*Grant
	for i, g := range c.Grants {
		if in.Flags[i] && p.when(ctx, o, g, in) {
			ok2 = append(ok2, g)
		}
	}
	if len(ok2) > 0 && o.IsTransition(c.Action) && !p.transitionRolesOK(o, c.Action, in.Subject) {
		ok2 = nil
	}
	for _, g := range ok2 {
		d.Allowed = true
		p.addWritable(o, g, d.Writable)
	}
	if c.Action == ActionUpdate && in.EditShared {
		for _, g := range o.grantsFor(in.Subject, ActionRead) {
			d.Allowed = true
			p.addWritable(o, g, d.Writable)
		}
	}
	return d, nil
}

// DecideCreate 判定 create（第 8.8 节写规则第 4 条）：存在授予 create 的条目且其 when 为真；
// 可写字段为这些条目的并集。
func (p *Policy) DecideCreate(ctx context.Context, object string, in WriteInput) (WriteDecision, error) {
	o, ok := p.objects[object]
	if !ok {
		return WriteDecision{}, fmt.Errorf("应用 %s 没有对象 %s", p.AppKey, object)
	}
	d := WriteDecision{Writable: map[string]bool{}}
	for _, g := range o.grantsFor(in.Subject, ActionCreate) {
		if p.when(ctx, o, g, in) {
			d.Allowed = true
			p.addWritable(o, g, d.Writable)
		}
	}
	return d, nil
}

func (p *Policy) addWritable(o *Object, g *Grant, into map[string]bool) {
	for _, f := range o.Fields {
		if !g.Deny[f] && !g.ReadOnly[f] && !o.readOnly[f] {
			into[f] = true
		}
	}
}

// when 在内存中求值条目的 when；求值出错视为不满足（第 5.15.1 节）。
func (p *Policy) when(ctx context.Context, o *Object, g *Grant, in WriteInput) bool {
	if g.When == nil {
		return true
	}
	self, err := o.record.Value(in.Self, p.loc)
	if err != nil {
		return false
	}
	ok, err := g.When.EvalBool(ctx, expr.Activation{Self: self, User: p.celUser(in.Subject), Input: in.Input, Now: in.Now, Org: in.Org})
	return err == nil && ok
}

// celUser 构造 CEL 中的 user（角色为本应用中的角色名）。
func (p *Policy) celUser(s Subject) *expr.User {
	u := &expr.User{ID: s.UserID, Departments: slices.Clone(s.DeptIDs), PrimaryDepartment: s.PrimaryDept, Level: s.Level,
		Company: s.PrimaryCompany, Companies: slices.Clone(s.CompanyIDs)}
	u.Roles = p.RoleNames(s.RoleIDs)
	return u
}

// transitionRolesOK 实现第 8.7 节 transitions[].roles：省略时不限制；只有应用负责人不受限制（第 8.3.1 节）。
func (p *Policy) transitionRolesOK(o *Object, transition string, s Subject) bool {
	need := o.TransitionRoles(transition)
	if len(need) == 0 || s.HasRole(AdminRoleID) {
		return true
	}
	for _, name := range need {
		if id, ok := p.roleByName[name]; ok && s.HasRole(id) {
			return true
		}
	}
	return false
}
