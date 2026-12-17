package workflow

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
)

func jsonHas(raw json.RawMessage, k, v string) bool {
	var m map[string]any
	return json.Unmarshal(raw, &m) == nil && m[k] == v
}

// 审批任务的每个变更点都必须在同一事务中入队待办同步（ADR-092）：凡是执行了会改变任务状态或待办人的语句的函数，
// 函数体内都要调用 e.syncTodos。新增变更点时本测试提醒同步入队。
func TestEveryTaskMutationEnqueuesTodo(t *testing.T) {
	mutations := map[string]bool{"task_insert": true, "task_insert_cc": true, "task_decide": true, "task_cancel_branch": true,
		"task_cancel_step": true, "task_cancel_all": true, "task_supersede_steps": true, "task_cc_read": true, "task_clear_due": true}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, file := range files {
		if filepath.Ext(file) != ".go" || len(file) > 8 && file[len(file)-8:] == "_test.go" {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var muts []string
			syncs := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "sqlq" && len(call.Args) > 0 {
					if lit, ok := call.Args[0].(*ast.BasicLit); ok {
						name, _ := strconv.Unquote(lit.Value)
						if mutations[name] {
							muts = append(muts, name)
							seen[name] = true
						}
					}
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "syncTodos" {
					syncs = true
				}
				return true
			})
			if len(muts) > 0 && !syncs {
				t.Errorf("%s:%s 修改了审批任务（%v）但没有调用 e.syncTodos", file, fn.Name.Name, muts)
			}
		}
	}
	for m := range mutations {
		if !seen[m] {
			t.Errorf("没有找到语句 %s 的调用点（语句改名后请同步更新本测试）", m)
		}
	}
}

func TestApprovalTodoItems(t *testing.T) {
	now := time.Now()
	u1, u2, u3, u4, from := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	row := &approvalRow{ID: uuid.New(), Status: ApprovalRunning, Purpose: approvalPurpose{Title: "张三请假 3 天"}}
	due := now.Add(time.Hour)
	tasks := []taskRow{
		{ID: uuid.New(), Step: "mgr", Assignee: u1, Status: TaskPending, Kind: TaskKindApprove, CreatedAt: now, DueAt: &due, DelegatedFrom: &from},
		{ID: uuid.New(), Step: "mgr", Assignee: u2, Status: TaskApproved, Kind: TaskKindApprove, CreatedAt: now},
		{ID: uuid.New(), Step: "mgr", Assignee: u3, Status: TaskTransferred, Kind: TaskKindApprove, CreatedAt: now},
		{ID: uuid.New(), Step: "mgr", Assignee: u4, Status: TaskPending, Kind: TaskKindApprove, CreatedAt: now, SupersededAt: &now},
		{ID: uuid.New(), Step: "mgr", Assignee: u2, Status: TaskCC, Kind: TaskKindCC, CreatedAt: now},
		{ID: uuid.New(), Step: "mgr", Assignee: u3, Status: TaskCC, Kind: TaskKindCC, CreatedAt: now, ReadAt: &now},
	}
	items := approvalTodoItems("crm", row, "请假审批", map[string]string{"mgr": "部门经理"}, tasks)
	want := []struct{ src, status string }{{"approval", "open"}, {"approval", "done"}, {"approval", "canceled"}, {"approval", "canceled"},
		{"cc", "open"}, {"cc", "done"}}
	if len(items) != len(want) {
		t.Fatalf("items = %d", len(items))
	}
	for i, w := range want {
		if items[i].Source != w.src || items[i].Status != w.status {
			t.Errorf("第 %d 条 = %s/%s，want %s/%s", i, items[i].Source, items[i].Status, w.src, w.status)
		}
	}
	if items[0].Title != "张三请假 3 天" || items[0].Summary != "请假审批 · 部门经理" || items[0].DueAt == nil || items[0].DelegatedFrom == nil ||
		!jsonHas(items[0].Link, "object", "approval") {
		t.Fatalf("第一条: %+v", items[0])
	}
	if items[4].Summary != "抄送 · 请假审批" {
		t.Fatalf("抄送摘要: %q", items[4].Summary)
	}
	// 实例结束或挂起：待处理任务不再是待办
	row.Status = ApprovalRejected
	if it := approvalTodoItems("crm", row, "请假审批", nil, tasks[:1]); it[0].Status != "canceled" {
		t.Fatalf("实例结束后: %s", it[0].Status)
	}
	// 没有标题时用审批名称
	row.Purpose.Title = ""
	if it := approvalTodoItems("crm", row, "请假审批", nil, tasks[:1]); it[0].Title != "请假审批" || it[0].Summary != "请假审批 · mgr" {
		t.Fatalf("标题回退: %+v", it[0])
	}
}
