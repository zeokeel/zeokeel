package dsl

import (
	"fmt"
	"strings"
	"testing"
)

// m4Views 是透视、甘特、树与多来源仪表盘的合法示例（ADR-088）。
const m4Views = `---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: task, title: 任务}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称}
      start_date: {type: string, format: date, title: 开始}
      due_date: {type: string, format: date, title: 截止}
      progress: {type: number, title: 进度, x-zeokeel-type: percent}
      done_pct: {type: integer, title: 完成度}
      predecessors: {type: array, title: 前置任务, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: task}}
      parent: {type: string, format: uuid, title: 上级, x-zeokeel-ref: {object: task}}
      opp: {type: string, format: uuid, title: 商机, x-zeokeel-ref: {object: opportunity}}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
      sort_no: {type: integer, title: 排序}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: opp_pivot, title: 透视}
spec:
  object: opportunity
  type: pivot
  pivot:
    rows: [stage]
    columns: [{field: close_date, trunc: month}]
    metrics: [{fn: sum, field: amount, as: amount}, {fn: count, as: n}]
    totals: {rows: true, columns: true}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: task_gantt, title: 甘特}
spec:
  object: task
  type: gantt
  gantt: {startField: start_date, endField: due_date, titleField: name, progressField: progress, dependsOnField: predecessors, parentField: parent, scale: week}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: task_tree, title: 树}
spec:
  object: task
  type: tree
  tree: {parentField: parent, titleField: name, columns: [start_date, due_date], expandDepth: 1, orderBy: sort_no}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: board, title: 驾驶舱}
spec:
  object: opportunity
  type: dashboard
  dashboard:
    widgets:
      - {type: metric, title: 任务数, object: task, aggregate: {metrics: [{fn: count, as: n}]}}
      - {type: pivot, title: 阶段, pivot: {rows: [stage], metrics: [{fn: sum, field: amount, as: v}]}}
      - type: table
        title: 执行率
        sources:
          a: {object: opportunity, aggregate: {groupBy: [customer], metrics: [{fn: sum, field: amount, as: total}]}}
          b: {object: task, aggregate: {groupBy: [customer], metrics: [{fn: count, as: tasks}]}}
        join: customer
        computed: [{as: rate, title: 人均, expr: "tasks > 0.0 ? total / tasks : 0.0", format: money}]
`

func m4ViewsApp() string { return m1App + m4Views }

func TestViewsM4Valid(t *testing.T) {
	r := validate(t, m4ViewsApp(), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	v := viewNamed(r.App, "task_gantt")
	if v == nil || v.Spec.Gantt == nil || v.Spec.Gantt.DependsOnField != "predecessors" {
		t.Fatalf("gantt = %+v", v)
	}
	p := viewNamed(r.App, "opp_pivot").Spec.Pivot
	if len(p.Columns) != 1 || p.Columns[0].Trunc != "month" || p.Rows[0].Field != "stage" {
		t.Fatalf("pivot = %+v", p)
	}
}

func TestViewsM4Refs(t *testing.T) {
	cases := []struct {
		old, new, path, msg string
	}{
		{"rows: [stage]\n    columns", "rows: [zz]\n    columns", "/spec/pivot/rows/0", "zz"},
		{"{field: close_date, trunc: month}", "{field: stage, trunc: month}", "/spec/pivot/columns/0/trunc", "日期"},
		{"metrics: [{fn: sum, field: amount, as: amount}, {fn: count, as: n}]", "metrics: [{fn: sum, field: name, as: amount}]", "/spec/pivot/metrics/0/field", "数值"},
		{"metrics: [{fn: sum, field: amount, as: amount}, {fn: count, as: n}]", "metrics: [{fn: sum, field: amount, as: n}, {fn: count, as: n}]", "/spec/pivot/metrics/1/as", "重复"},
		{"metrics: [{fn: sum, field: amount, as: amount}, {fn: count, as: n}]", "metrics: [{fn: sum, as: amount}]", "/spec/pivot/metrics/0/field", "需要"},
		{"startField: start_date, endField: due_date", "startField: name, endField: due_date", "/spec/gantt/startField", "date"},
		{"progressField: progress", "progressField: name", "/spec/gantt/progressField", "percent"},
		{"dependsOnField: predecessors", "dependsOnField: parent", "/spec/gantt/dependsOnField", "multiref"},
		{"parentField: parent, scale", "parentField: opp, scale", "/spec/gantt/parentField", "本对象"},
		{"tree: {parentField: parent", "tree: {parentField: opp", "/spec/tree/parentField", "本对象"},
		{"columns: [start_date, due_date]", "columns: [start_date, zz]", "/spec/tree/columns/1", "zz"},
		{"orderBy: sort_no", "orderBy: zz", "/spec/tree/orderBy", "zz"},
		{"  type: tree\n", "  type: table\n", "/spec/tree", "table"},
		{"object: task, aggregate: {metrics: [{fn: count", "object: nope, aggregate: {metrics: [{fn: count", "/spec/dashboard/widgets/0/object", "nope"},
		{"{type: pivot, title: 阶段, pivot:", "{type: table, title: 阶段, pivot:", "/spec/dashboard/widgets/1", "pivot"},
		{"join: customer", "join: stage", "/spec/dashboard/widgets/2/join", "groupBy"},
		{"b: {object: task, aggregate: {groupBy: [customer]", "b: {object: zz, aggregate: {groupBy: [customer]", "/spec/dashboard/widgets/2/sources/b/object", "zz"},
		{"{type: metric, title: 任务数, object: task, aggregate: {metrics: [{fn: count, as: n}]}}", "{type: metric, title: 任务数, object: task}", "/spec/dashboard/widgets/0", "aggregate"},
		{"computed: [{as: rate", "computed: [{as: total", "/spec/dashboard/widgets/2/computed/0/as", "重复"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			r := validate(t, replace(m4ViewsApp(), c.old, c.new), Options{Features: FeaturesAll})
			expectDiag(t, r, 5, CodeReference, c.path, c.msg)
		})
	}
}

// 各来源的 groupBy 必须相同。
func TestViewsM4JoinSameGroupBy(t *testing.T) {
	src := replace(m4ViewsApp(), "b: {object: task, aggregate: {groupBy: [customer]", "b: {object: task, aggregate: {groupBy: [opp]")
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, "/spec/dashboard/widgets/2/sources/b/aggregate/groupBy", "相同")
}

// rewriteComputed 把计算列中的来源指标别名改写为 self.<别名>，供 CEL 检查器以 double 字段检查。
func TestRewriteComputed(t *testing.T) {
	vars := map[string]bool{"budget": true, "spent": true}
	cases := map[string]string{
		"budget > 0.0 ? spent / budget : 0.0": "self.budget > 0.0 ? self.spent / self.budget : 0.0",
		`"budget" + x.budget`:                 `"budget" + x.budget`,
		"spent_total + budget":                "spent_total + self.budget",
		`'it''s' + spent`:                     `'it''s' + self.spent`,
	}
	for in, want := range cases {
		if got := rewriteComputed(in, vars); got != want {
			t.Errorf("rewriteComputed(%q) = %q, want %q", in, got, want)
		}
	}
}

// 计算列以 double 变量送 CEL 检查：请求带 self 字段表，表达式已改写。
func TestViewsM4ComputedCheck(t *testing.T) {
	rec := &recordingExpr{}
	r := validate(t, m4ViewsApp(), Options{Features: FeaturesAll, Expr: rec})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	var found *ExprRequest
	for i := range rec.reqs {
		if rec.reqs[i].Kind == ExprComputed {
			found = &rec.reqs[i]
		}
	}
	if found == nil {
		t.Fatal("计算列未送检")
	}
	if found.Result != "double" || found.Self["total"].Type != "double" || found.Self["tasks"].Type != "double" ||
		!strings.Contains(found.Expr, "self.total / self.tasks") {
		t.Fatalf("req = %+v", found)
	}
}

type recordingExpr struct{ reqs []ExprRequest }

func (r *recordingExpr) CheckExpr(req ExprRequest) (ExprInfo, error) {
	r.reqs = append(r.reqs, req)
	return ExprInfo{}, nil
}

func viewNamed(a *App, name string) *View {
	for _, v := range a.Views {
		if v.Metadata.Name == name {
			return v
		}
	}
	return nil
}
