package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func approvalTodo(ref string, user uuid.UUID, status string, at time.Time) ApprovalTodo {
	return ApprovalTodo{Source: TodoSourceApproval, RefID: ref, UserID: user, Title: "请假审批：张三 3 天", Summary: "部门经理审批",
		Link: json.RawMessage(`{"app":"x","object":"approval","id":"` + ref + `"}`), Status: status, CreatedAt: at}
}

func TestTodoApprovalUpsertListCount(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	app := e.newAppWithSysTables(t)
	u := e.seedUser(t, uniq("tu"))
	other := e.seedUser(t, uniq("to"))
	base := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	t1, t2, t3 := uuid.NewString(), uuid.NewString(), uuid.NewString()
	cc := approvalTodo(t3, u, TodoOpen, base.Add(2*time.Minute))
	cc.Source = TodoSourceCC
	if err := e.svc.UpsertApprovalTodos(ctx, app, contract.EnvProd, []ApprovalTodo{
		approvalTodo(t1, u, TodoOpen, base), approvalTodo(t2, u, TodoOpen, base.Add(time.Minute)), cc,
		approvalTodo(t1, other, TodoOpen, base),
	}); err != nil {
		t.Fatal(err)
	}
	// 测试环境的同一任务 ID 是另一条待办
	if err := e.svc.UpsertApprovalTodos(ctx, app, contract.EnvTest, []ApprovalTodo{approvalTodo(t1, u, TodoOpen, base)}); err != nil {
		t.Fatal(err)
	}
	p := principal(u)
	res := e.mustInvoke(t, p, "platform.todo.list", map[string]any{"limit": 2})
	items := res["items"].([]any)
	if len(items) != 2 || res["nextCursor"] == nil {
		t.Fatalf("第一页: %v", res)
	}
	first := items[0].(map[string]any)
	if first["source"] != "cc" || first["app"] != app || first["appName"] != app || first["status"] != "open" || first["refId"] != t3 {
		t.Fatalf("排序或字段不对: %v", first)
	}
	res = e.mustInvoke(t, p, "platform.todo.list", map[string]any{"limit": 2, "cursor": res["nextCursor"]})
	if items := res["items"].([]any); len(items) != 2 || res["nextCursor"] != nil {
		t.Fatalf("第二页: %v", res)
	}
	res = e.mustInvoke(t, p, "platform.todo.count", nil)
	if res["open"] != float64(4) || res["bySource"].(map[string]any)["approval"] != float64(3) || res["bySource"].(map[string]any)["cc"] != float64(1) ||
		res["byApp"].(map[string]any)[app] != float64(4) {
		t.Fatalf("count: %v", res)
	}
	res = e.mustInvoke(t, p, "platform.todo.list", map[string]any{"source": "cc"})
	if items := res["items"].([]any); len(items) != 1 {
		t.Fatalf("按来源筛选: %v", res)
	}

	// 处理后变为 done：开放列表中消失，已处理列表中出现
	if err := e.svc.UpsertApprovalTodos(ctx, app, contract.EnvProd, []ApprovalTodo{approvalTodo(t1, u, TodoDone, base)}); err != nil {
		t.Fatal(err)
	}
	res = e.mustInvoke(t, p, "platform.todo.list", map[string]any{"status": "done"})
	items = res["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["doneAt"] == nil || items[0].(map[string]any)["env"] != "prod" {
		t.Fatalf("已处理: %v", res)
	}
	open, err := e.svc.OpenApprovalTodos(ctx, app, contract.EnvProd)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 3 || len(open[t1]) != 1 || open[t1][0] != other || len(open[t3]) != 1 {
		t.Fatalf("OpenApprovalTodos: %v", open)
	}

	// 应用停用后其待办不再出现
	e.exec(t, `UPDATE platform.app SET status = 'disabled' WHERE key = $1`, app)
	res = e.mustInvoke(t, p, "platform.todo.count", nil)
	if res["open"] != float64(0) {
		t.Fatalf("停用应用的待办仍计数: %v", res)
	}
}

func TestTodoPushAndDismiss(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("pu"))
	var username string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT username FROM platform.users WHERE id = $1`, u).Scan(&username)
	})
	svc := e.seedUser(t, uniq("svc"))
	e.exec(t, `UPDATE platform.users SET is_service = true WHERE id = $1`, svc)
	plain := e.seedUser(t, uniq("pl"))

	push := map[string]any{"system": "erp", "items": []any{
		map[string]any{"externalId": "PO-1", "user": username, "title": "采购订单待确认", "url": "https://erp.example.com/po/1", "status": "open"},
		map[string]any{"externalId": "PO-2", "user": u.String(), "title": "付款申请", "url": "https://erp.example.com/po/2", "status": "open",
			"dueAt": "2027-01-01T00:00:00Z"},
		map[string]any{"externalId": "PO-3", "user": "nobody-" + uniq("x"), "title": "不存在的人", "url": "https://erp.example.com/po/3", "status": "open"},
	}}
	_, err := e.invoke(t, principal(plain), "platform.todo.push", push)
	wantCode(t, err, contract.CodeForbidden)

	res := e.mustInvoke(t, principal(svc), "platform.todo.push", push)
	if res["accepted"] != float64(2) || len(res["skipped"].([]any)) != 1 {
		t.Fatalf("push: %v", res)
	}
	// 管理员也可以推送；同一外部 ID 为更新
	e.mustInvoke(t, e.admin, "platform.todo.push", map[string]any{"system": "erp", "items": []any{
		map[string]any{"externalId": "PO-1", "user": username, "title": "采购订单待确认（已改）", "url": "https://erp.example.com/po/1", "status": "open"},
	}})
	list := e.mustInvoke(t, principal(u), "platform.todo.list", nil)["items"].([]any)
	if len(list) != 2 {
		t.Fatalf("外部待办: %v", list)
	}
	var po1 map[string]any
	for _, it := range list {
		if m := it.(map[string]any); m["refId"] == "PO-1" {
			po1 = m
		}
	}
	if po1 == nil || po1["title"] != "采购订单待确认（已改）" || po1["system"] != "erp" || po1["source"] != "external" || po1["url"] != "https://erp.example.com/po/1" {
		t.Fatalf("PO-1: %v", po1)
	}

	_, err = e.invoke(t, principal(svc), "platform.todo.push", map[string]any{"system": "erp", "items": []any{
		map[string]any{"externalId": "PO-9", "user": username, "title": "x", "url": "javascript:alert(1)", "status": "open"},
	}})
	if err == nil {
		t.Fatal("非 http(s) 链接应被拒绝")
	}

	// 外部系统标记完成
	e.mustInvoke(t, principal(svc), "platform.todo.push", map[string]any{"system": "erp", "items": []any{
		map[string]any{"externalId": "PO-2", "user": username, "title": "付款申请", "url": "https://erp.example.com/po/2", "status": "done"},
	}})
	if n := e.mustInvoke(t, principal(u), "platform.todo.count", nil)["open"]; n != float64(1) {
		t.Fatalf("完成后 open = %v", n)
	}

	// 本人忽略外部待办；别人不能忽略
	id := po1["id"].(string)
	_, err = e.invoke(t, principal(plain), "platform.todo.dismiss", map[string]any{"id": id})
	wantCode(t, err, contract.CodeNotFound)
	e.mustInvoke(t, principal(u), "platform.todo.dismiss", map[string]any{"id": id})
	if n := e.mustInvoke(t, principal(u), "platform.todo.count", nil)["open"]; n != float64(0) {
		t.Fatalf("忽略后 open = %v", n)
	}

	// 审批待办不能忽略
	app := e.newAppWithSysTables(t)
	if err := e.svc.UpsertApprovalTodos(context.Background(), app, contract.EnvProd, []ApprovalTodo{approvalTodo(uuid.NewString(), u, TodoOpen, time.Now())}); err != nil {
		t.Fatal(err)
	}
	ap := e.mustInvoke(t, principal(u), "platform.todo.list", map[string]any{"source": "approval"})["items"].([]any)[0].(map[string]any)
	_, err = e.invoke(t, principal(u), "platform.todo.dismiss", map[string]any{"id": ap["id"]})
	wantCode(t, err, contract.CodeConflict)
}
