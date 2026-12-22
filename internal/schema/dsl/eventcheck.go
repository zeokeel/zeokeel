package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 事件过滤的语义检查（ADR-509）：schedule.on 与 listen.to 中写死的 type / subject / data 必须能被某个事件匹配，
// 否则流程永远不会触发或唤醒——这是逻辑错误，运行时不会报错，只能在保存时发现。只检查字面量；含 ${ } 的过滤
// 已在第 3 步报错。

// eventShape 是一类平台事件：subject 指向的资源类别与 data 中可以出现的键（第 5.7.2 节）。
type eventShape struct {
	subject string          // object | approval | workflow | inbound
	data    map[string]bool // data 的顶层键
}

// bounded: 只读常量表，初始化后不再写入。
var eventShapes = map[string]eventShape{
	"record.created":      {"object", boolSet("record", "actor")},
	"record.updated":      {"object", boolSet("record", "changes", "actor")},
	"record.deleted":      {"object", boolSet("record", "actor")},
	"record.restored":     {"object", boolSet("record", "actor")},
	"record.transitioned": {"object", boolSet("record", "transition", "from", "to", "input", "actor")},
	"approval.requested":  {"approval", boolSet("instanceId", "record", "initiator")},
	"approval.completed":  {"approval", boolSet("instanceId", "record", "initiator", "result")},
	"schedule.fired":      {"workflow", boolSet("scheduledAt")},
	"inbound.received":    {"inbound", boolSet("inbound", "request", "receivedAt")},
	"sla.warning":         {"object", boolSet("sla", "title", "object", "record", "dueAt", "elapsedSeconds", "targetSeconds")},
	"sla.breached":        {"object", boolSet("sla", "title", "object", "record", "dueAt", "elapsedSeconds", "targetSeconds")},
	"sla.met":             {"object", boolSet("sla", "title", "object", "record", "dueAt", "elapsedSeconds", "targetSeconds")},
}

// emittedTypes 返回本应用流程中 emit 写死的事件 type（自定义事件只能来自这里）。
func (v *validator) emittedTypes() map[string]bool {
	out := map[string]bool{}
	for _, w := range v.app.Workflows {
		raw, _ := lookup(v.doc(w).Value, "/spec").(map[string]any)
		walkTasks(raw["do"], "/spec/do", func(_ string, task map[string]any) {
			e, _ := task["emit"].(map[string]any)
			ev, _ := e["event"].(map[string]any)
			with, _ := ev["with"].(map[string]any)
			if t, ok := with["type"].(string); ok && !strings.Contains(t, "${") {
				out[t] = true
			}
		})
	}
	return out
}

// checkEventSemantics 检查一个流程中全部事件过滤的语义。
func (v *validator) checkEventSemantics(w *Workflow, emitted map[string]bool) {
	d := v.doc(w)
	raw, _ := lookup(d.Value, "/spec").(map[string]any)
	if raw == nil {
		return
	}
	forEachEventFilter(raw, func(ptr string, with map[string]any) {
		v.checkEventFilter(d, ptr+"/with", with, emitted)
	})
}

// forEachEventFilter 遍历 schedule.on 与 listen.to 中每个过滤器的 with。
func forEachEventFilter(spec map[string]any, fn func(ptr string, with map[string]any)) {
	strategy := func(ptr string, s any) {
		m, _ := s.(map[string]any)
		one := func(p string, f any) {
			fm, _ := f.(map[string]any)
			if with, ok := fm["with"].(map[string]any); ok {
				fn(p, with)
			}
		}
		if f, ok := m["one"]; ok {
			one(ptr+"/one", f)
		}
		list, _ := m["any"].([]any)
		for i, f := range list {
			one(fmt.Sprintf("%s/any/%d", ptr, i), f)
		}
	}
	if s, ok := spec["schedule"].(map[string]any); ok {
		if on, ok := s["on"]; ok {
			strategy("/spec/schedule/on", on)
		}
	}
	walkTasks(spec["do"], "/spec/do", func(ptr string, task map[string]any) {
		if l, ok := task["listen"].(map[string]any); ok {
			if to, ok := l["to"]; ok {
				strategy(ptr+"/listen/to", to)
			}
		}
	})
}

func (v *validator) checkEventFilter(d *Document, wp string, with map[string]any, emitted map[string]bool) {
	rev := naming.ReverseGroup(v.group) + "."
	typ, hasType := with["type"].(string)
	var shape *eventShape
	suffix := ""
	if hasType {
		suffix = strings.TrimPrefix(typ, rev)
		if s, ok := eventShapes[suffix]; ok && strings.HasPrefix(typ, rev) {
			shape = &s
		} else if !emitted[typ] {
			v.refErr(d, wp+"/type", "事件类型 %q 不存在，流程永远不会被触发：平台事件为 %s；自定义事件必须由本应用某个流程的 emit 发出（第 5.7.2 节）",
				typ, strings.Join(platformTypeList(rev), "、"))
			return
		}
	}
	// subject：<应用 key>/<资源名>
	var subjObj *Object
	if subj, ok := with["subject"].(string); ok {
		key, name, found := strings.Cut(subj, "/")
		switch {
		case !found || key == "" || name == "":
			v.refErr(d, wp+"/subject", "subject %q 格式不对：平台事件的 subject 是 %s/<对象名>（审批事件为 %s/<审批名>，定时为 %s/<流程名>）", subj,
				v.app.Key, v.app.Key, v.app.Key)
			return
		case v.app.Key != "" && key != v.app.Key:
			v.refErr(d, wp+"/subject", "subject %q 的应用 key 应为 %q：流程只收到本应用的事件", subj, v.app.Key)
			return
		}
		kind := ""
		if shape != nil {
			kind = shape.subject
		}
		switch kind {
		case "object":
			if subjObj = v.app.Object(name); subjObj == nil {
				v.refErr(d, wp+"/subject", "subject 中的对象 %q 不存在（可用：%s）", name, strings.Join(v.objectNames(), "、"))
				return
			}
		case "approval":
			if v.approval(name) == nil {
				v.refErr(d, wp+"/subject", "subject 中的审批 %q 不存在", name)
				return
			}
		case "workflow":
			if v.workflow(name) == nil {
				v.refErr(d, wp+"/subject", "subject 中的流程 %q 不存在", name)
				return
			}
		case "inbound":
			if !slices.ContainsFunc(v.app.Inbounds, func(in *Inbound) bool { return in.Metadata.Name == name }) {
				v.refErr(d, wp+"/subject", "subject 中的入站接口 %q 不存在", name)
				return
			}
		case "":
			// 只给了 subject（没有 type）：按对象名检查，最常见的写法
			if !hasType && v.app.Object(name) == nil && v.approval(name) == nil && v.workflow(name) == nil {
				v.refErr(d, wp+"/subject", "subject 中的 %q 不是本应用的对象、审批或流程", name)
				return
			}
			subjObj = v.app.Object(name)
		}
	}
	data, ok := with["data"].(map[string]any)
	if !ok || shape == nil {
		return
	}
	dp := wp + "/data"
	for _, k := range sortedKeys(data) {
		if !shape.data[k] {
			v.refErr(d, dp+"/"+escapePtr(k), "%s 事件的 data 中没有 %q（只有 %s），这个过滤器永远不会匹配", suffix, k,
				strings.Join(sortedBoolKeys(shape.data), "、"))
		}
	}
	if subjObj != nil {
		if rec, ok := data["record"].(map[string]any); ok && shape.subject == "object" && !strings.HasPrefix(suffix, "sla.") {
			v.checkRecordSubset(d, dp+"/record", subjObj, rec)
		}
	}
	if suffix == "record.transitioned" && subjObj != nil {
		v.checkTransitionData(d, dp, subjObj, data)
	}
	if suffix == "approval.completed" {
		if r, ok := data["result"]; ok {
			if s, _ := r.(string); s != "approved" && s != "rejected" && s != "withdrawn" {
				v.refErr(d, dp+"/result", "审批结果 %v 不存在：只能是 approved、rejected 或 withdrawn", r)
			}
		}
	}
}

func platformTypeList(rev string) []string {
	out := make([]string, 0, len(eventShapes))
	for s := range eventShapes {
		out = append(out, rev+s)
	}
	slices.Sort(out)
	return out
}

func sortedBoolKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (v *validator) objectNames() []string {
	v.allOf("names", KindObject)
	out := make([]string, 0, len(v.app.Objects))
	for _, o := range v.app.Objects {
		out = append(out, o.Metadata.Name)
	}
	return out
}

// checkTransitionData 检查 record.transitioned 的 transition / from / to 是该对象状态机中存在的取值。
func (v *validator) checkTransitionData(d *Document, dp string, o *Object, data map[string]any) {
	sm := o.Spec.StateMachine
	if sm == nil {
		for _, k := range []string{"transition", "from", "to"} {
			if _, ok := data[k]; ok {
				v.refErr(d, dp+"/"+k, "对象 %s 没有状态机，不会产生 record.transitioned 事件", o.Metadata.Name)
				return
			}
		}
		return
	}
	if t, ok := data["transition"]; ok {
		names := make([]string, 0, len(sm.Transitions))
		for _, tr := range sm.Transitions {
			names = append(names, tr.Name)
		}
		if s, _ := t.(string); !slices.Contains(names, s) {
			v.refErr(d, dp+"/transition", "对象 %s 的状态机没有流转 %v（可用：%s）", o.Metadata.Name, t, strings.Join(names, "、"))
		}
	}
	var states []string
	if f := o.Field(sm.Field); f != nil {
		states = enumValues(f)
	}
	for _, k := range []string{"from", "to"} {
		if s, ok := data[k]; ok {
			if str, _ := s.(string); len(states) > 0 && !slices.Contains(states, str) {
				v.refErr(d, dp+"/"+k, "状态 %v 不是 %s.%s 的选项（可用：%s）", s, o.Metadata.Name, sm.Field, strings.Join(states, "、"))
			}
		}
	}
}

// checkRecordSubset 检查 data.record 中的字段存在、值的类型与取值能出现在记录中。
func (v *validator) checkRecordSubset(d *Document, rp string, o *Object, rec map[string]any) {
	for _, k := range sortedKeys(rec) {
		fp := rp + "/" + escapePtr(k)
		if naming.IsSystemColumn(k) {
			continue
		}
		f := o.Field(k)
		if f == nil {
			v.refErr(d, fp, "对象 %s 没有字段 %q，这个过滤器永远不会匹配", o.Metadata.Name, k)
			continue
		}
		if msg, ok := literalFits(f, rec[k]); !ok {
			v.refErr(d, fp, "%s.%s 的值 %s：%s，这个过滤器永远不会匹配", o.Metadata.Name, k, showValue(rec[k]), msg)
		}
	}
}

func showValue(x any) string {
	b, err := json.Marshal(x)
	if err != nil {
		return fmt.Sprint(x)
	}
	return string(b)
}

// literalFits 报告字面量 x 能否是字段 s 在记录 JSON 中的值；不能时给出期望的说明（ADR-509）。
// 只判断类型与枚举，范围、长度等约束不在这里检查。
func literalFits(s *Schema, x any) (string, bool) {
	lt, ok := s.LogicalType()
	if !ok {
		return "", true
	}
	isNum := func() (float64, bool) {
		switch n := x.(type) {
		case int:
			return float64(n), true
		case int64:
			return float64(n), true
		case uint64:
			return float64(n), true
		case float64:
			return n, true
		case json.Number:
			f, err := n.Float64()
			return f, err == nil
		}
		return 0, false
	}
	switch lt {
	case TypeInteger, TypeAutonumber:
		if lt == TypeAutonumber {
			if _, ok := x.(string); ok {
				return "", true
			}
		}
		if f, ok := isNum(); !ok || f != math.Trunc(f) {
			return "应为整数", false
		}
	case TypeDecimal, TypeMoney, TypePercent:
		if _, ok := isNum(); ok {
			return "", true
		}
		if str, ok := x.(string); ok {
			if _, err := strconv.ParseFloat(str, 64); err == nil {
				return "", true
			}
		}
		return "应为数值（记录中为十进制字符串）", false
	case TypeBoolean:
		if _, ok := x.(bool); !ok {
			return "应为 true 或 false", false
		}
	case TypeEnum:
		str, ok := x.(string)
		if vals := enumValues(s); !ok || len(vals) > 0 && !slices.Contains(vals, str) {
			return "不是选项之一（可用：" + strings.Join(enumValues(s), "、") + "）", false
		}
	case TypeMultienum, TypeMultiuser, TypeMultiref, TypeMultifile, TypeJSON:
		return "", true
	default:
		if _, ok := x.(string); !ok {
			return "应为字符串", false
		}
	}
	return "", true
}

// cloudEventAttrs 是流程表达式中 event 的属性（CloudEvents 上下文属性、data 与平台扩展属性，第 5.7.2 节）。
var cloudEventAttrs = boolSet("id", "source", "type", "subject", "time", "specversion", "datacontenttype", "data",
	"zeokeeldepth", "zeokeelnoautomation")

// triggerScope 是触发事件的静态信息：schedule.on 各过滤器给出的平台事件形状与记录所属对象。
type triggerScope struct {
	shapes  []eventShape // 为空表示 data 的键不确定（有过滤器没写 type 或是自定义事件）
	objects []*Object    // data.record 所属的对象；为空表示不确定
}

func (v *validator) triggerScope(spec map[string]any) triggerScope {
	rev := naming.ReverseGroup(v.group) + "."
	var sc triggerScope
	dataKnown, objKnown := true, true
	s, _ := spec["schedule"].(map[string]any)
	on, ok := s["on"]
	if !ok {
		return sc
	}
	forEachEventFilter(map[string]any{"schedule": map[string]any{"on": on}}, func(_ string, with map[string]any) {
		typ, _ := with["type"].(string)
		shape, known := eventShapes[strings.TrimPrefix(typ, rev)]
		if !known || !strings.HasPrefix(typ, rev) {
			dataKnown, objKnown = false, false
			return
		}
		sc.shapes = append(sc.shapes, shape)
		if !shape.data["record"] {
			return
		}
		subj, _ := with["subject"].(string)
		_, name, _ := strings.Cut(subj, "/")
		var o *Object
		switch shape.subject {
		case "object":
			o = v.app.Object(name)
		case "approval":
			if ap := v.approval(name); ap != nil {
				o = v.app.Object(ap.Spec.Object)
			}
		}
		if o == nil {
			objKnown = false
			return
		}
		sc.objects = append(sc.objects, o)
	})
	if !dataKnown {
		sc.shapes = nil
	}
	if !objKnown {
		sc.objects = nil
	}
	return sc
}

// checkEventPaths 核对表达式中 event 的访问链（ADR-509）：event 是 dyn，写错的键运行时取值失败或得到空值。
func (v *validator) checkEventPaths(d *Document, ptr string, sc triggerScope, paths [][]string) {
	for _, p := range paths {
		if len(p) < 2 || p[0] != "event" {
			continue
		}
		if len(p) == 2 {
			if !cloudEventAttrs[p[1]] {
				v.errorf(CodeExpr, d, ptr, "event 没有属性 %q（可用：%s）", p[1], strings.Join(sortedBoolKeys(cloudEventAttrs), "、"))
			}
			continue
		}
		if p[1] != "data" || len(sc.shapes) == 0 {
			continue
		}
		keys := map[string]bool{}
		for _, sh := range sc.shapes {
			for k := range sh.data {
				keys[k] = true
			}
		}
		if len(p) == 3 {
			if !keys[p[2]] {
				v.errorf(CodeExpr, d, ptr, "触发事件的 data 中没有 %q（可用：%s）", p[2], strings.Join(sortedBoolKeys(keys), "、"))
			}
			continue
		}
		if len(p) == 4 && p[2] == "record" && len(sc.objects) > 0 && !naming.IsSystemColumn(p[3]) {
			found := false
			var names []string
			for _, o := range sc.objects {
				found = found || o.Field(p[3]) != nil
				names = append(names, o.Metadata.Name)
			}
			if !found {
				v.errorf(CodeExpr, d, ptr, "event.data.record 是 %s 的记录，没有字段 %q", strings.Join(names, " 或 "), p[3])
			}
		}
	}
}
