package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 事件触发的定时任务（第 21.13.2 节，ADR-284～286）的纯函数测试。

func intPtr(v int) *int { return &v }

func TestNormalizeRoutineTrigger(t *testing.T) {
	ok := []RoutineTrigger{
		{Kind: "schedule"},
		{Kind: "record", App: "crm", Object: "contract", Events: []string{"created"}},
		{Kind: "record", App: "crm", Object: "contract", Events: []string{"updated", "created", "updated"}, Fields: []string{"stage"},
			Filter: json.RawMessage(`{"and":[{"field":"stage","op":"eq","value":"signed"},{"field":"amount","op":"gt","value":"100000"}]}`)},
		{Kind: "date", App: "crm", Object: "contract", Field: "end_date", FieldType: "date", DaysBefore: intPtr(7)},
		{Kind: "todo"},
		{Kind: "todo", Source: "approval", App: "crm"},
	}
	for i, tr := range ok {
		if _, err := normalizeRoutineTrigger(tr); err != nil {
			t.Errorf("#%d 应合法：%v", i, err)
		}
	}
	got, _ := normalizeRoutineTrigger(ok[2])
	if strings.Join(got.Events, ",") != "created,updated" {
		t.Errorf("事件应去重并按固定顺序：%v", got.Events)
	}
	bad := []RoutineTrigger{
		{Kind: "nope"},
		{Kind: "record", Object: "contract", Events: []string{"created"}},
		{Kind: "record", App: "crm", Events: []string{"created"}},
		{Kind: "record", App: "crm", Object: "contract"},
		{Kind: "record", App: "crm", Object: "contract", Events: []string{"deleted"}},
		{Kind: "record", App: "crm", Object: "contract", Events: []string{"created"}, Fields: []string{"stage"}}, // fields 只对 updated
		{Kind: "record", App: "crm", Object: "contract", Events: []string{"created"}, Filter: json.RawMessage(`[1]`)},
		{Kind: "record", App: "Bad App", Object: "contract", Events: []string{"created"}},
		{Kind: "date", App: "crm", Object: "contract", FieldType: "date", DaysBefore: intPtr(7)},
		{Kind: "date", App: "crm", Object: "contract", Field: "end_date", FieldType: "text", DaysBefore: intPtr(7)},
		{Kind: "date", App: "crm", Object: "contract", Field: "end_date", FieldType: "date", DaysBefore: intPtr(400)},
		{Kind: "date", App: "crm", Object: "contract", Field: "end_date", FieldType: "date"},
		{Kind: "todo", Source: "mail"},
	}
	for i, tr := range bad {
		if _, err := normalizeRoutineTrigger(tr); err == nil {
			t.Errorf("#%d 应被拒绝：%+v", i, tr)
		}
	}
	// 条件数量上限 10
	conds := []string{}
	for range 11 {
		conds = append(conds, `{"field":"a","op":"eq","value":1}`)
	}
	if _, err := normalizeRoutineTrigger(RoutineTrigger{Kind: "record", App: "crm", Object: "c", Events: []string{"created"},
		Filter: json.RawMessage(`{"and":[` + strings.Join(conds, ",") + `]}`)}); err == nil {
		t.Error("条件超过 10 个应被拒绝")
	}
	// 显示名截断到 200 字（另加省略号）
	long := strings.Repeat("长", 300)
	got, err := normalizeRoutineTrigger(RoutineTrigger{Kind: "record", App: "crm", Object: "c", Events: []string{"created"},
		Filter: json.RawMessage(`{"field":"a","op":"eq","value":1}`), Labels: &RoutineTriggerLabels{Filter: long}})
	if err != nil || len([]rune(got.Labels.Filter)) != 201 || !strings.HasSuffix(got.Labels.Filter, "…") {
		t.Errorf("labels 应截断：%v %d", err, len([]rune(got.Labels.Filter)))
	}
}

func TestDescribeRoutineTrigger(t *testing.T) {
	daily := RoutineSchedule{Kind: "daily", Time: "09:00"}
	cases := []struct {
		tr   RoutineTrigger
		want string
	}{
		{RoutineTrigger{Kind: "schedule"}, "每天 09:00"},
		{RoutineTrigger{Kind: "record", App: "crm", Object: "contract", Events: []string{"created", "updated"},
			Filter: json.RawMessage(`{"field":"status","op":"eq","value":"signed"}`),
			Labels: &RoutineTriggerLabels{App: "客户管理", Object: "合同", Filter: "状态 等于 已签约"}}, "当「合同」新建或修改时，且 状态 等于 已签约"},
		{RoutineTrigger{Kind: "record", App: "crm", Object: "contract", Events: []string{"updated"}, Fields: []string{"stage"},
			Labels: &RoutineTriggerLabels{Object: "合同", Fields: "状态"}}, "当「合同」的 状态 变化时"},
		{RoutineTrigger{Kind: "record", App: "crm", Object: "contract", Events: []string{"transitioned"}}, "当「contract」状态流转时"},
		{RoutineTrigger{Kind: "date", App: "crm", Object: "contract", Field: "end_date", DaysBefore: intPtr(7),
			Labels: &RoutineTriggerLabels{Object: "合同", Field: "到期日"}}, "「合同」的 到期日 前 7 天（每天 09:00 检查）"},
		{RoutineTrigger{Kind: "date", App: "crm", Object: "contract", Field: "end_date", DaysBefore: intPtr(0)}, "「contract」的 end_date 当天（每天 09:00 检查）"},
		{RoutineTrigger{Kind: "todo"}, "收到新待办时"},
		{RoutineTrigger{Kind: "todo", Source: "approval"}, "收到新的审批待办时"},
	}
	for _, c := range cases {
		if got := describeRoutine(daily, c.tr); got != c.want {
			t.Errorf("describe(%+v) = %q，want %q", c.tr, got, c.want)
		}
	}
}

func TestRoutineEventWanted(t *testing.T) {
	tr := RoutineTrigger{Kind: "record", Events: []string{"created", "updated"}, Fields: []string{"stage"}}
	if !routineEventWanted(tr, "created", nil) {
		t.Error("created 应触发")
	}
	if routineEventWanted(tr, "transitioned", nil) {
		t.Error("未选择的事件不应触发")
	}
	if routineEventWanted(tr, "updated", []string{"amount"}) {
		t.Error("只关注 stage 变化")
	}
	if !routineEventWanted(tr, "updated", []string{"amount", "stage"}) {
		t.Error("stage 变化应触发")
	}
	if !routineEventWanted(RoutineTrigger{Kind: "record", Events: []string{"updated"}}, "updated", []string{"x"}) {
		t.Error("没有限定字段时任何修改都触发")
	}
}

func TestRoutineDueFilter(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, loc)
	user := json.RawMessage(`{"field":"stage","op":"eq","value":"signed"}`)
	f := routineDueFilter(RoutineTrigger{Field: "end_date", FieldType: "date", DaysBefore: intPtr(7), Filter: user}, now, loc)
	want := `{"and":[{"field":"end_date","op":"eq","value":"2026-12-22"},{"field":"stage","op":"eq","value":"signed"}]}`
	if string(f) != want {
		t.Errorf("date filter = %s", f)
	}
	f = routineDueFilter(RoutineTrigger{Field: "due_at", FieldType: "datetime", DaysBefore: intPtr(1)}, now, loc)
	want = `{"and":[{"field":"due_at","op":"gte","value":"2026-12-15T16:00:00Z"},{"field":"due_at","op":"lt","value":"2026-12-16T16:00:00Z"}]}`
	if string(f) != want {
		t.Errorf("datetime filter = %s", f)
	}
	m := routineMatchFilter("0193a5c0-0000-7000-8000-000000000001", user)
	if string(m) != `{"and":[{"field":"id","op":"eq","value":"0193a5c0-0000-7000-8000-000000000001"},{"field":"stage","op":"eq","value":"signed"}]}` {
		t.Errorf("match filter = %s", m)
	}
	if string(routineMatchFilter("x", nil)) != `{"field":"id","op":"eq","value":"x"}` {
		t.Error("无条件时只按 id")
	}
}

func TestRoutineEventReason(t *testing.T) {
	cases := map[string]string{"created": "已新建", "updated": "已修改", "transitioned": "状态已变化", "date": "", "todo": ""}
	for ev, want := range cases {
		if got := routineEventVerb(ev); got != want {
			t.Errorf("%s → %q", ev, got)
		}
	}
}
