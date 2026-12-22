package dsl

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/naming"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// PlatformEventSuffixes 是平台事件 type 去掉 "<反转组名>." 后的部分（第 5.7.2 节）。
var PlatformEventSuffixes = []string{"record.created", "record.updated", "record.deleted", "record.restored",
	"record.transitioned", "approval.requested", "approval.completed", "schedule.fired", "inbound.received"}

// PlatformEventTypes 返回组名 group 下的全部平台事件 type。
func PlatformEventTypes(group string) []string {
	rev := naming.ReverseGroup(group)
	out := make([]string, len(PlatformEventSuffixes))
	for i, s := range PlatformEventSuffixes {
		out[i] = rev + "." + s
	}
	return out
}

// disableableVerbs 是 capabilities.disabled 可以取的生成动词（第 5.5.9 节）。
var disableableVerbs = boolSet("create", "update", "assign", "delete", "restore", "history", "share", "unshare",
	"shares", "bulk_update", "bulk_transition", "bulk_delete", "import", "export", "aggregate")

// roleBaseActions 是 Role.permissions[].actions 的固定动作（第 8.4 节）。
var roleBaseActions = boolSet("read", "create", "update", "delete", "restore", "assign", "export", "history", "share", "*")

// defaultRisk 是 delete、bulk 能力的默认风险等级（第 10.1.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var defaultRiskOf = map[string]Risk{"delete": RiskMedium, "bulk": RiskHigh}

// step5：引用与其他语义规则。
func (v *validator) step5() {
	v.step = 5
	a := v.app
	if app := a.Application; app != nil {
		v.checkApplicationRefs(app)
		v.checkBrandingRefs(app)
		v.checkApplicationCalendar(app) // validate_sla.go
	}
	for _, o := range a.Objects {
		v.each(v.doc(o), "s5.object", "", func() {
			v.checkObjectRefs(o)
			v.checkPatternExamples(o)
			v.checkCompanyRefs(o)
			v.checkSLARefs(o) // validate_sla.go
		})
	}
	defaults := 0
	for _, r := range a.Roles {
		v.each(v.doc(r), "s5.role", "", func() {
			v.checkRoleRefs(r)
			v.checkRoleCompanyRefs(r)
			v.checkEncryptedRoleRefs(r)
		})
		if r.Spec.Default {
			if defaults++; defaults > 1 {
				v.errorf(CodeDuplicateDefaultRole, v.doc(r), "/spec/default", "至多一个角色可以标记为默认角色（spec.default）")
			}
		}
	}
	for _, ap := range a.Approvals {
		v.each(v.doc(ap), "s5.approval", "", func() {
			v.checkApprovalRefs(ap)
			v.checkEncryptedApprovalRefs(ap)
		})
	}
	for _, ac := range a.Actions {
		v.each(v.doc(ac), "s5.action", "", func() {
			v.checkActionRefs(ac)
			v.checkActionPatternExamples(ac)
		})
	}
	for _, f := range a.Forms {
		v.each(v.doc(f), "s5.form", "", func() { v.checkFormRefs(f) })
	}
	for _, vw := range a.Views {
		v.each(v.doc(vw), "s5.view", "", func() { v.checkViewRefs(vw) })
	}
	for _, pt := range a.PrintTemplates {
		v.each(v.doc(pt), "s5.print", "", func() { v.checkPrintRefs(pt) }) // validate_print.go
	}
	if n := a.Navigation; n != nil {
		v.checkNavItems(v.doc(n), "/spec/items", n.Spec.Items)
	}
	for _, c := range a.Connectors {
		v.checkConnector(c)
	}
	for _, sc := range a.Scripts {
		v.each(v.doc(sc), "s5.script", "", func() { v.checkScriptCalls(sc) })
	}
	emitted := v.emittedTypes()
	emittedKey := strings.Join(slices.Sorted(maps.Keys(emitted)), ",")
	for _, w := range a.Workflows {
		v.each(v.doc(w), "s5.workflow", emittedKey, func() {
			v.checkWorkflowCalls(w)
			v.checkEventSemantics(w, emitted)
		})
	}
	v.checkExternal()
	v.checkDocumentRefs()
	v.checkIntegration() // 入站接口与公开表单（validate_integration.go）
}

// NotificationCapability 是 run-as: system 的流程可以调用的唯一平台能力（第 11.4.2 节）。
const NotificationCapability = "platform.notification.send"

// isZeoKeelCall 报告任务的 call 是否为平台能力调用（规范形式 zeokeel:1.0.0@default 或简写 zeokeel）。
func isZeoKeelCall(call string) bool {
	return call == brand.ID || strings.HasPrefix(call, brand.CallNamespace)
}

// RunAs 返回流程的运行身份：<api-group>/run-as 注解，缺省为 system（第 5.7.1 节）。
func (w *Workflow) RunAs(group string) string {
	if r := w.Metadata.Annotations[group+"/run-as"]; r != "" {
		return r
	}
	return "system"
}

// checkWorkflowCalls 检查流程中写死的 call: zeokeel 能力 ID（第 5.7 节第 3 条、第 11.4.2 节）：
// 存在、Expose.MCP、Kind = query 或 Idempotent；run-as: system 只能调用本应用能力与 platform.notification.send。
// 运行时计算的能力 ID（含 "${"）不做静态检查。
func (v *validator) checkWorkflowCalls(w *Workflow) {
	d := v.doc(w)
	system := w.RunAs(v.group) == "system"
	raw, _ := lookup(d.Value, "/spec").(map[string]any)
	walkTasks(raw["do"], "/spec/do", func(ptr string, task map[string]any) {
		call, _ := task["call"].(string)
		if !isZeoKeelCall(call) {
			return
		}
		with, _ := task["with"].(map[string]any)
		id, isStr := with["capability"].(string)
		if !isStr || id == "" {
			v.refErr(d, ptr+"/with/capability", "call: %s 必须在 with.capability 中给出要调用的能力 ID（字符串，例如 %s.<对象>.query）", brand.ID, v.app.Key)
			return
		}
		if strings.Contains(id, "${") {
			return
		}
		cp := ptr + "/with/capability"
		if v.app.Key != "" && strings.HasPrefix(id, v.app.Key+".") {
			tier, ok := v.ownTool(id)
			switch {
			case !ok:
				v.refErr(d, cp, "流程调用的能力 %s 不存在", id)
			case tier == TierHidden:
				v.refErr(d, cp, "流程只能调用通过 MCP 暴露的能力，%s 的层级为 hidden", id)
			default:
				v.checkCallArgs(d, ptr, with, id, v.ownInput(id))
			}
			return // 本应用的能力都是 query 或 Idempotent（第 10.1.1 节）
		}
		if system && id != NotificationCapability {
			v.refErr(d, cp, "以 system 身份运行的流程只能调用本应用（%s.*）的能力与 %s，不能调用 %s；需要时设置 run-as: initiator",
				v.app.Key, NotificationCapability, id)
			return
		}
		if v.opts.Capabilities == nil {
			return
		}
		info, ok := v.capabilityInfo(id)
		switch {
		case !ok:
			v.refErr(d, cp, "流程调用的能力 %s 不存在", id)
		case !info.MCP:
			v.refErr(d, cp, "流程只能调用通过 MCP 暴露的能力，%s 未暴露", id)
		case info.Kind != "query" && !info.Idempotent:
			v.refErr(d, cp, "流程调用的能力 %s 必须是 Kind = query 或 Idempotent = true", id)
		default:
			v.checkCallArgs(d, ptr, with, id, info.Input)
		}
	})
}

func (v *validator) refErr(d *Document, ptr, format string, args ...any) {
	v.errorf(CodeReference, d, ptr, format, args...)
	v.attachCandidates(format, args)
}

func (v *validator) checkApplicationRefs(app *Application) {
	d := v.doc(app)
	if _, err := time.LoadLocation(app.Spec.Timezone); err != nil || app.Spec.Timezone == "" || app.Spec.Timezone == "Local" {
		v.errorf(CodeSemantic, d, "/spec/timezone", "timezone %q 不是合法的 IANA 时区名", app.Spec.Timezone)
	}
	if m := app.Spec.MCP; m != nil && m.DefaultRisk != nil {
		for k, r := range map[string]Risk{"delete": m.DefaultRisk.Delete, "bulk": m.DefaultRisk.Bulk} {
			if r != "" && RiskRank(r) < RiskRank(defaultRiskOf[k]) {
				v.errorf(CodeSemantic, d, "/spec/mcp/defaultRisk/"+k, "defaultRisk.%s 不能低于默认值 %s", k, defaultRiskOf[k])
			}
		}
	}
	types := boolSet(PlatformEventTypes(v.group)...)
	for i, w := range app.Spec.Webhooks {
		for j, ev := range w.Events {
			if !types[ev] {
				v.refErr(d, fmt.Sprintf("/spec/webhooks/%d/events/%d", i, j), "事件类型 %q 不是平台事件（第 5.7.2 节），可选：%s", ev, strings.Join(PlatformEventTypes(v.group), "、"))
			}
		}
	}
}

// hasField 报告 name 是对象的字段或系统列（_calc_rev 除外）。
func hasField(o *Object, name string) bool {
	return o.Field(name) != nil || (naming.IsSystemColumn(name) && name != "_calc_rev")
}

func (v *validator) fieldList(d *Document, o *Object, ptr string, names []string, allowSys bool) {
	seen := make(map[string]int, len(names))
	for i, n := range names {
		if j, dup := seen[n]; dup {
			v.refErr(d, ptr+"/"+strconv.Itoa(i), "字段 %q 与第 %d 项重复", n, j)
			continue
		}
		seen[n] = i
		ok := o.Field(n) != nil || (allowSys && hasField(o, n))
		if !ok {
			v.refErr(d, ptr+"/"+strconv.Itoa(i), "对象 %s 没有字段 %q", o.Metadata.Name, n)
		}
	}
}

func (v *validator) checkObjectRefs(o *Object) {
	a := v.app
	d := v.doc(o)
	sp := o.Spec
	if o.Field(sp.TitleField) == nil {
		v.refErr(d, "/spec/titleField", "titleField %q 不是本对象的字段", sp.TitleField)
	}
	for _, p := range sp.Schema.Properties {
		fp := "/spec/schema/properties/" + escapePtr(p.Name)
		f := p.Schema
		if r := f.XRef; r != nil {
			switch {
			case r.App != "" && r.App != a.Key:
				if v.opts.Apps != nil && !v.objectExists(r.App, r.Object) {
					v.refErr(d, fp+"/x-zeokeel-ref", "应用 %s 中不存在对象 %q", r.App, r.Object)
				}
			case a.Object(r.Object) == nil:
				v.refErr(d, fp+"/x-zeokeel-ref/object", "引用的对象 %q 不存在", r.Object)
			}
			v.checkRefMatch(d, o, p.Name, fp+"/x-zeokeel-ref/match", r)
		}
		if ru := f.XRollup; ru != nil {
			rel, ok := sp.Relations[ru.Relation]
			switch {
			case !ok:
				v.refErr(d, fp+"/x-zeokeel-rollup/relation", "汇总引用的反向关系 %q 不在 spec.relations 中", ru.Relation)
			case ru.Field != "":
				if child := a.Object(rel.Object); child != nil && !hasField(child, ru.Field) {
					v.refErr(d, fp+"/x-zeokeel-rollup/field", "子对象 %s 没有字段 %q", rel.Object, ru.Field)
				}
			}
		}
		if an := f.XAutonumber; an != nil {
			if err := CheckAutonumberFormat(an.Format, an.Reset); err != nil {
				v.errorf(CodeAutonumber, d, fp+"/x-zeokeel-autonumber/format", "%v", err)
			}
		}
		for i, rule := range f.XValidations {
			v.checkFieldPath(d, o, fmt.Sprintf("%s/x-zeokeel-validations/%d/fieldPath", fp, i), rule.FieldPath)
		}
	}
	for i, rule := range sp.Schema.XValidations {
		v.checkFieldPath(d, o, fmt.Sprintf("/spec/schema/x-zeokeel-validations/%d/fieldPath", i), rule.FieldPath)
	}
	for _, rn := range sortedKeys(anyMap(sp.Relations)) {
		rel := sp.Relations[rn]
		rp := "/spec/relations/" + escapePtr(rn)
		child := a.Object(rel.Object)
		if child == nil {
			v.refErr(d, rp+"/object", "反向关系引用的对象 %q 不存在", rel.Object)
			continue
		}
		cf := child.Field(rel.Field)
		if cf == nil || cf.XRef == nil || cf.XRef.Object != o.Metadata.Name || cf.XRef.App != "" {
			v.refErr(d, rp+"/field", "%s.%s 必须是指向 %s 的 ref 字段", rel.Object, rel.Field, o.Metadata.Name)
		}
	}
	if sm := sp.StateMachine; sm != nil {
		v.checkStateMachine(d, o, sm)
	}
	for i, ix := range sp.Indexes {
		v.fieldList(d, o, fmt.Sprintf("/spec/indexes/%d/fields", i), ix.Fields, true)
	}
	if sp.Search != nil {
		v.fieldList(d, o, "/spec/search/fields", sp.Search.Fields, false)
	}
	if c := sp.Capabilities; c != nil {
		shareCount := 0
		for i, verb := range c.Disabled {
			p := "/spec/capabilities/disabled/" + strconv.Itoa(i)
			switch {
			case verb == "query" || verb == "get":
				v.refErr(d, p, "%s 不能禁用（列表与详情依赖它）", verb)
			case !disableableVerbs[verb]:
				v.refErr(d, p, "%q 不是可禁用的生成能力", verb)
			}
			if verb == "share" || verb == "unshare" || verb == "shares" {
				shareCount++
			}
		}
		if shareCount != 0 && shareCount != 3 {
			v.refErr(d, "/spec/capabilities/disabled", "share、unshare、shares 必须同时禁用或同时保留")
		}
	}
	if m := sp.MCP; m != nil {
		valid := map[string]bool{}
		for _, ov := range objectVerbs {
			valid[ov.verb] = true
		}
		if sm := sp.StateMachine; sm != nil {
			for _, t := range sm.Transitions {
				valid[t.Name] = true
			}
		}
		for _, ac := range a.ObjectActions(o.Metadata.Name) {
			valid[ac.Metadata.Name] = true
		}
		for _, c := range a.ObjectConversions(o.Metadata.Name) {
			valid[c.Metadata.Name] = true
		}
		for _, sec := range []struct {
			key string
			m   map[string]string
		}{{"descriptions", m.Descriptions}, {"names", m.Names}} {
			for _, k := range sortedKeys(anyMap(sec.m)) {
				if !valid[k] {
					v.refErr(d, "/spec/mcp/"+sec.key+"/"+escapePtr(k), "%q 不是本对象的生成动词、流转名或动作名", k)
				}
			}
		}
	}
	v.checkEncryptedRefs(o)
	if b := sp.BI; b != nil {
		for i, n := range b.IncludeSensitive {
			p := "/spec/bi/includeSensitive/" + strconv.Itoa(i)
			if f := o.Field(n); f == nil {
				v.refErr(d, p, "对象 %s 没有字段 %q", o.Metadata.Name, n)
			} else if !f.IsSensitive() {
				v.refErr(d, p, "字段 %q 不是敏感字段", n)
			}
		}
	}
}

func anyMap[T any](m map[string]T) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// checkFieldPath 检查 CEL 规则的 fieldPath（形如 ".reason"）。
func (v *validator) checkFieldPath(d *Document, o *Object, ptr, fp string) {
	if fp == "" {
		return
	}
	name := strings.TrimPrefix(fp, ".")
	if !strings.HasPrefix(fp, ".") || !hasField(o, name) {
		v.refErr(d, ptr, "fieldPath %q 应为 \".<字段名>\" 且字段存在", fp)
	}
}

func (v *validator) checkStateMachine(d *Document, o *Object, sm *StateMachine) {
	a := v.app
	f := o.Field(sm.Field)
	lt := LogicalType("")
	if f != nil {
		lt, _ = f.LogicalType()
	}
	if lt != TypeEnum {
		v.refErr(d, "/spec/stateMachine/field", "状态字段 %q 必须是本对象的 enum 字段", sm.Field)
		return
	}
	states := boolSet(f.EnumValues()...)
	if !states[sm.Initial] {
		v.refErr(d, "/spec/stateMachine/initial", "初始状态 %q 不是 %s 的选项", sm.Initial, sm.Field)
	}
	roles := map[string]bool{naming.ReservedRoleName: true}
	for _, r := range a.Roles {
		roles[r.Metadata.Name] = true
	}
	for i, t := range sm.Transitions {
		tp := fmt.Sprintf("/spec/stateMachine/transitions/%d", i)
		for j, s := range t.From {
			if s != "*" && !states[s] {
				v.refErr(d, fmt.Sprintf("%s/from/%d", tp, j), "状态 %q 不是 %s 的选项", s, sm.Field)
			}
		}
		if !states[t.To] {
			v.refErr(d, tp+"/to", "目标状态 %q 不是 %s 的选项", t.To, sm.Field)
		}
		if t.Guard != "" && t.GuardMessage == "" {
			v.errorf(CodeSemantic, d, tp, "有 guard 时必须提供 guardMessage")
		}
		v.fieldList(d, o, tp+"/requiredFields", t.RequiredFields, false)
		if t.Approval != nil {
			switch ap := v.approval(t.Approval.Name); {
			case ap == nil:
				v.refErr(d, tp+"/approval/name", "Approval %q 不存在", t.Approval.Name)
			case ap.Spec.Object != o.Metadata.Name:
				v.refErr(d, tp+"/approval/name", "Approval %q 属于对象 %q，流转只能使用本对象 %s 的审批（审批人字段与记录快照按审批所属对象解析）",
					t.Approval.Name, ap.Spec.Object, o.Metadata.Name)
			}
		}
		for j, r := range t.Roles {
			if !roles[r] {
				v.refErr(d, fmt.Sprintf("%s/roles/%d", tp, j), "角色 %q 不存在", r)
			}
		}
	}
}

func (v *validator) approval(name string) *Approval {
	for _, ap := range v.app.Approvals {
		if ap.Metadata.Name == name {
			return ap
		}
	}
	return nil
}

var autonumberPH = regexp.MustCompile(`\{[^{}]*\}`)
var seqRe = regexp.MustCompile(`^\{seq:(\d+)\}$`)

// CheckAutonumberFormat 检查自动编号格式（第 5.5.3 节）。
func CheckAutonumberFormat(format, reset string) error {
	seq := 0
	has := map[string]bool{}
	for _, ph := range autonumberPH.FindAllString(format, -1) {
		if m := seqRe.FindStringSubmatch(ph); m != nil {
			seq++
			n, _ := strconv.Atoi(m[1])
			if n < 1 || n > 12 {
				return fmt.Errorf("{seq:N} 的 N 必须在 1–12 之间，实际为 %d", n)
			}
			continue
		}
		switch ph {
		case "{yyyy}", "{yy}", "{mm}", "{dd}":
			has[ph] = true
		default:
			return fmt.Errorf("不支持的占位符 %s，只允许 {yyyy} {yy} {mm} {dd} {seq:N}", ph)
		}
	}
	if seq != 1 {
		return errors.New("格式必须恰好包含一个 {seq:N}")
	}
	year := has["{yyyy}"] || has["{yy}"]
	switch reset {
	case "yearly":
		if !year {
			return errors.New("reset: yearly 时格式必须包含 {yyyy} 或 {yy}")
		}
	case "monthly":
		if !year || !has["{mm}"] {
			return errors.New("reset: monthly 时格式必须包含 {yyyy} 或 {yy}，并且包含 {mm}")
		}
	}
	return nil
}

// objectsOf 返回条目中列出的对象（"*" 表示全部）。
func (v *validator) objectsOf(names []string) []*Object {
	if contains(names, "*") {
		v.allOf("kindsrc", KindObject)
		return v.app.Objects
	}
	var out []*Object
	for _, n := range names {
		if o := v.app.Object(n); o != nil {
			out = append(out, o)
		}
	}
	return out
}

// objectVerbsOf 返回对象的流转名与对象级动作名。
func (v *validator) customActionsOf(o *Object) map[string]bool {
	out := map[string]bool{}
	if sm := o.Spec.StateMachine; sm != nil {
		for _, t := range sm.Transitions {
			out[t.Name] = true
		}
	}
	for _, ac := range v.app.ObjectActions(o.Metadata.Name) {
		out[ac.Metadata.Name] = true
	}
	for _, c := range v.app.ObjectConversions(o.Metadata.Name) {
		out[c.Metadata.Name] = true
	}
	return out
}

func (v *validator) checkRoleRefs(r *Role) {
	a := v.app
	d := v.doc(r)
	for i, p := range r.Spec.Permissions {
		pp := fmt.Sprintf("/spec/permissions/%d", i)
		for j, n := range p.Objects {
			if n != "*" && a.Object(n) == nil {
				v.refErr(d, fmt.Sprintf("%s/objects/%d", pp, j), "对象 %q 不存在", n)
			}
		}
		objs := v.objectsOf(p.Objects)
		custom := map[string]bool{}
		for _, o := range objs {
			for k := range v.customActionsOf(o) {
				custom[k] = true
			}
		}
		for j, ac := range p.Actions {
			ap := fmt.Sprintf("%s/actions/%d", pp, j)
			switch {
			case roleBaseActions[ac]:
			case custom[ac]:
				v.unsupported(FeatureTransitionAction, d, ap)
			default:
				v.refErr(d, ap, "%q 不是合法的动作（read create update delete restore assign export history share、流转名、对象级动作名或 \"*\"）", ac)
			}
		}
		explicit := !contains(p.Objects, "*")
		for j, row := range p.Rows {
			if (row.Scope != "field" && row.Scope != "departmentField") || row.Field == "" || !explicit {
				continue
			}
			for _, o := range objs {
				lt := LogicalType("")
				if f := o.Field(row.Field); f != nil {
					lt, _ = f.LogicalType()
				}
				if row.Scope == "departmentField" {
					if lt != TypeDepartment {
						v.refErr(d, fmt.Sprintf("%s/rows/%d/field", pp, j), "%s.%s 必须是 department 字段", o.Metadata.Name, row.Field)
					}
					continue
				}
				if lt != TypeUser && lt != TypeMultiuser {
					v.refErr(d, fmt.Sprintf("%s/rows/%d/field", pp, j), "%s.%s 必须是 user 或 multiuser 字段", o.Metadata.Name, row.Field)
				}
			}
		}
		if p.Fields != nil && explicit {
			for _, sec := range []struct {
				key   string
				names []string
			}{{"deny", p.Fields.Deny}, {"readOnly", p.Fields.ReadOnly}} {
				for j, n := range sec.names {
					for _, o := range objs {
						if o.Field(n) == nil {
							v.refErr(d, fmt.Sprintf("%s/fields/%s/%d", pp, sec.key, j), "对象 %s 没有字段 %q", o.Metadata.Name, n)
						}
					}
				}
			}
		}
	}
	if len(r.Spec.AppActions) > 0 {
		app := map[string]bool{"*": true}
		for _, ac := range a.AppActions() {
			app[ac.Metadata.Name] = true
		}
		for i, n := range r.Spec.AppActions {
			if !app[n] {
				v.refErr(d, "/spec/appActions/"+strconv.Itoa(i), "应用级 Action %q 不存在", n)
			}
		}
	}
}

// capabilityApprovalName 返回能力审批的 Approval 名：capability_<能力 ID 去掉 "<app>." 后点换成下划线>。
func capabilityApprovalName(ac *Action) string {
	path := ac.Metadata.Name
	if ac.Spec.Object != "" {
		path = ac.Spec.Object + "." + path
	}
	return naming.CapabilityApprovalPrefix + ToolNameOf(path)
}

func (v *validator) checkApprovalRefs(ap *Approval) {
	a := v.app
	d := v.doc(ap)
	isCap := strings.HasPrefix(ap.Metadata.Name, naming.CapabilityApprovalPrefix)
	if isCap {
		found := false
		for _, ac := range a.Actions {
			if ac.Spec.Confirm == "approval" && capabilityApprovalName(ac) == ap.Metadata.Name {
				found = true
			}
		}
		if !found {
			v.refErr(d, "/metadata/name", "capability_ 前缀只能用于能力审批：没有 confirm: approval 的 Action 对应 %q", ap.Metadata.Name)
		}
	}
	var obj *Object
	switch {
	case ap.Spec.Object == "" && !isCap:
		v.refErr(d, "/spec", "缺少 object（只有能力审批可以省略）")
	case ap.Spec.Object != "":
		if obj = a.Object(ap.Spec.Object); obj == nil {
			v.refErr(d, "/spec/object", "对象 %q 不存在", ap.Spec.Object)
		}
	}
	if t := ap.Spec.Timeout; t != nil {
		if _, err := ParseDuration(t.After); err != nil {
			v.errorf(CodeSemantic, d, "/spec/timeout/after", "%v", err)
		}
	}
	roles := map[string]bool{naming.ReservedRoleName: true}
	for _, r := range a.Roles {
		roles[r.Metadata.Name] = true
	}
	stepNames := map[string]bool{}
	for _, s := range ap.Spec.Steps {
		stepNames[s.Name] = true
	}
	if o := ap.Spec.OnReject; o != nil {
		switch {
		case o.Value != "":
			switch o.Value {
			case "back_to_initiator", "back_to_previous", "terminate":
			default:
				v.errorf(CodeSemantic, d, "/spec/onReject", "onReject 只能是 back_to_initiator、back_to_previous、terminate 或对象 {to, resubmit}")
			}
		case o.To == "any_previous" || o.To == "initiator" || o.To == "previous":
		case !stepNames[o.To]:
			v.refErr(d, "/spec/onReject/to", "退回目标 %q 不是本审批的步骤（可写 any_previous、initiator、previous 或步骤名）", o.To)
		}
	}
	for i, s := range ap.Spec.Steps {
		sp := fmt.Sprintf("/spec/steps/%d", i)
		v.checkApprovalStepShape(d, sp, s, obj, isCap)
		all := []struct {
			ptr  string
			list []Assignee
		}{{sp + "/assignees", s.Assignees}, {sp + "/cc", s.CC}}
		for k, b := range s.Parallel {
			all = append(all, struct {
				ptr  string
				list []Assignee
			}{fmt.Sprintf("%s/parallel/%d/assignees", sp, k), b.Assignees})
		}
		for _, grp := range all {
			for j, as := range grp.list {
				p := fmt.Sprintf("%s/%d", grp.ptr, j)
				if r := as.RoleInDepartment; r != nil && !roles[r.Role] {
					v.refErr(d, p+"/roleInDepartment/role", "角色 %q 不存在", r.Role)
				}
				if as.Role != "" && !roles[as.Role] && grp.ptr != sp+"/assignees" {
					v.refErr(d, p+"/role", "角色 %q 不存在", as.Role)
				}
				if as.Field != "" && grp.ptr != sp+"/assignees" {
					v.checkAssigneeField(d, p, as.Field, obj, ap.Spec.Object)
				}
			}
		}
		for j, as := range s.Assignees {
			p := fmt.Sprintf("/spec/steps/%d/assignees/%d", i, j)
			if as.Role != "" && !roles[as.Role] {
				v.refErr(d, p+"/role", "角色 %q 不存在", as.Role)
			}
			if as.Field != "" {
				lt := LogicalType("")
				if obj != nil {
					if f := obj.Field(as.Field); f != nil {
						lt, _ = f.LogicalType()
					}
				}
				if lt != TypeUser && lt != TypeMultiuser {
					v.refErr(d, p+"/field", "审批人字段 %q 必须是 %s 的 user 或 multiuser 字段", as.Field, ap.Spec.Object)
				}
			}
		}
	}
}

// checkAssigneeField 检查审批人 / 抄送的 field 是对象的 user 或 multiuser 字段。
func (v *validator) checkAssigneeField(d *Document, p, field string, obj *Object, objName string) {
	lt := LogicalType("")
	if obj != nil {
		if f := obj.Field(field); f != nil {
			lt, _ = f.LogicalType()
		}
	}
	if lt != TypeUser && lt != TypeMultiuser {
		v.refErr(d, p+"/field", "审批人字段 %q 必须是 %s 的 user 或 multiuser 字段", field, objName)
	}
}

// checkApprovalStepShape 检查步骤结构（ADR-072、073）：assignees 与 parallel 二选一；链式审批人只能单独出现；分支名唯一；
// 可填字段是对象的可写字段，approverRequired ⊆ editableFields；能力审批没有可填字段。
func (v *validator) checkApprovalStepShape(d *Document, sp string, s ApprovalStep, obj *Object, isCap bool) {
	if (len(s.Assignees) > 0) == (len(s.Parallel) > 0) {
		v.errorf(CodeSemantic, d, sp, "步骤 %s 的 assignees 与 parallel 二选一", s.Name)
	}
	for key, n := range map[string][2]int{"parallel": {len(s.Parallel), 10}, "cc": {len(s.CC), 20}, "editableFields": {len(s.EditableFields), 20}} {
		if n[0] > n[1] {
			v.errorf(CodeSemantic, d, sp+"/"+key, "%s 最多 %d 项", key, n[1])
		}
	}
	chains := 0
	for _, as := range s.Assignees {
		if as.ManagerChain != nil || as.LeaderChain != nil {
			chains++
		}
	}
	if chains > 0 && len(s.Assignees) > 1 {
		v.errorf(CodeSemantic, d, sp+"/assignees", "链式审批人（managerChain / leaderChain）会展开为逐级审批，只能单独作为步骤的审批人")
	}
	names := map[string]bool{}
	for k, b := range s.Parallel {
		p := fmt.Sprintf("%s/parallel/%d/name", sp, k)
		if err := naming.CheckAPIName(b.Name); err != nil {
			v.errorf(CodeName, d, p, "%v", err)
		} else if names[b.Name] {
			v.errorf(CodeDuplicate, d, p, "并行分支重名：%q", b.Name)
		}
		names[b.Name] = true
	}
	if len(s.EditableFields) > 0 && (isCap || obj == nil) {
		v.errorf(CodeSemantic, d, sp+"/editableFields", "能力审批没有关联记录，不能设置可填字段")
		return
	}
	editable := map[string]bool{}
	for k, f := range s.EditableFields {
		p := fmt.Sprintf("%s/editableFields/%d", sp, k)
		fs := obj.Field(f)
		switch {
		case fs == nil:
			v.refErr(d, p, "字段 %q 不存在", f)
		case !approverWritable(obj, f, fs):
			v.errorf(CodeSemantic, d, p, "字段 %q 不能由审批人填写（只读、公式、汇总、自动编号或状态字段）", f)
		default:
			editable[f] = true
		}
	}
	for k, f := range s.ApproverRequired {
		if !editable[f] {
			v.errorf(CodeSemantic, d, fmt.Sprintf("%s/approverRequired/%d", sp, k), "必填字段 %q 必须在 editableFields 中", f)
		}
	}
}

// approverWritable 报告字段是否可由审批人填写。
func approverWritable(o *Object, name string, f *Schema) bool {
	if f.ReadOnly != nil && *f.ReadOnly {
		return false
	}
	if f.XFormula != "" || f.XRollup != nil || f.XAutonumber != nil {
		return false
	}
	if sm := o.Spec.StateMachine; sm != nil && sm.Field == name {
		return false
	}
	return true
}

func (v *validator) workflow(name string) *Workflow {
	for _, w := range v.app.Workflows {
		if w.Metadata.Name == name {
			return w
		}
	}
	return nil
}

func (v *validator) checkActionRefs(ac *Action) {
	a := v.app
	d := v.doc(ac)
	if ac.Spec.Object != "" {
		if a.Object(ac.Spec.Object) == nil {
			v.refErr(d, "/spec/object", "对象 %q 不存在", ac.Spec.Object)
		}
		if ac.Spec.MCP != nil {
			v.errorf(CodeSemantic, d, "/spec/mcp", "对象级动作使用对象的 mcp.tier，不能单独设置")
		}
	} else if ac.Spec.UI != nil && ac.Spec.UI.Bulk {
		v.refErr(d, "/spec/ui/bulk", "ui.bulk 只用于对象级动作（对选中的多条记录执行）")
	}
	if s := ac.Spec.Run.Script; s != "" {
		found := false
		for _, sc := range a.Scripts {
			found = found || sc.Metadata.Name == s
		}
		if !found {
			v.refErr(d, "/spec/run/script", "Script %q 不存在", s)
		}
	}
	if wn := ac.Spec.Run.Workflow; wn != "" {
		w := v.workflow(wn)
		if w == nil {
			v.refErr(d, "/spec/run/workflow", "Workflow %q 不存在", wn)
			return
		}
		raw, _ := lookup(v.doc(w).Value, "/spec").(map[string]any)
		walkTasks(raw["do"], "/spec/do", func(ptr string, task map[string]any) {
			_, wait := task["wait"]
			_, listen := task["listen"]
			call, _ := task["call"].(string)
			if wait || listen || call == "http" {
				v.refErr(d, "/spec/run/workflow", "被 Action 同步调用的流程 %s 不能包含 wait、listen、call: http（%s）", wn, ptr)
			}
		})
	}
}

// fieldOfScope 把 "#/properties/<字段>" 转换为字段名。
func fieldOfScope(scope string) (string, bool) {
	const p = "#/properties/"
	if !strings.HasPrefix(scope, p) || strings.Contains(scope[len(p):], "/") {
		return "", false
	}
	return scope[len(p):], true
}

func (v *validator) checkFormRefs(f *Form) {
	d := v.doc(f)
	o := v.app.Object(f.Spec.Object)
	if o == nil {
		v.refErr(d, "/spec/object", "对象 %q 不存在", f.Spec.Object)
		return
	}
	scope := func(ptr, s string) {
		n, ok := fieldOfScope(s)
		if !ok || o.Field(n) == nil {
			v.refErr(d, ptr, "scope %q 应为 \"#/properties/<字段名>\" 且字段 %q 存在", s, n)
		}
	}
	// Control 还可以放置组成关系的明细子表（ADR-060）
	control := func(ptr, s string) {
		if n, ok := fieldOfScope(s); ok && o.Spec.Relations[n].Composition {
			return
		}
		scope(ptr, s)
	}
	var cond func(ptr string, c *UICondition)
	cond = func(ptr string, c *UICondition) {
		if c.Scope != "" {
			scope(ptr+"/scope", c.Scope)
		}
		for i := range c.Conditions {
			cond(fmt.Sprintf("%s/conditions/%d", ptr, i), &c.Conditions[i])
		}
	}
	var walk func(ptr string, e *UIElement)
	walk = func(ptr string, e *UIElement) {
		if e.Type == "Control" && e.Scope != "" {
			control(ptr+"/scope", e.Scope)
		}
		if e.Rule != nil {
			cond(ptr+"/rule/condition", &e.Rule.Condition)
		}
		for i := range e.Elements {
			walk(fmt.Sprintf("%s/elements/%d", ptr, i), &e.Elements[i])
		}
	}
	walk("/spec/uischema", &f.Spec.UISchema)
}

func (v *validator) checkViewRefs(vw *View) {
	a := v.app
	d := v.doc(vw)
	sp := vw.Spec
	o := a.Object(sp.Object)
	if o == nil {
		v.refErr(d, "/spec/object", "对象 %q 不存在", sp.Object)
		return
	}
	present := map[string]bool{"table": sp.Table != nil, "kanban": sp.Kanban != nil, "calendar": sp.Calendar != nil,
		"dashboard": sp.Dashboard != nil, "detail": sp.Detail != nil,
		"pivot": sp.Pivot != nil, "gantt": sp.Gantt != nil, "tree": sp.Tree != nil}
	for _, k := range []string{"table", "kanban", "calendar", "dashboard", "detail", "pivot", "gantt", "tree"} {
		if present[k] && k != sp.Type {
			v.refErr(d, "/spec/"+k, "type 为 %s 时不能出现 %s 配置（专属配置键只能是与 type 同名的那一个）", sp.Type, k)
		}
		if !present[k] && k == sp.Type && k != "table" {
			v.refErr(d, "/spec", "type: %s 需要 %s 配置", k, k)
		}
	}
	field := func(ptr, n string, sys bool) {
		if !(o.Field(n) != nil || (sys && hasField(o, n))) {
			v.refErr(d, ptr, "对象 %s 没有字段 %q", o.Metadata.Name, n)
		}
	}
	typed := func(ptr, n string, types ...LogicalType) {
		var lt LogicalType
		if f := o.Field(n); f != nil {
			lt, _ = f.LogicalType()
		} else if n == "created_at" || n == "updated_at" {
			lt = TypeDatetime
		}
		if !contains(types, lt) {
			v.refErr(d, ptr, "字段 %q 必须是 %v 类型", n, types)
		}
	}
	if t := sp.Table; t != nil {
		for i, c := range t.Columns {
			field(fmt.Sprintf("/spec/table/columns/%d", i), c.Field, true)
		}
		for i, n := range t.QuickFilters {
			field(fmt.Sprintf("/spec/table/quickFilters/%d", i), n, true)
		}
	}
	if k := sp.Kanban; k != nil {
		typed("/spec/kanban/groupBy", k.GroupBy, TypeEnum)
		for i, n := range k.Card {
			field(fmt.Sprintf("/spec/kanban/card/%d", i), n, true)
		}
	}
	if c := sp.Calendar; c != nil {
		typed("/spec/calendar/startField", c.StartField, TypeDate, TypeDatetime)
		if c.EndField != "" {
			typed("/spec/calendar/endField", c.EndField, TypeDate, TypeDatetime)
		}
		if c.TitleField != "" {
			field("/spec/calendar/titleField", c.TitleField, false)
		}
	}
	if dt := sp.Detail; dt != nil {
		for i, s := range dt.Sections {
			for j, n := range s.Fields {
				field(fmt.Sprintf("/spec/detail/sections/%d/fields/%d", i, j), n, true)
			}
			if s.Type == "related" && s.Relation != "" {
				if _, ok := o.Spec.Relations[s.Relation]; !ok {
					v.refErr(d, fmt.Sprintf("/spec/detail/sections/%d/relation", i), "反向关系 %q 不存在", s.Relation)
				}
			}
		}
	}
	v.checkViewM4(d, o, sp) // pivot / gantt / tree 与多来源部件（validate_views_m4.go）
	if sp.Filter != nil {
		v.checkFilter(d, o, "/spec/filter", sp.Filter)
	}
	for i, s := range sp.Sort {
		field(fmt.Sprintf("/spec/sort/%d/field", i), s.Field, true)
	}
	custom := v.customActionsOf(o)
	for i, n := range sp.Actions {
		if !custom[n] {
			v.refErr(d, fmt.Sprintf("/spec/actions/%d", i), "%q 不是对象 %s 的流转或动作", n, o.Metadata.Name)
		}
	}
}

// checkFilter 检查过滤中引用的字段：本对象字段、系统列或 <ref 字段>.<目标对象字段>（一层）。
func (v *validator) checkFilter(d *Document, o *Object, ptr string, f *FilterNode) {
	if f.Field != "" {
		name := f.Field
		ok := hasField(o, name)
		if i := strings.IndexByte(name, '.'); i > 0 {
			ok = false
			if rf := o.Field(name[:i]); rf != nil && rf.XRef != nil && rf.XRef.App == "" {
				if t := v.app.Object(rf.XRef.Object); t != nil {
					ok = hasField(t, name[i+1:])
				}
			}
		}
		if !ok {
			v.refErr(d, ptr+"/field", "过滤字段 %q 不存在（可用本对象字段、系统列或 <ref 字段>.<目标字段>）", name)
		} else if fs := v.filterFieldSchema(o, name); fs != nil {
			v.checkFilterValue(d, ptr, fs, f)
		}
	}
	for i := range f.And {
		v.checkFilter(d, o, fmt.Sprintf("%s/and/%d", ptr, i), &f.And[i])
	}
	for i := range f.Or {
		v.checkFilter(d, o, fmt.Sprintf("%s/or/%d", ptr, i), &f.Or[i])
	}
	if f.Not != nil {
		v.checkFilter(d, o, ptr+"/not", f.Not)
	}
}

func (v *validator) checkNavItems(d *Document, ptr string, items []NavItem) {
	views := map[string]bool{}
	for _, vw := range v.app.Views {
		views[vw.Metadata.Name] = true
	}
	for i, it := range items {
		ip := fmt.Sprintf("%s/%d", ptr, i)
		n := 0
		for _, b := range []bool{it.Children != nil, it.View != "", it.Object != "", it.Builtin != ""} {
			if b {
				n++
			}
		}
		if n != 1 {
			v.refErr(d, ip, "菜单项只能是分组（children）、view、object、builtin 之一")
		}
		if it.Children != nil && it.Title == "" {
			v.refErr(d, ip, "分组菜单项必须给出 title")
		}
		if it.View != "" && !views[it.View] {
			v.refErr(d, ip+"/view", "视图 %q 不存在", it.View)
		}
		if it.Object != "" && v.app.Object(it.Object) == nil {
			v.refErr(d, ip+"/object", "对象 %q 不存在", it.Object)
		}
		v.checkNavItems(d, ip+"/children", it.Children)
	}
}

func (v *validator) checkConnector(c *Connector) {
	d := v.doc(c)
	if !strings.HasPrefix(c.Spec.BaseURL, "https://") && !strings.HasPrefix(c.Spec.BaseURL, "http://") {
		v.errorf(CodeSemantic, d, "/spec/baseUrl", "baseUrl 必须是 http:// 或 https:// 地址（第 16.6 节）")
	}
	for i, p := range c.Spec.AllowedPaths {
		if !strings.HasPrefix(p, "/") {
			v.errorf(CodeSemantic, d, fmt.Sprintf("/spec/allowedPaths/%d", i), "路径必须以 / 开头")
		}
	}
	if c.Spec.Auth.Type != "none" && c.Spec.Auth.SecretRef == "" {
		v.errorf(CodeSemantic, d, "/spec/auth", "认证类型 %s 必须给出 secretRef", c.Spec.Auth.Type)
	}
}

var durationDayRe = regexp.MustCompile(`(\d+(?:\.\d+)?)d`)

// ParseDuration 解析 DSL 中的时长（第 00 章 "时长"）：Go time.ParseDuration 格式，另增加单位 d（= 24h），
// 禁止负值与 ISO 8601 写法。
func ParseDuration(s string) (time.Duration, error) {
	if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(strings.ToUpper(s), "P") {
		return 0, fmt.Errorf("时长 %q 非法：应如 48h、3d、1d12h、90s、500ms，不能为负，不能用 ISO 8601 写法", s)
	}
	conv := durationDayRe.ReplaceAllStringFunc(s, func(m string) string {
		f, _ := strconv.ParseFloat(strings.TrimSuffix(m, "d"), 64)
		return strconv.FormatFloat(f*24, 'f', -1, 64) + "h"
	})
	d, err := time.ParseDuration(conv)
	if err != nil {
		return 0, fmt.Errorf("时长 %q 非法：应如 48h、3d、1d12h、90s、500ms", s)
	}
	return d, nil
}

// noMatchTypes 是不能用于级联选择的逻辑类型（第 5.5.3 节）：多值、附件、富文本与 JSON 无法按等值筛选。
var noMatchTypes = boolSet(string(TypeMultienum), string(TypeMultiuser), string(TypeMultiref), string(TypeFile),
	string(TypeMultifile), string(TypeRichtext), string(TypeJSON))

// checkRefMatch 检查 x-zeokeel-ref.match（级联选择，第 5.5.3 节，ADR-051）：键为目标对象的字段、值为本对象的字段，
// 都是已声明的字段，两侧逻辑类型相同（ref 须引用同一个对象），不能是本字段自身或多值类字段；跨应用引用不支持。
func (v *validator) checkRefMatch(d *Document, o *Object, self, ptr string, r *RefSpec) {
	if len(r.Match) == 0 {
		return
	}
	if r.CrossApp(v.app.Key) {
		v.refErr(d, ptr, "跨应用引用不支持级联选择（match）")
		return
	}
	target := v.app.Object(r.Object)
	if target == nil {
		return
	}
	for _, tf := range sortedKeys(anyMap(r.Match)) {
		sf := r.Match[tf]
		kp := ptr + "/" + escapePtr(tf)
		ts, ss := target.Field(tf), o.Field(sf)
		switch {
		case ts == nil:
			v.refErr(d, kp, "对象 %s 没有字段 %q（级联选择的键是目标对象的字段）", target.Metadata.Name, tf)
			continue
		case ss == nil:
			v.refErr(d, kp, "对象 %s 没有字段 %q（级联选择的值是本对象的字段）", o.Metadata.Name, sf)
			continue
		case sf == self:
			v.refErr(d, kp, "级联选择不能引用字段自身 %q", sf)
			continue
		}
		tt, _ := ts.LogicalType()
		st, _ := ss.LogicalType()
		switch {
		case noMatchTypes[string(tt)] || noMatchTypes[string(st)]:
			v.refErr(d, kp, "%s 类型的字段不能用于级联选择", map[bool]LogicalType{true: tt, false: st}[noMatchTypes[string(tt)]])
		case tt != st:
			v.refErr(d, kp, "级联选择两侧字段的类型不同：%s.%s 为 %s，%s.%s 为 %s", target.Metadata.Name, tf, tt, o.Metadata.Name, sf, st)
		case tt == TypeRef && ts.XRef != nil && ss.XRef != nil && (ts.XRef.Object != ss.XRef.Object || ts.XRef.CrossApp(v.app.Key) || ss.XRef.CrossApp(v.app.Key)):
			v.refErr(d, kp, "级联选择两侧的引用字段必须引用同一个对象（%s 与 %s）", ts.XRef.Object, ss.XRef.Object)
		}
	}
}

// filterFieldSchema 返回过滤字段（本对象字段或 <ref 字段>.<目标字段>）的 Schema；系统列返回 nil。
func (v *validator) filterFieldSchema(o *Object, name string) *Schema {
	if i := strings.IndexByte(name, '.'); i > 0 {
		if rf := o.Field(name[:i]); rf != nil && rf.XRef != nil {
			if t := v.app.Object(rf.XRef.Object); t != nil {
				return t.Field(name[i+1:])
			}
		}
		return nil
	}
	return o.Field(name)
}

// checkFilterValue 检查 eq / ne / in / nin 的字面量能是该字段的值（类型与枚举，ADR-509）：
// 写错的值不会报错，只是永远筛不出记录。$me 等占位符与表达式不检查。
func (v *validator) checkFilterValue(d *Document, ptr string, fs *Schema, f *FilterNode) {
	check := func(p string, x any) {
		if s, ok := x.(string); ok && (strings.HasPrefix(s, "$") || strings.Contains(s, "${")) {
			return
		}
		if x == nil {
			return
		}
		if msg, ok := literalFits(fs, x); !ok {
			v.refErr(d, p, "过滤值 %s 对字段 %s 不成立：%s，这个条件永远筛不出记录", showValue(x), f.Field, msg)
		}
	}
	switch f.Op {
	case "eq", "ne":
		check(ptr+"/value", f.Value)
	case "in", "nin":
		list, ok := f.Value.([]any)
		if !ok {
			if f.Value != nil {
				v.refErr(d, ptr+"/value", "%s 的 value 必须是列表", f.Op)
			}
			return
		}
		for i, x := range list {
			check(fmt.Sprintf("%s/value/%d", ptr, i), x)
		}
	}
}
