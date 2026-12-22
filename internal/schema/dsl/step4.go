package dsl

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// MaxCoreTools 是每个端点 core 层工具数的建议上限（第 10.9.1 节）。
const MaxCoreTools = 30

// bounded: 只读常量表，初始化后不再写入。
var holdReasonText = map[naming.HoldReason]string{
	naming.HoldTrash:               "在回收站中",
	naming.HoldAlias:               "是改名前的旧名，仍在别名保留期内",
	naming.HoldReleasedInMigration: "在本次迁移中刚被释放",
}

// step4：命名、保留名、稳定 ID、物理名重用、BI 视图名、MCP 工具名、inputSchema 大小、core 工具数。
func (v *validator) step4() {
	v.step = 4
	a := v.app
	ids := map[string]string{} // 稳定 ID → 首次出现的位置描述
	checkID := func(d *Document, ptr, id, prefix string) {
		if id == "" {
			if v.opts.RequireIDs {
				v.errorf(CodeID, d, ptr[:strings.LastIndexByte(ptr, '/')], "缺少稳定 ID（%s 前缀），保存草稿时由平台生成", prefix)
			}
			return
		}
		if err := naming.CheckID(id, prefix); err != nil {
			v.errorf(CodeID, d, ptr, "%v", err)
			return
		}
		where := fmt.Sprintf("%s/%s %s", d.Kind(), d.Name(), ptr)
		if prev, ok := ids[id]; ok {
			v.errorf(CodeID, d, ptr, "稳定 ID %s 重复（已用于 %s）", id, prev)
			return
		}
		ids[id] = where
	}
	seen := map[string]bool{}
	for _, r := range a.Resources() {
		d := v.doc(r)
		h := r.Head()
		k := h.Kind
		name := h.Metadata.Name
		key := string(k) + "/" + name
		if seen[key] {
			v.errorf(CodeDuplicate, d, "/metadata/name", "%s 重名：%q 已定义", k, name)
		}
		seen[key] = true
		if k == KindApplication {
			if err := naming.CheckAppKey(name); err != nil {
				v.errorf(CodeName, d, "/metadata/name", "%v", err)
			} else if v.opts.AppKey != "" && name != v.opts.AppKey {
				v.errorf(CodeName, d, "/metadata/name", "Application.metadata.name 必须等于应用 key %q，且不可修改", v.opts.AppKey)
			}
		} else if err := naming.CheckAPIName(name); err != nil {
			v.errorf(CodeName, d, "/metadata/name", "%v", err)
		}
		checkID(d, "/metadata/id", h.Metadata.ID, k.IDPrefix())
		if prev, ok := v.opts.PreviousIDs[key]; ok && h.Metadata.ID != "" && prev != h.Metadata.ID {
			v.errorf(CodeID, d, "/metadata/id", "metadata.id 不可修改：当前版本中为 %s", prev)
		}
	}
	if apps := countKind(a, KindApplication); apps > 1 {
		v.errorf(CodeDuplicate, nil, "", "每个应用只能有一个 Application 资源，实际 %d 个", apps)
	}
	if navs := countKind(a, KindNavigation); navs > 1 {
		v.errorf(CodeDuplicate, nil, "", "每个应用只能有一个 Navigation 资源，实际 %d 个", navs)
	}

	for _, o := range a.Objects {
		v.checkObjectNames(o, checkID)
	}
	for _, ac := range a.Actions {
		d := v.doc(ac)
		n := ac.Metadata.Name
		if ac.Spec.Object == "" {
			if naming.IsReservedDomainName(n) {
				v.errorf(CodeReserved, d, "/metadata/name", "应用级 Action 名 %q 是领域保留名", n)
			}
		} else if naming.IsGeneratedVerb(n) {
			v.errorf(CodeReserved, d, "/metadata/name", "对象级 Action 名 %q 是生成动词（保留名）", n)
		}
	}
	for _, r := range a.Roles {
		switch n := r.Metadata.Name; {
		case n == naming.ReservedRoleName:
			v.errorf(CodeReserved, v.doc(r), "/metadata/name", "角色名 admin 保留给内置应用负责人角色 rol_admin")
		case slices.Contains(naming.BuiltinRoleNames, n):
			v.warnf(CodeReservedRoleName, v.doc(r), "/metadata/name",
				"角色名 %s 与内置角色重名：按名称引用时指本 DSL 角色，内置角色只能按 ID rol_%s 引用，建议改名", n, n)
		}
	}
	if app := a.Application; app != nil {
		names := map[string]bool{}
		for i, w := range app.Spec.Webhooks {
			p := fmt.Sprintf("/spec/webhooks/%d/name", i)
			if err := naming.CheckAPIName(w.Name); err != nil {
				v.errorf(CodeName, v.doc(app), p, "%v", err)
			} else if names[w.Name] {
				v.errorf(CodeDuplicate, v.doc(app), p, "webhook 重名：%q", w.Name)
			}
			names[w.Name] = true
		}
	}
	for _, ap := range a.Approvals {
		d := v.doc(ap)
		steps := map[string]bool{}
		for i, s := range ap.Spec.Steps {
			p := fmt.Sprintf("/spec/steps/%d/name", i)
			if err := naming.CheckAPIName(s.Name); err != nil {
				v.errorf(CodeName, d, p, "%v", err)
			} else if steps[s.Name] {
				v.errorf(CodeDuplicate, d, p, "审批步骤重名：%q", s.Name)
			}
			steps[s.Name] = true
		}
	}
	v.checkConversionNames()
	v.checkToolNames()
	v.checkInputSizes()
}

func countKind(a *App, k Kind) int {
	n := 0
	for _, d := range a.docs {
		if d.Kind() == k {
			n++
		}
	}
	return n
}

func (v *validator) checkObjectNames(o *Object, checkID func(d *Document, ptr, id, prefix string)) {
	d := v.doc(o)
	name := o.Metadata.Name
	if naming.IsReservedDomainName(name) {
		v.errorf(CodeReserved, d, "/metadata/name", "对象名 %q 是领域保留名（与 <app>.%s.* 能力冲突）", name, name)
	}
	v.checkHold(d, "/metadata/name", name, "", o.Metadata.ID)
	for _, p := range o.Spec.Schema.Properties {
		fp := "/spec/schema/properties/" + escapePtr(p.Name)
		if naming.IsReservedFieldName(p.Name) {
			v.errorf(CodeReserved, d, fp, "字段名 %q 与系统列冲突（系统列、PG 系统列、以 _ 开头的名字不能用作字段名）", p.Name)
		} else if err := naming.CheckAPIName(p.Name); err != nil {
			v.errorf(CodeName, d, fp, "%v", err)
		}
		checkID(d, fp+"/x-zeokeel-id", p.Schema.XID, naming.PrefixField)
		if p.Schema.PGType() != "" {
			v.checkHold(d, fp, name, p.Name, p.Schema.XID)
		}
		if lt, _ := p.Schema.LogicalType(); lt == TypeMultiref {
			if _, err := naming.BIM2MViewName(name, p.Name); err != nil {
				v.errorf(CodeName, d, fp, "%v", err)
			}
		}
	}
	if sm := o.Spec.StateMachine; sm != nil {
		actions := map[string]bool{}
		for _, ac := range v.app.ObjectActions(name) {
			actions[ac.Metadata.Name] = true
		}
		names := map[string]bool{}
		for i, t := range sm.Transitions {
			tp := fmt.Sprintf("/spec/stateMachine/transitions/%d", i)
			switch {
			case naming.CheckAPIName(t.Name) != nil:
				v.errorf(CodeName, d, tp+"/name", "%v", naming.CheckAPIName(t.Name))
			case naming.IsGeneratedVerb(t.Name):
				v.errorf(CodeReserved, d, tp+"/name", "流转名 %q 是生成动词（保留名）", t.Name)
			case actions[t.Name]:
				v.errorf(CodeDuplicate, d, tp+"/name", "流转名 %q 与同一对象的对象级 Action 同名", t.Name)
			case names[t.Name]:
				v.errorf(CodeDuplicate, d, tp+"/name", "流转重名：%q", t.Name)
			}
			names[t.Name] = true
			checkID(d, tp+"/id", t.ID, naming.PrefixTransition)
		}
	}
	for i, ix := range o.Spec.Indexes {
		checkID(d, fmt.Sprintf("/spec/indexes/%d/id", i), ix.ID, naming.PrefixIndex)
	}
	for rn := range o.Spec.Relations {
		if err := naming.CheckAPIName(rn); err != nil {
			v.errorf(CodeName, d, "/spec/relations/"+escapePtr(rn), "%v", err)
		}
	}
}

// checkHold 检查物理名（表名或列名）是否仍被其他稳定 ID 占用（第 6.5 节第 3 条）。
func (v *validator) checkHold(d *Document, ptr, table, column, ownerID string) {
	h := naming.FindHold(v.opts.NameHolds, table, column, ownerID, v.opts.Now)
	if h == nil {
		return
	}
	what := "表名 " + table
	if column != "" {
		what = "列名 " + table + "." + column
	}
	msg := fmt.Sprintf("%s %s，不能被其他对象或字段使用", what, holdReasonText[h.Reason])
	if h.Reason != naming.HoldReleasedInMigration {
		msg += fmt.Sprintf("；可用时间：%s", h.Until.Format("2006-01-02 15:04 MST"))
	}
	v.errorf(CodeNameReuse, d, ptr, "%s", msg)
}

// checkToolNames 检查 MCP 工具名的字符集、长度与冲突（第 10.2 节），以及 core 层工具数（第 10.9.1 节）。
func (v *validator) checkToolNames() {
	a := v.app
	byName := map[string]Tool{}
	core := 0
	for _, t := range a.Tools() {
		if t.Tier == TierCore {
			core++
		}
		d, ptr := v.toolSource(t)
		switch {
		case !toolNameRe.MatchString(t.Name):
			v.errorf(CodeToolName, d, ptr, "MCP 工具名 %q 只能使用 [a-z0-9_]", t.Name)
		case len(t.Name) > MaxToolNameLength:
			v.errorf(CodeToolName, d, ptr, "能力 %s 的 MCP 工具名 %q 超过 48 字符，请在 mcp.names 中指定", t.Capability, t.Name)
		}
		if prev, ok := byName[t.Name]; ok {
			v.errorf(CodeToolName, d, ptr, "MCP 工具名 %q 冲突：%s 与 %s，请在 mcp.names 中指定", t.Name, prev.Capability, t.Capability)
			continue
		}
		byName[t.Name] = t
	}
	if core > MaxCoreTools {
		v.warnf(CodeCoreTools, nil, "", "应用端点 core 层工具数为 %d，超过建议上限 30；请把部分对象的 mcp.tier 设为 extended", core)
	}
}

// toolSource 返回工具名的来源位置：mcp.names 覆盖、对象、动作或应用。
func (v *validator) toolSource(t Tool) (*Document, string) {
	a := v.app
	if t.Object != "" {
		o := a.Object(t.Object)
		if o.Spec.MCP != nil && o.Spec.MCP.Names[t.Verb] != "" {
			return v.doc(o), "/spec/mcp/names/" + escapePtr(t.Verb)
		}
		for _, ac := range a.ObjectActions(t.Object) {
			if ac.Metadata.Name == t.Verb {
				return v.doc(ac), "/metadata/name"
			}
		}
		return v.doc(o), "/metadata/name"
	}
	for _, ac := range a.AppActions() {
		if ac.Metadata.Name == t.Verb {
			return v.doc(ac), "/metadata/name"
		}
	}
	return nil, ""
}

// checkInputSizes 检查生成的 inputSchema ≤ 8 KB（第 10.4.3 节）。
func (v *validator) checkInputSizes() {
	report := func(d *Document, ptr, what string, err error) {
		if errors.Is(err, ErrInputSchemaTooLarge) {
			v.errorf(CodeSchemaSize, d, ptr, "%s 的 inputSchema 去掉字段描述后仍超过 8 KB，请减少字段或缩短标题", what)
		}
	}
	tooLarge := func(_ any, err error) bool { return errors.Is(err, ErrInputSchemaTooLarge) }
	for _, o := range v.app.Objects {
		d := v.doc(o)
		n := o.Metadata.Name
		big := inputMemo.get(v.cache, "obj\x00"+srcKey(d), func() []bool {
			out := []bool{tooLarge(CreateInputSchema(o, nil)), tooLarge(UpdateInputSchema(o, nil))}
			if sm := o.Spec.StateMachine; sm != nil {
				for i := range sm.Transitions {
					out = append(out, tooLarge(TransitionInputSchema(o, &sm.Transitions[i], nil)))
				}
			}
			return out
		})
		if big[0] {
			report(d, "/spec/schema", n+".create", ErrInputSchemaTooLarge)
		}
		if big[1] {
			report(d, "/spec/schema", n+".update", ErrInputSchemaTooLarge)
		}
		if sm := o.Spec.StateMachine; sm != nil {
			for i := range sm.Transitions {
				if 2+i < len(big) && big[2+i] {
					report(d, fmt.Sprintf("/spec/stateMachine/transitions/%d", i), n+"."+sm.Transitions[i].Name, ErrInputSchemaTooLarge)
				}
			}
		}
	}
	for _, ac := range v.app.Actions {
		d := v.doc(ac)
		if inputMemo.get(v.cache, "act\x00"+srcKey(d), func() []bool { return []bool{tooLarge(ActionInputSchema(ac))} })[0] {
			report(d, "/spec/input", ac.Metadata.Name, ErrInputSchemaTooLarge)
		}
	}
}
