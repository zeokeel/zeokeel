package platform

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 任务卡（ADR-481）：task.get 给出本任务的操作授权状态（grant）与后台命令（shellJobs），供任务卡显示 "撤销授权" 与命令运行状态；
// 管理员看他人任务时不返回（元数据视图）。
func TestAgentTaskGetGrantAndShellJobs(t *testing.T) {
	e := newTestEnv(t)
	user := e.seedUser(t, uniq("card_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv) // console_input → user_directive，签发令牌
	p := principal(user)

	got := e.mustInvokeAgent(t, p, "platform.agent.task.get", map[string]any{"taskId": task.ID.String()})
	g, ok := got["grant"].(map[string]any)
	if !ok || g["active"] != true || g["expiresAt"] == nil || g["revokedAt"] != nil {
		t.Fatalf("user_directive 任务应有有效授权: %v", got["grant"])
	}
	if _, has := got["shellJobs"]; has {
		t.Fatalf("没有后台命令时不返回 shellJobs: %v", got["shellJobs"])
	}

	now := e.svc.d.Now()
	long := strings.Repeat("x", 500)
	e.exec(t, `INSERT INTO platform.agent_shell_job (id, task_id, user_id, command, description, wait, status, started_at, deadline_at)
VALUES ($1, $2, $3, $4, '跑测试', true, 'running', $5, $6)`, uuid.Must(uuid.NewV7()), task.ID, user, "make test "+long, now, now.Add(30*time.Minute))
	e.exec(t, `INSERT INTO platform.agent_shell_job (id, task_id, user_id, command, wait, status, started_at, deadline_at, ended_at)
VALUES ($1, $2, $3, 'ls', false, 'done', $4, $5, $6)`, uuid.Must(uuid.NewV7()), task.ID, user, now.Add(time.Second), now.Add(time.Hour), now.Add(2*time.Second))

	e.mustInvoke(t, p, "platform.agent.grant.revoke", map[string]any{"taskId": task.ID.String()})
	got = e.mustInvokeAgent(t, p, "platform.agent.task.get", map[string]any{"taskId": task.ID.String()})
	g, _ = got["grant"].(map[string]any)
	if g == nil || g["active"] != false || g["revokedAt"] == nil {
		t.Fatalf("撤销后授权应为无效: %v", got["grant"])
	}
	jobs, _ := got["shellJobs"].([]any)
	if len(jobs) != 2 {
		t.Fatalf("shellJobs = %v", got["shellJobs"])
	}
	j0, j1 := jobs[0].(map[string]any), jobs[1].(map[string]any)
	if j0["status"] != "running" || j0["description"] != "跑测试" || j0["wait"] != true || j0["deadlineAt"] == nil ||
		len([]rune(j0["command"].(string))) > 201 || j1["status"] != "done" || j1["endedAt"] == nil || j1["execId"] == "" {
		t.Fatalf("后台命令字段: %v", jobs)
	}

	// 没有令牌的任务（定时 / 后台）：不返回 grant
	bg := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Source = []string{SourceScheduled} })
	got = e.mustInvokeAgent(t, p, "platform.agent.task.get", map[string]any{"taskId": bg.ID.String()})
	if _, has := got["grant"]; has {
		t.Fatalf("没有令牌的任务不返回 grant: %v", got["grant"])
	}
}
