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

// 审计 H2：个人助理多轮对话必须读取会话历史（之前问题/回答），并在任务 done 后把回复写回会话；
// 历史含外部来源（之前任务 autonomous）时，本轮按最保守 autonomous。
func TestPersonalChatMultiTurnHistoryAndConservativeOrigin(t *testing.T) {
	e := newTestEnv(t)
	e.exec(t, `DELETE FROM platform.agent_task`)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h2hist_u"))
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("有 12 份合同"), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("其中已归档 5 份"), nil
		},
	}}
	inv := &agentFakeInvoker{}
	cat := &agentFakeCatalog{}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
	p := principal(user)

	runPersonal := func(args map[string]any) map[string]any {
		res := e.mustInvoke(t, p, "platform.assistant.personal.chat", args)
		claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10})
		if err != nil {
			t.Fatalf("ClaimTasks: %v", err)
		}
		var taskID string
		for _, task := range claimed {
			taskID = task.ID.String()
		}
		if taskID == "" {
			t.Fatalf("未领取到个人助理任务")
		}
		if _, err := e.svc.RunTask(ctx, mustUUID(t, taskID)); err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		return res
	}

	// 第一轮：带 pastedFrom（外部粘贴 → autonomous），生成回复并写回 assistant_message。
	first := runPersonal(map[string]any{"message": "上季度合同有多少份？", "pastedFrom": "clipboard"})
	convID := first["conversationId"].(string)
	m0 := model.request(t, 0)
	if len(m0.Messages) != 1 || !strings.Contains(agentHistoryText(m0.Messages[0]), "上季度合同有多少份") {
		t.Fatalf("第一轮模型消息应只有当前问题: %+v", m0.Messages)
	}
	// 第二轮：同一会话普通输入；历史含 autonomous → source 追加 console_paste、origin=autonomous；模型请求应含第一轮问答。
	second := runPersonal(map[string]any{"conversationId": convID, "message": "其中已归档的有几份？"})
	m1 := model.request(t, 1)
	if len(m1.Messages) < 3 {
		t.Fatalf("第二轮模型请求应包含历史（第一轮问题+回答+本轮问题），实际 %d 条: %+v", len(m1.Messages), m1.Messages)
	}
	joined := ""
	for _, m := range m1.Messages {
		joined += "|" + agentHistoryText(m)
	}
	if !strings.Contains(joined, "上季度合同有多少份？") || !strings.Contains(joined, "有 12 份合同") || !strings.Contains(joined, "其中已归档的有几份？") {
		t.Fatalf("第二轮模型请求缺少历史问答: %s", joined)
	}
	// 第二轮任务 origin 应为 autonomous，source 含 console_paste（历史保守）。
	var origin string
	var sourceJSON []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT origin, source FROM platform.agent_task WHERE id = $1`, mustUUID(t, second["taskId"].(string))).Scan(&origin, &sourceJSON)
	})
	if origin != "autonomous" {
		t.Fatalf("历史含外部来源时第二轮 origin=%s，want autonomous（source=%s）", origin, sourceJSON)
	}
	var sources []string
	_ = json.Unmarshal(sourceJSON, &sources)
	foundPaste := false
	for _, s := range sources {
		if s == "console_paste" {
			foundPaste = true
		}
	}
	if !foundPaste {
		t.Fatalf("source 应含 console_paste 以体现历史外部来源: %v", sources)
	}
	// 会话消息：user/assistant/user/assistant 共 4 条（两轮问答都落库）。
	if n := e.count(t, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1`, mustUUID(t, convID)); n != 4 {
		t.Fatalf("会话消息数 = %d，want 4（两轮问答）", n)
	}
	_ = contract.SystemUserID
}

func mustUUID(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	if err != nil {
		t.Fatalf("解析 uuid %q: %v", s, err)
	}
	return id
}

// 审计 H2：并发首轮（一条带页面上下文 → autonomous，一条纯输入）时，历史来源判定必须在创建任务事务内、
// 锁定会话行之后进行：若 autonomous 任务先创建，后创建的纯输入任务必须是 autonomous（不能误判 user_directive）。
func TestPersonalChatConcurrentHistoryConservativeOrigin(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h2race_u"))
	p := principal(user)
	for iter := 0; iter < 15; iter++ {
		conv := e.seedAgentConversation(t, user)
		convID := conv.String()
		pageArgs, _ := json.Marshal(map[string]any{"conversationId": convID, "message": "page-" + uniq("m"), "context": map[string]any{"page": "x"}})
		plainArgs, _ := json.Marshal(map[string]any{"conversationId": convID, "message": "plain-" + uniq("m")})
		errs := make(chan error, 2)
		go func() {
			_, err := e.svc.personalChat(ctx, &contract.Call{Principal: p, Args: pageArgs})
			errs <- err
		}()
		go func() {
			_, err := e.svc.personalChat(ctx, &contract.Call{Principal: p, Args: plainArgs})
			errs <- err
		}()
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("personalChat: %v", err)
			}
		}
		type tk struct{ id, origin, source string }
		var tasks []tk
		if qerr := e.svc.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id::text, origin, source::text FROM platform.agent_task WHERE conversation_id = $1`, convID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var x tk
				if err := rows.Scan(&x.id, &x.origin, &x.source); err != nil {
					return err
				}
				tasks = append(tasks, x)
			}
			return rows.Err()
		}); qerr != nil {
			t.Fatalf("query tasks: %v", qerr)
		}
		if len(tasks) != 2 {
			t.Fatalf("iter %d: 应有 2 个任务，实际 %d", iter, len(tasks))
		}
		var page, plain tk
		for _, x := range tasks {
			if strings.Contains(x.source, "page_context") {
				page = x
			} else {
				plain = x
			}
		}
		if page.id == "" || plain.id == "" {
			t.Fatalf("iter %d: 任务来源识别失败: %+v", iter, tasks)
		}
		// 若纯输入任务先创建（id 小于 page 任务）→ 允许 user_directive；若 page 任务先创建，纯输入必须是 autonomous。
		if page.id < plain.id && plain.origin != "autonomous" {
			t.Fatalf("iter %d: page 任务先创建（%s），纯输入任务却为 %s（source=%s）；历史保守判定被并发绕过", iter, page.id, plain.origin, plain.source)
		}
	}
}
