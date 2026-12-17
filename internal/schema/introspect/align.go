package introspect

import (
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// Align 把实际结构 actual（Read 的结果，以表名为键）按名字对齐到期望模型 expected 的稳定 ID，使 diff 能计算
// "实际 → 期望" 的修复操作（drift_repair，第 6.14 节）：
//   - 定义等价（类型相同、默认值与谓词规范化后相同）的列、策略取期望值，避免反解析文本的差异被当作变更；
//   - 多出的表、列与非托管前缀的索引不出现（第 6.14 节：允许，只报告）；
//   - 多出的托管前缀索引与外键以 "extra:<名称>" 为 ID（diff 会删除它们）；
//   - 缺失的对象不出现（diff 会创建它们）。
func Align(expected, actual *physical.Model) *physical.Model {
	out := physical.Empty(expected.App)
	byName := map[string]*physical.Table{}
	for _, t := range actual.Tables {
		byName[t.Name] = t
	}
	for id, et := range expected.Tables {
		if at := byName[et.Name]; at != nil {
			out.Tables[id] = alignTable(et, at)
		}
	}
	for id, et := range expected.M2M {
		if at := byName[et.Name]; at != nil {
			out.M2M[id] = alignTable(et, at)
		}
	}
	act := map[string]*physical.Function{}
	for _, f := range actual.Functions {
		act[f.Name] = f
	}
	for _, f := range expected.Functions {
		if a := act[f.Name]; a != nil && strings.TrimSpace(a.Definition) == strings.TrimSpace(f.Definition) {
			out.Functions = append(out.Functions, f)
		}
	}
	return out
}

func alignTable(et, at *physical.Table) *physical.Table {
	t := &physical.Table{ObjectID: et.ObjectID, Name: et.Name, RLS: at.RLS, CalcRev: et.CalcRev, Aliases: et.Aliases,
		Columns: []*physical.Column{}, Indexes: []*physical.Index{}, ForeignKeys: []*physical.ForeignKey{}, Policies: []*physical.Policy{},
		Triggers: []*physical.Trigger{}}
	for _, ac := range at.Columns {
		ec := et.Column(ac.Name)
		if ec == nil {
			continue
		}
		c := *ac
		c.FieldID, c.Transition, c.Aliases, c.CalcDef = ec.FieldID, ec.Transition, ec.Aliases, ec.CalcDef
		if c.NotNull == ec.NotNull && (ec.NotNullConstraint == "" || ec.NotNullConstraint == ac.NotNullConstraint) {
			c.NotNullConstraint = ec.NotNullConstraint
		}
		if normDefault(c.Default) == normDefault(ec.Default) {
			c.Default = ec.Default
		}
		t.Columns = append(t.Columns, &c)
	}
	for _, ai := range at.Indexes {
		var ei *physical.Index
		for _, x := range et.Indexes {
			if x.Name == ai.Name {
				ei = x
			}
		}
		switch {
		case ei != nil:
			i := *ai
			i.ID = ei.ID
			if NormalizeExpr(i.Where) == NormalizeExpr(ei.Where) {
				i.Where = ei.Where
			}
			t.Indexes = append(t.Indexes, &i)
		case managed(ai.Name):
			i := *ai
			i.ID = "extra:" + ai.Name
			t.Indexes = append(t.Indexes, &i)
		}
	}
	for _, af := range at.ForeignKeys {
		f := *af
		f.ID = "extra:" + af.Name
		for _, x := range et.ForeignKeys {
			if x.Name == af.Name {
				f.ID = x.ID
			}
		}
		t.ForeignKeys = append(t.ForeignKeys, &f)
	}
	for _, ap := range at.Policies {
		p := ap
		for _, ep := range et.Policies {
			roles := append([]string(nil), ep.Roles...)
			sort.Strings(roles)
			if ep.Name == ap.Name && ep.Command == ap.Command && strings.Join(roles, ",") == strings.Join(ap.Roles, ",") &&
				NormalizeExpr(ep.Using) == NormalizeExpr(ap.Using) && NormalizeExpr(ep.WithCheck) == NormalizeExpr(ap.WithCheck) {
				p = ep
			}
		}
		t.Policies = append(t.Policies, p)
	}
	return t
}
