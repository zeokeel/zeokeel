package dsl

import (
	"fmt"
	"regexp"
	"slices"
	"time"
)

// 对象服务时限（第 5.5.9 节，ADR-091）与工作日历引用（ADR-090）的校验。

// CalendarLookup 查询平台工作日历是否存在（由 cmd/zeokeel 用平台日历缓存实现）；Options.Calendars 为 nil 时不检查。
type CalendarLookup interface {
	CalendarExists(name string) bool
}

// MaxSLAPerObject 是每个对象的 SLA 数上限。
const MaxSLAPerObject = 5

// SLAStates 是 SLA 状态写回字段必须包含的取值。
var SLAStates = []string{"running", "paused", "met", "breached"}

var (
	slaNameRe      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	calendarNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

// checkCalendarRef 检查日历名的格式，并在注入了日历查询时检查是否存在。
func (v *validator) checkCalendarRef(d *Document, ptr, name string) {
	if name == "" {
		return
	}
	if !calendarNameRe.MatchString(name) {
		v.errorf(CodeName, d, ptr, "日历名 %q 不合规：小写字母开头，只含小写字母、数字、下划线，最长 40", name)
		return
	}
	if v.opts.Calendars != nil && !v.opts.Calendars.CalendarExists(name) {
		v.errorf(CodeReference, d, ptr, "工作日历 %q 不存在（平台管理员在 平台管理 → 工作日历 中创建）", name)
	}
}

// checkApplicationCalendar 检查 Application.spec.calendar。
func (v *validator) checkApplicationCalendar(app *Application) {
	v.checkCalendarRef(v.doc(app), "/spec/calendar", app.Spec.Calendar)
}

// checkSLARefs 检查对象 spec.sla 的名称、日历、写回字段与通知目标（第 5 步）。
func (v *validator) checkSLARefs(o *Object) {
	if len(o.Spec.SLA) == 0 {
		return
	}
	d := v.doc(o)
	if len(o.Spec.SLA) > MaxSLAPerObject {
		v.errorf(CodeSemantic, d, "/spec/sla", "每个对象最多 %d 个服务时限", MaxSLAPerObject)
	}
	names := map[string]bool{}
	written := map[string]string{} // 写回字段 → 占用它的 SLA
	for i, s := range o.Spec.SLA {
		p := fmt.Sprintf("/spec/sla/%d", i)
		switch {
		case !slaNameRe.MatchString(s.Name):
			v.errorf(CodeName, d, p+"/name", "服务时限名称 %q 不合规：小写字母开头，只含小写字母、数字、下划线", s.Name)
		case names[s.Name]:
			v.errorf(CodeDuplicate, d, p+"/name", "服务时限 %q 重复", s.Name)
		}
		names[s.Name] = true
		v.checkCalendarRef(d, p+"/calendar", s.Calendar)
		if s.WarnBefore != "" {
			if dur, err := time.ParseDuration(s.WarnBefore); err != nil || dur <= 0 {
				v.errorf(CodeSemantic, d, p+"/warnBefore", "预警提前量 %q 不是有效的时长（如 30m、1h、1h30m）", s.WarnBefore)
			}
		}
		if f := s.Fields; f != nil {
			v.checkSLAField(o, d, p+"/fields/due", f.Due, s.Name, written, func(fs *Schema) bool {
				lt, _ := fs.LogicalType()
				return lt == TypeDatetime
			}, "截止时间字段必须是 datetime 类型")
			v.checkSLAField(o, d, p+"/fields/state", f.State, s.Name, written, func(fs *Schema) bool {
				vals := enumValues(fs)
				for _, st := range SLAStates {
					if !slices.Contains(vals, st) {
						return false
					}
				}
				return true
			}, "状态字段必须是 enum，且取值包含 running、paused、met、breached")
		}
		for key, act := range map[string]*SLAAction{"onWarn": s.OnWarn, "onBreach": s.OnBreach} {
			if act == nil || act.Notify == nil {
				continue
			}
			np := p + "/" + key + "/notify"
			if f := act.Notify.ToField; f != "" {
				fs := o.Field(f)
				if fs == nil {
					v.errorf(CodeReference, d, np+"/toField", "字段 %q 不存在", f)
				} else if lt, _ := fs.LogicalType(); lt != TypeUser && lt != TypeMultiuser {
					v.errorf(CodeSemantic, d, np+"/toField", "通知对象字段 %q 必须是用户（user / multiuser）字段", f)
				}
			}
			if r := act.Notify.ToRole; r != "" && v.app.Role(r) == nil {
				v.errorf(CodeReference, d, np+"/toRole", "角色 %q 不存在", r)
			}
		}
	}
}

// checkSLAField 检查一个写回字段：存在、类型、不是计算字段、未被其他 SLA 占用、对所有角色只读。
func (v *validator) checkSLAField(o *Object, d *Document, ptr, name, sla string, written map[string]string,
	typeOK func(*Schema) bool, typeMsg string) {
	if name == "" {
		return
	}
	fs := o.Field(name)
	if fs == nil {
		v.errorf(CodeReference, d, ptr, "字段 %q 不存在", name)
		return
	}
	if !typeOK(fs) {
		v.errorf(CodeSemantic, d, ptr, "%s（字段 %s）", typeMsg, name)
		return
	}
	if fs.IsComputed() {
		v.errorf(CodeSemantic, d, ptr, "字段 %s 是计算字段，不能作为服务时限的写回字段", name)
		return
	}
	if other, ok := written[name]; ok {
		v.errorf(CodeSemantic, d, ptr, "字段 %s 已被服务时限 %s 写回", name, other)
		return
	}
	written[name] = sla
	if fs.IsReadOnly() {
		return
	}
	if r := v.roleWriting(o, name); r != "" {
		v.errorf(CodeSemantic, d, ptr, "写回字段 %s 必须只读：设置 readOnly: true，或在角色 %s 的 fields.readOnly 中列出", name, r)
	}
}

// roleWriting 返回能新建或修改对象且未把字段列为只读或拒绝的第一个角色名；没有时返回空串。
func (v *validator) roleWriting(o *Object, field string) string {
	for _, r := range v.app.Roles {
		for _, p := range r.Spec.Permissions {
			if !slices.Contains(p.Objects, o.Metadata.Name) && !slices.Contains(p.Objects, "*") {
				continue
			}
			if !slices.Contains(p.Actions, "create") && !slices.Contains(p.Actions, "update") && !slices.Contains(p.Actions, "*") {
				continue
			}
			if p.Fields != nil && (slices.Contains(p.Fields.ReadOnly, field) || slices.Contains(p.Fields.Deny, field)) {
				continue
			}
			return r.Metadata.Name
		}
	}
	return ""
}

func enumValues(s *Schema) []string {
	var out []string
	for _, e := range s.Enum {
		if str, ok := e.(string); ok {
			out = append(out, str)
		}
	}
	for _, c := range s.OneOf {
		if str, ok := c.Const.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

// checkSLAExprs 检查 SLA 的 start / pause / stop（bool）与 target（duration）表达式（第 6 步）。
func (v *validator) checkSLAExprs(check func(*Document, string, ExprRequest) (ExprInfo, bool)) {
	for _, o := range v.app.Objects {
		if len(o.Spec.SLA) == 0 {
			continue
		}
		d := v.doc(o)
		self := RecordFields(o)
		vars := []string{"self", "user", "now"}
		for i, s := range o.Spec.SLA {
			p := fmt.Sprintf("/spec/sla/%d", i)
			for key, src := range map[string]string{"start": s.Start, "pause": s.Pause, "stop": s.Stop} {
				if src != "" {
					check(d, p+"/"+key, ExprRequest{Expr: src, Kind: ExprSLA, Result: "bool", Vars: vars, Self: self})
				}
			}
			if s.Target != "" {
				check(d, p+"/target", ExprRequest{Expr: s.Target, Kind: ExprSLA, Result: "duration", Vars: vars, Self: self})
			}
		}
	}
}
