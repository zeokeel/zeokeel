package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 事件触发的定时任务（第 21.13.2 节，ADR-284～286）：除 "按时间" 外可以 "当发生某事时" 触发——
//   - record：应用记录新建 / 修改 / 状态流转（第 5.7.2 节事件），条件用第 7.2.1 节过滤语法；
//   - date：日期字段到期前 N 天（每天检查时间复用 schedule 的 "每天 HH:MM"）；
//   - todo：本人收到新的待办（platform.todo）。
// 判定一律以员工身份经 RoutineRecordSource（cmd 注入，背后是 <app>.<object>.query）完成：查不到 = 不可读或不满足条件 = 不触发。
// 本文件前半部分是纯函数（校验、描述、过滤条件拼装），后半部分是源接口与注入。

// 触发方式。
const (
	RoutineTriggerSchedule = "schedule"
	RoutineTriggerRecord   = "record"
	RoutineTriggerDate     = "date"
	RoutineTriggerTodo     = "todo"

	routineTriggerMaxConds  = 10
	routineTriggerMaxFields = 10
	routineTriggerLabelMax  = 200
	routineDateMaxRecords   = 50
	routineTodoBatch        = 20
	routineTodoLookback     = 10 * time.Minute

	// SettingAgentEventTriggersPerHour 是每员工每小时事件触发上限（默认 60）。
	SettingAgentEventTriggersPerHour = "agent.event_triggers_per_hour"
	defaultEventTriggersPerHour      = 60
)

// routineRecordEvents 是可选的记录事件（固定顺序，用于规整与描述）。
var routineRecordEvents = []string{"created", "updated", "transitioned"}

// RoutineTriggerLabels 是界面保存时一并提交的业务显示名（只用于描述，不参与判定，ADR-286）。
type RoutineTriggerLabels struct {
	App    string `json:"app,omitempty"`
	Object string `json:"object,omitempty"`
	Field  string `json:"field,omitempty"`
	Fields string `json:"fields,omitempty"`
	Filter string `json:"filter,omitempty"`
}

// RoutineTrigger 是定时任务的触发方式（agent_routine.trigger）。
type RoutineTrigger struct {
	Kind       string                `json:"kind"`
	App        string                `json:"app,omitempty"`
	Object     string                `json:"object,omitempty"`
	Events     []string              `json:"events,omitempty"`
	Fields     []string              `json:"fields,omitempty"`
	Filter     json.RawMessage       `json:"filter,omitempty"`
	Field      string                `json:"field,omitempty"`
	FieldType  string                `json:"fieldType,omitempty"`
	DaysBefore *int                  `json:"daysBefore,omitempty"`
	Source     string                `json:"source,omitempty"`
	Labels     *RoutineTriggerLabels `json:"labels,omitempty"`
}

func (t RoutineTrigger) isEvent() bool {
	return t.Kind == RoutineTriggerRecord || t.Kind == RoutineTriggerTodo
}

func routineTriggerErr(field, msg string) error {
	return validation("trigger."+field, reasonInvalid, msg)
}

// countFilterConds 统计过滤条件中的条件数与嵌套深度（第 7.2.1 节节点：条件 / and / or / not）。
func countFilterConds(v any, depth int) (int, int, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return 0, 0, false
	}
	if _, ok := m["field"]; ok {
		return 1, depth, true
	}
	var kids []any
	switch {
	case m["and"] != nil:
		kids, ok = m["and"].([]any)
	case m["or"] != nil:
		kids, ok = m["or"].([]any)
	case m["not"] != nil:
		kids, ok = []any{m["not"]}, true
	default:
		return 0, 0, false
	}
	if !ok {
		return 0, 0, false
	}
	n, maxD := 0, depth
	for _, k := range kids {
		c, d, ok := countFilterConds(k, depth+1)
		if !ok {
			return 0, 0, false
		}
		n += c
		maxD = max(maxD, d)
	}
	return n, maxD, true
}

func truncLabel(s string) string {
	return truncRunes(strings.TrimSpace(s), routineTriggerLabelMax)
}

// normalizeRoutineTrigger 校验并规整触发方式。
func normalizeRoutineTrigger(in RoutineTrigger) (RoutineTrigger, error) {
	out := RoutineTrigger{Kind: strings.TrimSpace(in.Kind)}
	if out.Kind == "" {
		out.Kind = RoutineTriggerSchedule
	}
	if in.Labels != nil {
		out.Labels = &RoutineTriggerLabels{App: truncLabel(in.Labels.App), Object: truncLabel(in.Labels.Object),
			Field: truncLabel(in.Labels.Field), Fields: truncLabel(in.Labels.Fields), Filter: truncLabel(in.Labels.Filter)}
	}
	appObj := func() error {
		out.App, out.Object = strings.TrimSpace(in.App), strings.TrimSpace(in.Object)
		if !grantAppKeyRe.MatchString(out.App) {
			return routineTriggerErr("app", "请选择应用")
		}
		if !apiNameRE.MatchString(out.Object) {
			return routineTriggerErr("object", "请选择对象")
		}
		return nil
	}
	filter := func() error {
		f := bytes.TrimSpace(in.Filter)
		if len(f) == 0 || string(f) == "null" {
			return nil
		}
		var v any
		if json.Unmarshal(f, &v) != nil {
			return routineTriggerErr("filter", "条件格式不正确")
		}
		n, depth, ok := countFilterConds(v, 1)
		if !ok {
			return routineTriggerErr("filter", "条件格式不正确")
		}
		if n > routineTriggerMaxConds || depth > 5 {
			return routineTriggerErr("filter", fmt.Sprintf("条件最多 %d 个", routineTriggerMaxConds))
		}
		if n > 0 {
			out.Filter = json.RawMessage(f)
		}
		return nil
	}
	switch out.Kind {
	case RoutineTriggerSchedule:
		out.Labels = nil
		return out, nil
	case RoutineTriggerRecord:
		if err := appObj(); err != nil {
			return out, err
		}
		for _, e := range routineRecordEvents {
			if slices.Contains(in.Events, e) {
				out.Events = append(out.Events, e)
			}
		}
		for _, e := range in.Events {
			if !slices.Contains(routineRecordEvents, e) {
				return out, routineTriggerErr("events", "只支持 新建 / 修改 / 状态变化")
			}
		}
		if len(out.Events) == 0 {
			return out, routineTriggerErr("events", "请至少选择一种情况（新建 / 修改 / 状态变化）")
		}
		if len(in.Fields) > 0 {
			if !slices.Contains(out.Events, "updated") {
				return out, routineTriggerErr("fields", "只有选择 \"修改\" 时才能限定字段")
			}
			if len(in.Fields) > routineTriggerMaxFields {
				return out, routineTriggerErr("fields", fmt.Sprintf("最多限定 %d 个字段", routineTriggerMaxFields))
			}
			for _, f := range in.Fields {
				if !apiNameRE.MatchString(f) {
					return out, routineTriggerErr("fields", "字段无效")
				}
				if !slices.Contains(out.Fields, f) {
					out.Fields = append(out.Fields, f)
				}
			}
		}
		return out, filter()
	case RoutineTriggerDate:
		if err := appObj(); err != nil {
			return out, err
		}
		out.Field = strings.TrimSpace(in.Field)
		if !apiNameRE.MatchString(out.Field) {
			return out, routineTriggerErr("field", "请选择日期字段")
		}
		out.FieldType = in.FieldType
		if out.FieldType != "date" && out.FieldType != "datetime" {
			return out, routineTriggerErr("field", "只能选择日期或日期时间字段")
		}
		if in.DaysBefore == nil || *in.DaysBefore < 0 || *in.DaysBefore > 365 {
			return out, routineTriggerErr("daysBefore", "提前天数为 0–365")
		}
		d := *in.DaysBefore
		out.DaysBefore = &d
		return out, filter()
	case RoutineTriggerTodo:
		out.Source = strings.TrimSpace(in.Source)
		if out.Source != "" && out.Source != "approval" && out.Source != "cc" && out.Source != "external" {
			return out, routineTriggerErr("source", "待办来源只能是 审批 / 抄送 / 外部系统")
		}
		if app := strings.TrimSpace(in.App); app != "" {
			if !grantAppKeyRe.MatchString(app) {
				return out, routineTriggerErr("app", "应用无效")
			}
			out.App = app
		}
		return out, nil
	}
	return out, routineTriggerErr("kind", "触发方式只能是 按时间 / 记录新建或变化 / 日期快到时 / 收到新待办")
}

func labelOr(l *RoutineTriggerLabels, pick func(*RoutineTriggerLabels) string, fallback string) string {
	if l != nil {
		if v := pick(l); v != "" {
			return v
		}
	}
	return fallback
}

// bounded: 只读常量表，初始化后不再写入。
var routineEventWords = map[string]string{"created": "新建", "updated": "修改", "transitioned": "状态流转"}

// describeRoutine 返回定时任务触发方式的中文描述（列表、确认卡、管理端）。
func describeRoutine(s RoutineSchedule, t RoutineTrigger) string {
	switch t.Kind {
	case RoutineTriggerRecord:
		obj := labelOr(t.Labels, func(l *RoutineTriggerLabels) string { return l.Object }, t.Object)
		var b strings.Builder
		if len(t.Events) == 1 && t.Events[0] == "updated" && len(t.Fields) > 0 {
			fields := labelOr(t.Labels, func(l *RoutineTriggerLabels) string { return l.Fields }, strings.Join(t.Fields, "、"))
			fmt.Fprintf(&b, "当「%s」的 %s 变化时", obj, fields)
		} else {
			words := make([]string, 0, len(t.Events))
			for _, e := range t.Events {
				words = append(words, routineEventWords[e])
			}
			fmt.Fprintf(&b, "当「%s」%s时", obj, strings.Join(words, "或"))
		}
		if len(t.Filter) > 0 {
			cond := labelOr(t.Labels, func(l *RoutineTriggerLabels) string { return l.Filter }, "满足设定的条件")
			b.WriteString("，且 " + cond)
		}
		return b.String()
	case RoutineTriggerDate:
		obj := labelOr(t.Labels, func(l *RoutineTriggerLabels) string { return l.Object }, t.Object)
		field := labelOr(t.Labels, func(l *RoutineTriggerLabels) string { return l.Field }, t.Field)
		when := "当天"
		if t.DaysBefore != nil && *t.DaysBefore > 0 {
			when = fmt.Sprintf("前 %d 天", *t.DaysBefore)
		}
		out := fmt.Sprintf("「%s」的 %s %s（每天 %s 检查）", obj, field, when, s.Time)
		if len(t.Filter) > 0 {
			out += "，且 " + labelOr(t.Labels, func(l *RoutineTriggerLabels) string { return l.Filter }, "满足设定的条件")
		}
		return out
	case RoutineTriggerTodo:
		switch t.Source {
		case "approval":
			return "收到新的审批待办时"
		case "cc":
			return "收到新的抄送待阅时"
		case "external":
			return "收到外部系统的新待办时"
		}
		return "收到新待办时"
	}
	return describeRoutineSchedule(s)
}

// routineEventWanted 报告记录事件是否是该定时任务关注的（事件类型、限定字段）。
func routineEventWanted(t RoutineTrigger, event string, changed []string) bool {
	if !slices.Contains(t.Events, event) {
		return false
	}
	if event != "updated" || len(t.Fields) == 0 {
		return true
	}
	return slices.ContainsFunc(t.Fields, func(f string) bool { return slices.Contains(changed, f) })
}

// routineEventVerb 是记录事件的中文动词（对话消息与目标里的 "触发原因"）。
func routineEventVerb(event string) string {
	switch event {
	case "created":
		return "已新建"
	case "updated":
		return "已修改"
	case "transitioned":
		return "状态已变化"
	}
	return ""
}

func andFilter(nodes ...json.RawMessage) json.RawMessage {
	kept := make([]json.RawMessage, 0, len(nodes))
	for _, n := range nodes {
		if len(bytes.TrimSpace(n)) > 0 {
			kept = append(kept, n)
		}
	}
	if len(kept) == 1 {
		return kept[0]
	}
	b, _ := json.Marshal(map[string]any{"and": kept})
	return b
}

func condNode(field, op string, value any) json.RawMessage {
	b, _ := json.Marshal(struct {
		Field string `json:"field"`
		Op    string `json:"op"`
		Value any    `json:"value"`
	}{field, op, value})
	return b
}

// routineMatchFilter 是判定一条记录的过滤条件：id = 记录 ID AND 员工设定的条件。
func routineMatchFilter(recordID string, filter json.RawMessage) json.RawMessage {
	return andFilter(condNode("id", "eq", recordID), filter)
}

// routineDueFilter 是日期触发的过滤条件：字段落在 "今天 + daysBefore"（loc 的自然日）AND 员工设定的条件。
// date 字段用 eq；datetime 字段用该自然日的 [gte, lt) 区间（UTC）。
func routineDueFilter(t RoutineTrigger, now time.Time, loc *time.Location) json.RawMessage {
	days := 0
	if t.DaysBefore != nil {
		days = *t.DaysBefore
	}
	local := now.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, days)
	if t.FieldType == "datetime" {
		return andFilter(condNode(t.Field, "gte", day.UTC().Format(time.RFC3339)),
			condNode(t.Field, "lt", day.AddDate(0, 0, 1).UTC().Format(time.RFC3339)), t.Filter)
	}
	return andFilter(condNode(t.Field, "eq", day.Format("2006-01-02")), t.Filter)
}

// ---- 数据源（cmd 注入） ----

// RoutineRecordRef 是一条命中的记录（标题用于对话消息与运行记录）。
type RoutineRecordRef struct {
	ID    uuid.UUID
	Title string
}

// RoutineRecordSource 以员工身份查询应用记录（cmd 以 registry 的 <app>.<object>.query 与数据模型实现，第 3.3 节跨层接口）。
// 不可读（forbidden / not_found）时返回 ok=false 或空列表、err=nil；其他错误原样返回（事件任务会重试）。
type RoutineRecordSource interface {
	// QueryRecords 返回对象显示名与命中 filter 的记录（最多 limit 条）。
	QueryRecords(ctx context.Context, p *contract.Principal, app, object string, filter json.RawMessage, limit int) (objectTitle string, recs []RoutineRecordRef, err error)
}

// bounded: 按 *Service 实例一项（进程内只有一个 Service），设置为 nil 时删除。
var routineSources sync.Map // *Service → RoutineRecordSource

// SetRoutineRecordSource 注入记录查询源（cmd 的 wire_routine；测试注入 fake）。
func (s *Service) SetRoutineRecordSource(src RoutineRecordSource) {
	if src == nil {
		routineSources.Delete(s)
		return
	}
	routineSources.Store(s, src)
}

func (s *Service) routineRecordSource() RoutineRecordSource {
	if v, ok := routineSources.Load(s); ok {
		return v.(RoutineRecordSource)
	}
	return nil
}

// routinePrincipal 是判定条件用的员工身份（ChannelAgent，数据权限与员工本人相同）。
// 只允许 <app>.<object>.query 这一个只读能力，来源按员工指令（user_directive）：条件是员工本人设定的，
// 只读、低风险的查询不弹确认卡；若按 autonomous，查询本身会挂起等确认，触发永远无法判定（ADR-284）。
// 触发后建出的任务仍是 routine 来源，写操作一律确认卡，不受影响。
func routinePrincipal(userID, routineID uuid.UUID, app, object string) *contract.Principal {
	return &contract.Principal{
		UserID:      userID,
		ClientID:    "agent:routine:" + routineID.String(),
		Channel:     contract.ChannelAgent,
		AllowedCaps: []string{app + "." + object + ".query"},
		AgentOrigin: contract.AgentOriginUserDirective,
		Env:         contract.EnvProd,
	}
}
