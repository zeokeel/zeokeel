package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// activityRows 读取某员工的行为记录（kind.action → summary）。
func activityRows(t *testing.T, e *testEnv, user uuid.UUID) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT kind, action, summary, outcome FROM platform.agent_activity WHERE user_id = $1 ORDER BY id`, user)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var kind, action, outcome string
			var sum []byte
			if err := rows.Scan(&kind, &action, &sum, &outcome); err != nil {
				return err
			}
			var m map[string]any
			_ = json.Unmarshal(sum, &m)
			m["_outcome"] = outcome
			m["_raw"] = string(sum)
			out[kind+"."+action] = m
		}
		return rows.Err()
	})
	return out
}

// 任务开始 / 结束写 agent_activity（只有元数据，没有目标原文，21.17.2）；activity.query 本人看自己的，管理员 / 审计员看全部。
func TestAgentActivityTaskLifecycle(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("act_u"))
	conv := e.seedAgentConversation(t, user)
	secret := "帮我把客户甲的报价改成 9 折 " + uniq("secret")
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = secret })
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	rows := activityRows(t, e, user)
	start, end := rows["task.task.start"], rows["task.task.end"]
	if start == nil || end == nil {
		t.Fatalf("应写 task.start 与 task.end：%v", rows)
	}
	if start["origin"] != "user_directive" || end["state"] != "cancelled" || end["_outcome"] != "ok" {
		t.Fatalf("start=%v end=%v", start, end)
	}
	for k, r := range rows {
		if strings.Contains(r["_raw"].(string), "报价") {
			t.Fatalf("%s 的 summary 不得含目标原文：%s", k, r["_raw"])
		}
	}

	// activity.query：本人看自己的；普通员工不能看他人的；平台管理员可按员工查
	mine := e.mustInvoke(t, principal(user), "platform.agent.activity.query", map[string]any{})
	if items := mine["items"].([]any); len(items) < 2 {
		t.Fatalf("本人应看到自己的记录：%v", mine)
	}
	other := e.seedUser(t, uniq("act_o"))
	_, err := e.invoke(t, principal(other), "platform.agent.activity.query", map[string]any{"userId": user})
	wantCode(t, err, contract.CodeForbidden)
	adm := e.mustInvoke(t, e.admin, "platform.agent.activity.query", map[string]any{"userId": user, "kind": "task"})
	items := adm["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["taskId"] != task.ID.String() {
		t.Fatalf("管理员按员工查询 = %v", adm)
	}
}

// 管理员读他人任务只得到元数据（21.17.1，ADR-476）：列表与详情不含目标、结果、产物、等待内容；事件流（含回合内容）不可读。
func TestAgentTaskAdminMetadataOnly(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("meta_u"))
	conv := e.seedAgentConversation(t, user)
	goal := "整理合同 " + uniq("goal")
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = goal })
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}

	// 本人：完整内容
	own := e.mustInvoke(t, principal(user), "platform.agent.task.get", map[string]any{"taskId": task.ID})
	if own["goal"] != goal || own["contentHidden"] != nil {
		t.Fatalf("本人应看到完整内容：%v", own)
	}
	// 管理员：元数据
	got := e.mustInvoke(t, e.admin, "platform.agent.task.get", map[string]any{"taskId": task.ID})
	if got["goal"] != "" || got["contentHidden"] != true || got["state"] != "cancelled" || got["result"] != nil || got["artifacts"] != nil {
		t.Fatalf("管理员详情应只有元数据：%v", got)
	}
	if got["createdAt"] == nil || got["origin"] != "user_directive" {
		t.Fatalf("管理员详情应保留元数据：%v", got)
	}
	list := e.mustInvoke(t, e.admin, "platform.agent.task.list", map[string]any{"userId": user})
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["goal"] != "" || items[0].(map[string]any)["contentHidden"] != true {
		t.Fatalf("管理员列表应隐藏目标：%v", list)
	}
	ownList := e.mustInvoke(t, principal(user), "platform.agent.task.list", map[string]any{})
	if it := ownList["items"].([]any); len(it) != 1 || it[0].(map[string]any)["goal"] != goal {
		t.Fatalf("本人列表应有目标：%v", ownList)
	}
	// 事件流含回合内容：管理员不可读
	_, err := e.invoke(t, e.admin, "platform.agent.task.events", map[string]any{"taskId": task.ID, "follow": false})
	wantCode(t, err, contract.CodeNotFound)
	if _, err := e.invoke(t, principal(user), "platform.agent.task.events", map[string]any{"taskId": task.ID, "follow": false}); err != nil {
		t.Fatalf("本人可读事件流：%v", err)
	}
}
