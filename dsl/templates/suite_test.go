package templates

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// spec 是对一个业务模板的验收要求：对象清单、至少一个需要审批的流转、按记录事件发通知的流程与定时提醒。
type spec struct {
	objects  []string
	approval string // "<对象>.<流转>"：该流转需要审批
	roles    []string
}

// suites 列出模板库扩充（产品改版 v2 第 6 项）中的业务模板。crm、oa 另有专门测试。
var suites = map[string]spec{
	"expense": {objects: []string{"expense_category", "expense_claim", "expense_line", "payment", "budget"},
		approval: "expense_claim.approve", roles: []string{"employee", "dept_manager", "finance", "cfo"}},
	"purchase": {objects: []string{"supplier", "purchase_request", "request_line", "purchase_order", "order_line", "goods_receipt", "receipt_line"},
		approval: "purchase_request.submit", roles: []string{"requester", "dept_manager", "buyer", "finance"}},
	"asset": {objects: []string{"asset", "asset_category", "asset_assignment", "maintenance", "stocktake", "stocktake_line"},
		approval: "asset_assignment.submit", roles: []string{"asset_admin", "employee", "dept_manager"}},
	"itsm": {objects: []string{"ticket", "service_category", "ticket_activity", "kb_article"},
		roles: []string{"requester", "agent", "it_manager"}},
	"project": {objects: []string{"project", "milestone", "task", "timesheet", "issue"}, approval: "project.submit",
		roles: []string{"pm", "member", "executive"}},
	"recruit": {objects: []string{"job_requisition", "candidate", "interview", "offer", "onboarding_task"},
		approval: "offer.submit", roles: []string{"hr", "hiring_manager", "interviewer"}},
	"contract": {objects: []string{"contract", "counterparty", "payment_plan", "performance_record"},
		approval: "contract.submit", roles: []string{"drafter", "legal", "finance", "manager"}},
	"inventory": {objects: []string{"item", "warehouse", "stock_balance", "stock_in", "stock_in_line", "stock_out", "stock_out_line"},
		approval: "stock_out.submit", roles: []string{"warehouse_keeper", "requester", "manager"}},
	"visitor": {objects: []string{"visit", "visitor", "check_in", "visit_request"}, approval: "visit.confirm",
		roles: []string{"employee", "reception", "security"}},
	"inspection": {objects: []string{"inspection_plan", "inspection_task", "check_item", "inspection_result", "nonconformance"},
		approval: "nonconformance.close", roles: []string{"inspector", "quality_manager", "rectifier"}},
}

func TestSuitesListed(t *testing.T) {
	for _, n := range Names() {
		if _, ok := suites[n]; !ok && n != "crm" && n != "oa" {
			t.Errorf("模板 %s 没有验收要求（suites）", n)
		}
	}
}

// TestSuiteModel：对象、角色清单符合预期；要求的流转需要审批，审批存在且锁定记录。
func TestSuiteModel(t *testing.T) {
	for name, sp := range suites {
		t.Run(name, func(t *testing.T) {
			app := mustApp(t, name)
			var objs, roles []string
			for _, o := range app.Objects {
				objs = append(objs, o.Metadata.Name)
			}
			for _, r := range app.Roles {
				roles = append(roles, r.Metadata.Name)
			}
			if !slices.Equal(sortedCopy(objs), sortedCopy(sp.objects)) {
				t.Errorf("对象 = %v，期望 %v", objs, sp.objects)
			}
			if !slices.Equal(sortedCopy(roles), sortedCopy(sp.roles)) {
				t.Errorf("角色 = %v，期望 %v", roles, sp.roles)
			}
			if sp.approval == "" {
				return
			}
			obj, tr, _ := strings.Cut(sp.approval, ".")
			o := app.Object(obj)
			if o == nil || o.Spec.StateMachine == nil {
				t.Fatalf("%s 应有状态机", obj)
			}
			var found *dsl.Transition
			for i := range o.Spec.StateMachine.Transitions {
				if o.Spec.StateMachine.Transitions[i].Name == tr {
					found = &o.Spec.StateMachine.Transitions[i]
				}
			}
			if found == nil || found.Approval == nil {
				t.Fatalf("流转 %s 应需要审批", sp.approval)
			}
			ap := approvalNamed(app, found.Approval.Name)
			if ap == nil || ap.Spec.Object != obj || ap.Spec.LockRecord == nil || !*ap.Spec.LockRecord {
				t.Errorf("审批 %s 应存在、属于 %s 并锁定记录", found.Approval.Name, obj)
			}
		})
	}
}

// TestCompleteness：每个业务模板都是完整可用的应用——
// 对象有自动编号、计算字段（公式或汇总）、校验规则；角色有行级范围与字段权限；
// 有状态机与审批；有事件通知流程与定时提醒；每个对象有表单、表格视图并出现在导航中；至少一个报表（dashboard）视图；
// 全部资源有中文标题，对象与流程有说明。
func TestCompleteness(t *testing.T) {
	for name := range suites {
		t.Run(name, func(t *testing.T) {
			app := mustApp(t, name)
			if app.Application.Metadata.Description == "" {
				t.Errorf("Application 缺少说明")
			}
			var autonumber, formula, rollup, validations, defaults int
			for _, o := range app.Objects {
				if o.Metadata.Title == "" || o.Metadata.Description == "" {
					t.Errorf("对象 %s 缺少标题或说明", o.Metadata.Name)
				}
				if len(o.Spec.Schema.XValidations) > 0 {
					validations++
				}
				for _, p := range o.Spec.Schema.Properties {
					fname, f := p.Name, p.Schema
					if f.Title == "" {
						t.Errorf("%s.%s 缺少标题", o.Metadata.Name, fname)
					}
					if f.XAutonumber != nil {
						autonumber++
					}
					if f.XFormula != "" {
						formula++
					}
					if f.XRollup != nil {
						rollup++
					}
					if len(f.XValidations) > 0 {
						validations++
					}
					if f.Default != nil {
						defaults++
					}
				}
			}
			if autonumber == 0 || formula == 0 || validations == 0 {
				t.Errorf("应有自动编号（%d）、公式（%d）、校验规则（%d）", autonumber, formula, validations)
			}
			if len(app.Objects) > 1 && rollup == 0 {
				t.Errorf("多对象模板应有汇总字段")
			}
			// 角色：至少一个角色有行级范围限制（非 all），至少一个条目有字段权限，至少一个条目有 when。
			rowLimited, fieldLimited, when := false, false, false
			for _, r := range app.Roles {
				if r.Metadata.Title == "" || r.Metadata.Description == "" {
					t.Errorf("角色 %s 缺少标题或说明", r.Metadata.Name)
				}
				for _, p := range r.Spec.Permissions {
					for _, rs := range p.Rows {
						rowLimited = rowLimited || rs.Scope != "all"
					}
					fieldLimited = fieldLimited || p.Fields != nil
					when = when || p.When != ""
				}
			}
			if !rowLimited || !fieldLimited || !when {
				t.Errorf("角色应覆盖行级范围（%v）、字段权限（%v）、动作条件 when（%v）", rowLimited, fieldLimited, when)
			}
			// 流程：至少一个事件触发的通知流程，至少一个定时流程。
			eventNotify, cron := false, false
			for _, w := range app.Workflows {
				src := app.Doc(w).Source
				if w.Metadata.Title == "" || w.Metadata.Description == "" {
					t.Errorf("流程 %s 缺少标题或说明", w.Metadata.Name)
				}
				if strings.Contains(src, "platform.notification.send") && strings.Contains(src, "on:") {
					eventNotify = true
				}
				cron = cron || strings.Contains(src, "cron:")
			}
			if !eventNotify || !cron {
				t.Errorf("应有事件通知流程（%v）与定时提醒（%v）", eventNotify, cron)
			}
			if sp := suites[name]; sp.approval != "" && len(app.Approvals) == 0 {
				t.Errorf("应有审批")
			}
			if len(app.Objects[0].Spec.Schema.Properties) == 0 {
				t.Errorf("对象没有字段")
			}
			boardOrCal := false
			for _, v := range app.Views {
				boardOrCal = boardOrCal || v.Spec.Type == "kanban" || v.Spec.Type == "calendar"
			}
			if !boardOrCal {
				t.Errorf("应至少有一个看板或日历视图（第 14.8.2 节）")
			}
			sm := false
			for _, o := range app.Objects {
				sm = sm || o.Spec.StateMachine != nil
			}
			if !sm {
				t.Errorf("应有状态机")
			}
			for _, ap := range app.Approvals {
				if ap.Metadata.Title == "" {
					t.Errorf("审批 %s 缺少标题", ap.Metadata.Name)
				}
			}
			objs := make([]string, 0, len(app.Objects))
			for _, o := range app.Objects {
				objs = append(objs, o.Metadata.Name)
			}
			checkUI(t, app, objs)
			dash := 0
			for _, v := range app.Views {
				if v.Metadata.Title == "" {
					t.Errorf("视图 %s 缺少标题", v.Metadata.Name)
				}
				if v.Spec.Type == "dashboard" {
					dash++
				}
			}
			if dash == 0 {
				t.Errorf("应至少有一个报表（dashboard）视图")
			}
			// 每个视图都出现在导航中（不留孤立视图）。
			inNav := map[string]bool{}
			var walk func(items []dsl.NavItem)
			walk = func(items []dsl.NavItem) {
				for _, it := range items {
					inNav[it.View] = true
					walk(it.Children)
				}
			}
			walk(app.Navigation.Spec.Items)
			for _, v := range app.Views {
				if v.Spec.Type != "detail" && !inNav[v.Metadata.Name] {
					t.Errorf("视图 %s 不在导航中", v.Metadata.Name)
				}
			}
			for _, f := range app.Forms {
				if f.Metadata.Title == "" {
					t.Errorf("表单 %s 缺少标题", f.Metadata.Name)
				}
			}
			_ = defaults
		})
	}
}

// 第 7.4 节：聚合的 groupBy 可以是 enum、user、department、ref、boolean，或日期字段的截断。
var groupable = map[dsl.LogicalType]bool{dsl.TypeEnum: true, dsl.TypeUser: true, dsl.TypeDepartment: true,
	dsl.TypeRef: true, dsl.TypeBoolean: true}

var numeric = map[dsl.LogicalType]bool{dsl.TypeInteger: true, dsl.TypeDecimal: true, dsl.TypeMoney: true,
	dsl.TypePercent: true}

var systemFieldTypes = map[string]dsl.LogicalType{
	"id": dsl.TypeText, "created_at": dsl.TypeDatetime, "updated_at": dsl.TypeDatetime, "created_by": dsl.TypeUser,
	"updated_by": dsl.TypeUser, "owner_id": dsl.TypeUser,
}

func fieldType(o *dsl.Object, name string) (dsl.LogicalType, bool) {
	if lt, ok := systemFieldTypes[name]; ok {
		return lt, true
	}
	f := o.Field(name)
	if f == nil {
		return "", false
	}
	return f.LogicalType()
}

// TestDashboards：仪表盘部件的 aggregate 参数符合第 7.4 节（DSL 校验不检查 aggregate 的内容，在此补上）：
// 指标函数合法、sum / avg 作用于数值字段、groupBy ≤ 3 且为可分组类型或日期截断、过滤与排序引用存在的字段。
func TestDashboards(t *testing.T) {
	for _, name := range Names() {
		app := mustApp(t, name)
		for _, v := range app.Views {
			if v.Spec.Type != "dashboard" {
				continue
			}
			o := app.Object(v.Spec.Object)
			where := func(i int) string { return fmt.Sprintf("%s/%s 部件 %d", name, v.Metadata.Name, i) }
			if v.Spec.Dashboard == nil || len(v.Spec.Dashboard.Widgets) == 0 {
				t.Errorf("%s/%s: 仪表盘没有部件", name, v.Metadata.Name)
				continue
			}
			for i, w := range v.Spec.Dashboard.Widgets {
				wo := o
				if w.Object != "" {
					if wo = app.Object(w.Object); wo == nil {
						t.Errorf("%s: 对象 %s 不存在", where(i), w.Object)
						continue
					}
				}
				switch {
				case w.Type == "pivot":
					// 透视部件：分组与指标由 DSL 校验（ADR-088）；这里只检查可分组类型
					checkPivotGroups(t, where(i), wo, w.Pivot)
				case len(w.Sources) > 0:
					// 多来源部件：每个来源按自己的对象检查（ADR-088）
					for alias, src := range w.Sources {
						so := app.Object(src.Object)
						if so == nil {
							t.Errorf("%s: 来源 %s 的对象 %s 不存在", where(i), alias, src.Object)
							continue
						}
						checkWidgetAggregate(t, where(i)+" 来源 "+alias, app, so, w.Type, src.Aggregate)
					}
				default:
					checkWidgetAggregate(t, where(i), app, wo, w.Type, w.Aggregate)
				}
			}
			if v.Spec.Filter != nil {
				var walk func(n *dsl.FilterNode)
				walk = func(n *dsl.FilterNode) {
					if n.Field != "" {
						if _, ok := fieldType(o, n.Field); !ok {
							t.Errorf("%s/%s: 视图过滤引用不存在的字段 %s", name, v.Metadata.Name, n.Field)
						}
					}
					for i := range n.And {
						walk(&n.And[i])
					}
					for i := range n.Or {
						walk(&n.Or[i])
					}
					if n.Not != nil {
						walk(n.Not)
					}
				}
				walk(v.Spec.Filter)
			}
		}
	}
}

// checkWidgetAggregate 检查一个 aggregate 参数（第 7.4 节）。
func checkWidgetAggregate(t *testing.T, where string, app *dsl.App, o *dsl.Object, wtype string, ag map[string]any) {
	t.Helper()
	fns := []string{"count", "count_distinct", "sum", "avg", "min", "max"}
	truncs := []string{"day", "week", "month", "quarter", "year"}
	aliases := map[string]bool{}
	metrics, _ := ag["metrics"].([]any)
	if len(metrics) == 0 {
		t.Errorf("%s: 缺少 metrics", where)
	}
	for _, m := range metrics {
		mm, _ := m.(map[string]any)
		fn, _ := mm["fn"].(string)
		as, _ := mm["as"].(string)
		field, _ := mm["field"].(string)
		if !slices.Contains(fns, fn) || as == "" {
			t.Errorf("%s: 指标 %v 不合法", where, mm)
		}
		aliases[as] = true
		if fn != "count" || field != "" {
			lt, ok := fieldType(o, field)
			if !ok || (fn == "sum" || fn == "avg") && !numeric[lt] {
				t.Errorf("%s: 指标 %s(%s) 的字段不存在或不是数值", where, fn, field)
			}
		}
	}
	groups, _ := ag["groupBy"].([]any)
	if len(groups) > 3 {
		t.Errorf("%s: groupBy 超过 3 个", where)
	}
	if (wtype == "bar" || wtype == "line" || wtype == "pie") && len(groups) == 0 {
		t.Errorf("%s: %s 部件需要 groupBy", where, wtype)
	}
	for _, g := range groups {
		switch g := g.(type) {
		case string:
			lt, ok := fieldType(o, g)
			if !ok || !groupable[lt] {
				t.Errorf("%s: groupBy %s 不是可分组字段（%s）", where, g, lt)
			}
			aliases[g] = true
		case map[string]any:
			f, _ := g["field"].(string)
			tr, _ := g["trunc"].(string)
			lt, ok := fieldType(o, f)
			if !ok || lt != dsl.TypeDate && lt != dsl.TypeDatetime || !slices.Contains(truncs, tr) {
				t.Errorf("%s: 日期截断分组 %v 不合法", where, g)
			}
			aliases[f] = true
		default:
			t.Errorf("%s: groupBy 项 %v 不合法", where, g)
		}
	}
	if sorts, _ := ag["sort"].([]any); len(sorts) > 0 {
		for _, s := range sorts {
			f, _ := s.(map[string]any)["field"].(string)
			if !aliases[f] {
				t.Errorf("%s: sort 只能引用指标别名或分组字段：%s", where, f)
			}
		}
	}
	if f, ok := ag["filter"].(map[string]any); ok {
		checkFilterFieldsIn(t, where, app, o, f)
	}
}

// checkPivotGroups 检查透视部件的分组字段为可分组类型或日期截断。
func checkPivotGroups(t *testing.T, where string, o *dsl.Object, p *dsl.PivotView) {
	t.Helper()
	if p == nil {
		t.Errorf("%s: pivot 部件缺少 pivot 配置", where)
		return
	}
	for _, g := range append(append([]dsl.GroupBy{}, p.Rows...), p.Columns...) {
		lt, ok := fieldType(o, g.Field)
		if !ok || (g.Trunc == "" && !groupable[lt]) || (g.Trunc != "" && lt != dsl.TypeDate && lt != dsl.TypeDatetime) {
			t.Errorf("%s: 透视分组 %v 不合法（%s）", where, g, lt)
		}
	}
}

// checkFilterFieldsIn 同 checkFilterFields，另接受 <ref 字段>.<目标字段>（一层，第 7.2.1 节）。
func checkFilterFieldsIn(t *testing.T, where string, app *dsl.App, o *dsl.Object, f map[string]any) {
	t.Helper()
	if field, ok := f["field"].(string); ok {
		ok := false
		if ref, sub, dotted := strings.Cut(field, "."); dotted {
			if rf := o.Field(ref); rf != nil && rf.XRef != nil {
				if to := app.Object(rf.XRef.Object); to != nil {
					_, ok = fieldType(to, sub)
				}
			}
		} else {
			_, ok = fieldType(o, field)
		}
		if !ok {
			t.Errorf("%s: 过滤引用不存在的字段 %s", where, field)
		}
	}
	for _, k := range []string{"and", "or"} {
		if xs, ok := f[k].([]any); ok {
			for _, x := range xs {
				if m, ok := x.(map[string]any); ok {
					checkFilterFieldsIn(t, where, app, o, m)
				}
			}
		}
	}
	if m, ok := f["not"].(map[string]any); ok {
		checkFilterFieldsIn(t, where, app, o, m)
	}
}

func checkFilterFields(t *testing.T, where string, o *dsl.Object, f map[string]any) {
	t.Helper()
	if field, ok := f["field"].(string); ok {
		if _, ok := fieldType(o, field); !ok {
			t.Errorf("%s: 过滤引用不存在的字段 %s", where, field)
		}
	}
	for _, k := range []string{"and", "or"} {
		if xs, ok := f[k].([]any); ok {
			for _, x := range xs {
				if m, ok := x.(map[string]any); ok {
					checkFilterFields(t, where, o, m)
				}
			}
		}
	}
	if m, ok := f["not"].(map[string]any); ok {
		checkFilterFields(t, where, o, m)
	}
}

// TestWorkflowQueries：流程中调用 <app>.<对象>.query 的过滤只引用存在的字段（DSL 校验不检查 args 的内容）。
func TestWorkflowQueries(t *testing.T) {
	for _, name := range Names() {
		app := mustApp(t, name)
		for _, w := range app.Workflows {
			var walk func(v any)
			walk = func(v any) {
				switch x := v.(type) {
				case map[string]any:
					if c, ok := x["capability"].(string); ok && strings.HasPrefix(c, name+".") {
						parts := strings.Split(c, ".")
						o := app.Object(parts[1])
						if len(parts) != 3 || o == nil {
							t.Errorf("%s/%s: 调用的能力 %s 不属于本应用的对象", name, w.Metadata.Name, c)
						} else if args, ok := x["args"].(map[string]any); ok {
							if f, ok := args["filter"].(map[string]any); ok {
								checkFilterFields(t, name+"/"+w.Metadata.Name, o, f)
							}
						}
					}
					for _, y := range x {
						walk(y)
					}
				case []any:
					for _, y := range x {
						walk(y)
					}
				}
			}
			for _, d := range w.Spec.Do {
				walk(map[string]any(d))
			}
		}
	}
}

// TestAllTemplatesBasics：第 14.8.1 节对每个模板（含 crm、oa）的检查——DSL 无错误与警告（mustApp）、
// 每个对象有 Form 与 table 视图、Navigation 覆盖全部对象、至少一个非 admin 角色；以及第 14.8.2 节的
// 至少一个 dashboard 报表、看板或日历之一。
func TestAllTemplatesBasics(t *testing.T) {
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			app := mustApp(t, name)
			if len(app.Roles) == 0 {
				t.Errorf("至少需要一个非 admin 角色")
			}
			var objs []string
			for _, o := range app.Objects {
				objs = append(objs, o.Metadata.Name)
			}
			checkUI(t, app, objs)
			dash, board := false, false
			for _, v := range app.Views {
				dash = dash || v.Spec.Type == "dashboard"
				board = board || v.Spec.Type == "kanban" || v.Spec.Type == "calendar"
			}
			if !dash || !board {
				t.Errorf("应有 dashboard 报表（%v）与看板或日历（%v）", dash, board)
			}
		})
	}
}

// TestNoPattern：模板字段不用 JSON Schema pattern——能力示例生成器生成的示例值不满足 pattern 时整个应用的能力
// 注册失败（见第 19 章记录）；格式校验改写为 x-zeokeel-validations 中的 matches()。
func TestNoPattern(t *testing.T) {
	for _, name := range Names() {
		src := mustSource(t, name)
		if regexp.MustCompile(`(?m)^\s+pattern:`).Match(src) {
			t.Errorf("%s：字段使用了 pattern，请改为 x-zeokeel-validations 的 matches()", name)
		}
	}
}

// 仪表盘中对字段求 sum / avg / min / max 的指标，示例数据中至少要有记录带该字段的值（否则模板截图与试用时指标显示 "—"）。
func TestDashboardMetricsHaveSampleData(t *testing.T) {
	for _, name := range Names() {
		app := mustApp(t, name)
		samples, err := Samples(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range app.Views {
			if v.Spec.Type != "dashboard" || v.Spec.Dashboard == nil {
				continue
			}
			for _, w := range v.Spec.Dashboard.Widgets {
				metrics, _ := w.Aggregate["metrics"].([]any)
				for _, m := range metrics {
					mm, _ := m.(map[string]any)
					fn, _ := mm["fn"].(string)
					field, _ := mm["field"].(string)
					if field == "" || fn == "count" || fn == "count_distinct" {
						continue
					}
					if f := app.Object(v.Spec.Object).Field(field); f == nil || f.IsComputed() {
						continue // 计算字段、汇总由平台求值；系统字段不写入示例
					}
					n := 0
					for _, r := range samples[v.Spec.Object] {
						if x, ok := r.Fields[field]; ok && x != nil {
							n++
						}
					}
					if n == 0 {
						t.Errorf("%s/%s「%s」：%s(%s) 在示例数据中没有任何值", name, v.Metadata.Name, w.Title, fn, field)
					}
				}
			}
		}
	}
}
