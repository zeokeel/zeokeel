package platform

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 任务能力示例的固定数据（与 agent_task_specs.go 中的示例输出对应）。
const (
	agentTaskExampleSessionDone    = "0193a5c0-0000-7000-8000-00000000e020"
	agentTaskExampleSessionBlocked = "0193a5c0-0000-7000-8000-00000000e021"
	agentTaskExampleSessionQueued  = "0193a5c0-0000-7000-8000-00000000e022"
	agentTaskExampleSessionWaiting = "0193a5c0-0000-7000-8000-00000000e023"
	agentTaskExampleTurn1          = "0193a5c0-0000-7000-8000-00000000e031"
	agentTaskExampleTurn2          = "0193a5c0-0000-7000-8000-00000000e032"
	agentTaskExampleTurnBlocked    = "0193a5c0-0000-7000-8000-00000000e033"
	agentTaskExampleCheckpointDone = "0193a5c0-0000-7000-8000-00000000e0c1"
	agentTaskExampleCheckpointBlk  = "0193a5c0-0000-7000-8000-00000000e0c2"
	agentTaskExampleTurnWaiting    = "0193a5c0-0000-7000-8000-00000000e034"
	agentTaskExampleCheckpointWait = "0193a5c0-0000-7000-8000-00000000e0c3"
	agentTaskExampleOtherUser      = "0193a5c0-0000-7000-8000-00000000e099"
	agentTaskExampleSessionEffect  = "0193a5c0-0000-7000-8000-00000000e024"
	agentTaskExampleTurnEffect     = "0193a5c0-0000-7000-8000-00000000e035"
)

// seedAgentTaskExamples 准备示例数据：admin 用户与 personal 会话 + 3 个固定任务（done / blocked / queued）
// 及其回合、检查点与出网流量。重复调用时先删除示例任务（级联清理子表）再重建，保证契约测试可重复运行。
// 由 lead 在 contract_integration_test.go 的 seedExamples 末尾调用；本文件自带 users/role_binding 兜底。
func (e *testEnv) seedAgentTaskExamples(t *testing.T) {
	t.Helper()
	adminID := uuid.MustParse(exAdminUser)
	convID := uuid.MustParse(agentTaskExampleConversation)
	doneID := uuid.MustParse(agentTaskExampleDone)
	blockedID := uuid.MustParse(agentTaskExampleBlocked)
	queuedID := uuid.MustParse(agentTaskExampleQueued)
	waitingID := uuid.MustParse(agentTaskExampleWaiting)
	otherID := uuid.MustParse(agentTaskExampleOtherUser)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 14, h, m, 0, 0, time.UTC) }

	// 1) 调用者：exAdminUser（与 examples.go 的示例用户一致）与 platform_admin 角色
	e.exec(t, `INSERT INTO platform.users (id, username, display_name, email, status, created_at, updated_at)
VALUES ($1, 'exadmin', '平台管理员', 'admin@example.com', 'active', now(), now())
ON CONFLICT (id) DO UPDATE SET username = EXCLUDED.username, display_name = EXCLUDED.display_name, email = EXCLUDED.email, status = EXCLUDED.status`, adminID)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1) ON CONFLICT DO NOTHING`, adminID)
	// 等待回答示例任务归另一个用户（避免占用 admin 的每用户 3 活跃任务名额；platform_admin 仍可回答）。
	e.exec(t, `INSERT INTO platform.users (id, username, display_name, email, status, created_at, updated_at)
VALUES ($1, 'exwaiting', '示例用户', 'waiting@example.com', 'active', now(), now())
ON CONFLICT (id) DO UPDATE SET username = EXCLUDED.username, display_name = EXCLUDED.display_name, email = EXCLUDED.email, status = EXCLUDED.status`, otherID)

	// 2) 个人助理会话（kind = personal，app 为空，ADR-157）
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, '示例会话', 0, $3, $3, 'personal')
ON CONFLICT (id) DO UPDATE SET app = NULL, user_id = EXCLUDED.user_id, title = EXCLUDED.title, kind = 'personal', updated_at = EXCLUDED.updated_at`,
		convID, adminID, at(9, 0))

	// 2.1) 删除会话示例使用的空会话（每次重建）。
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, '可删除的会话', 0, $3, $3, 'personal') ON CONFLICT (id) DO NOTHING`, agentTaskExampleDeletableConversation, adminID, at(9, 0))

	// 3) 重置示例任务（级联清理 agent_turn_record / agent_task_event / agent_checkpoint / agent_blackboard / sandbox_egress）
	effectID := uuid.MustParse(agentTaskExampleEffect)
	e.exec(t, `DELETE FROM platform.agent_task WHERE id = ANY($1::uuid[])`, []uuid.UUID{doneID, blockedID, queuedID, waitingID, effectID})

	// 4) 任务：done（含产物与出网流量）、blocked（error + 检查点，可继续）、queued（可取消）
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, parent_task_id, user_id, goal, origin, source, directive_msg, allowed_caps, tools_version, budget, used,
 output_schema, state, waiting_for, error, result, artifacts, session_id, user_runtime_id, snapshot_no, priority, heartbeat_at,
 lease_until, event_seq, created_at, updated_at, expires_at)
VALUES
($1, $4, NULL, $5, '整理上季度合同并发给法务', 'user_directive', '["console_input"]'::jsonb, NULL,
 '["crm.contract.list","crm.contract.get","file.read"]'::jsonb, 1, '{"maxModelCalls":8,"maxTokens":50000,"maxWrites":5}'::jsonb, '{"modelCalls":2,"tokens":1200}'::jsonb,
 NULL, 'done', NULL, NULL, '{"summary":"已整理 12 份合同并发给法务"}'::jsonb,
 '[{"kind":"file","name":"contracts.xlsx","bytes":2048,"sha256":"abc123"}]'::jsonb, $6, NULL, NULL, 100, NULL, NULL, 2, $9, $10, $11),
($2, $4, NULL, $5, '等待审批后继续执行', 'user_directive', '["console_input"]'::jsonb, NULL,
 '["crm.contract.list"]'::jsonb, 1, '{"maxModelCalls":4,"maxTokens":20000}'::jsonb, '{"modelCalls":1}'::jsonb,
 NULL, 'blocked', NULL, '{"reason":"stalled","message":"任务心跳超时"}'::jsonb, NULL, NULL, $7, NULL, NULL, 0, NULL, NULL, 1, $12, $13, $14),
($3, $4, NULL, $5, '根据 IM 消息整理客户跟进', 'autonomous', '["im_message"]'::jsonb, NULL,
 '["crm.customer.query"]'::jsonb, 1, '{"maxModelCalls":4,"maxTokens":20000}'::jsonb, '{}'::jsonb,
 NULL, 'queued', NULL, NULL, NULL, NULL, $8, NULL, NULL, 0, NULL, NULL, 0, $15, $15, NULL)`,
		doneID, blockedID, queuedID, convID, adminID,
		agentTaskExampleSessionDone, agentTaskExampleSessionBlocked, agentTaskExampleSessionQueued,
		at(9, 0), at(9, 5), at(12, 0), at(9, 10), at(9, 12), at(12, 10), at(9, 20))

	// 4.1) waiting_user 任务（ask_user 追问；回答示例使用）：独立 INSERT 保持既有 3 任务元组不变。
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, parent_task_id, user_id, goal, origin, source, directive_msg, allowed_caps, tools_version, budget, used,
 output_schema, state, waiting_for, error, result, artifacts, session_id, user_runtime_id, snapshot_no, priority, heartbeat_at,
 lease_until, event_seq, created_at, updated_at, expires_at)
VALUES ($1, $2, NULL, $3, '要处理哪个季度？', 'user_directive', '["console_input"]'::jsonb, NULL,
 '["crm.customer.query"]'::jsonb, 1, '{"maxModelCalls":4}'::jsonb, '{}'::jsonb,
 NULL, 'waiting_user', '{"type":"user","id":"q1","expiresAt":"2099-01-01T00:00:00Z"}'::jsonb, NULL, NULL, NULL, $4, NULL, NULL, 100, NULL, NULL, 1, $5, $5, NULL)`,
		waitingID, convID, otherID, agentTaskExampleSessionWaiting, at(9, 30))

	// 5) 回合记录（含 waiting_user 示例的 ask_user 回合）
	e.exec(t, `INSERT INTO platform.agent_turn_record (id, task_id, seq, state, request, response, tool_calls, usage, started_at, ended_at) VALUES
($1, $3, 1, 'done', '{"messages":[{"role":"user","content":"整理上季度合同并发给法务"}]}'::jsonb, '{"role":"assistant","content":"先查询合同"}'::jsonb,
 '[{"id":"call-1","capabilityId":"crm.contract.list","result":{"rows":12}}]'::jsonb, '{"inputTokens":400,"outputTokens":120}'::jsonb, $7, $8),
($2, $3, 2, 'done', '{"messages":[{"role":"user","content":"整理上季度合同并发给法务"},{"role":"assistant","content":"先查询合同"}]}'::jsonb,
 '{"role":"assistant","content":"已整理完成"}'::jsonb, '[{"id":"call-2","capabilityId":"file.write","sideEffect":true,"result":{"name":"contracts.xlsx"}}]'::jsonb,
 '{"inputTokens":500,"outputTokens":180}'::jsonb, $8, $9),
($4, $5, 1, 'done', '{"messages":[{"role":"user","content":"等待审批后继续执行"}]}'::jsonb, '{"role":"assistant","content":"查询完成"}'::jsonb,
 '[{"id":"call-3","capabilityId":"crm.contract.list","result":{"rows":3}}]'::jsonb, '{"inputTokens":200,"outputTokens":80}'::jsonb, $10, $11),
($6, $5, 2, 'streaming', '{"messages":[{"role":"user","content":"等待审批后继续执行"},{"role":"assistant","content":"查询完成"}]}'::jsonb, NULL, NULL, NULL, $11, NULL)`,
		agentTaskExampleTurn1, agentTaskExampleTurn2, doneID,
		agentTaskExampleTurnBlocked, blockedID, agentTaskExampleSessionBlocked,
		at(9, 0), at(9, 1), at(9, 5), at(9, 10), at(9, 11))
	e.exec(t, `INSERT INTO platform.agent_turn_record (id, task_id, seq, state, request, response, tool_calls, usage, started_at, ended_at) VALUES
($1, $2, 1, 'done', '{"messages":[{"role":"user","content":"要处理哪个季度？"}]}'::jsonb,
 '{"content":[{"type":"tool_use","id":"ask-1","name":"ask_user","input":{"questions":[{"id":"q1","text":"要处理哪个季度？","options":["Q3","Q4"]}]}}],"stopReason":"tool_use"}'::jsonb,
 '[{"id":"ask-1","capabilityId":"ask_user","result":{"status":"waiting_user","questionId":"q1"}}]'::jsonb, NULL, $3, $3)`,
		agentTaskExampleTurnWaiting, waitingID, at(9, 30))

	// 5.1) 沙箱命令执行中断的 blocked 任务（resolve_effect 示例）：回合 1 已写前记录 bash、无结果。
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, user_id, goal, origin, source, allowed_caps, tools_version, budget, used, state, error, session_id, priority, event_seq, created_at, updated_at)
VALUES ($1, $2, $3, '部署测试环境', 'user_directive', '["console_input"]'::jsonb, '["*"]'::jsonb, 1, '{"maxModelCalls":4}'::jsonb, '{}'::jsonb,
 'blocked', '{"reason":"incomplete_effect","message":"命令执行中断"}'::jsonb, $4, 0, 0, $5, $5)`,
		effectID, convID, otherID, agentTaskExampleSessionEffect, at(10, 0)) // 归示例用户：不占 admin 的 3 个活跃任务名额
	e.exec(t, `INSERT INTO platform.agent_turn_record (id, task_id, seq, state, request, response, tool_calls, started_at) VALUES
($1, $2, 1, 'failed', '{"messages":[{"role":"user","content":[{"type":"text","text":"部署测试环境"}]}]}'::jsonb,
 '{"content":[{"type":"tool_use","id":"b1","name":"bash","input":{"command":"./deploy.sh"}}],"stopReason":"tool_use"}'::jsonb,
 '[{"id":"b1","capabilityId":"bash","sideEffect":true}]'::jsonb, $3)`, agentTaskExampleTurnEffect, effectID, at(10, 0))

	// 6) 检查点：done 在回合 2 之后；blocked 在回合 1 之后（继续时从第 2 回合续；
	//    回合 2 是只读 streaming 且无副作用，重做安全，PlanResume 允许）。
	e.exec(t, `INSERT INTO platform.agent_checkpoint (id, task_id, turn_seq, messages, blackboard, created_at) VALUES
($1, $3, 2, '[{"role":"user","content":"整理上季度合同并发给法务"},{"role":"assistant","content":"已整理完成"}]'::jsonb, NULL, $5),
($2, $4, 1, '[{"role":"user","content":"等待审批后继续执行"},{"role":"assistant","content":"查询完成"}]'::jsonb, NULL, $6)`,
		agentTaskExampleCheckpointDone, agentTaskExampleCheckpointBlk,
		doneID, blockedID, at(9, 5), at(9, 11))
	e.exec(t, `INSERT INTO platform.agent_checkpoint (id, task_id, turn_seq, messages, blackboard, created_at) VALUES
($1, $2, 1, '[{"role":"user","content":[{"type":"text","text":"要处理哪个季度？"}]},{"role":"assistant","content":[{"type":"tool_use","id":"ask-1","name":"ask_user","input":{"questions":[{"id":"q1","text":"要处理哪个季度？","options":["Q3","Q4"]}]}}]},{"role":"user","content":[{"type":"tool_result","toolUseId":"ask-1","content":"{\"status\":\"waiting_user\",\"questionId\":\"q1\"}"}]}]'::jsonb, NULL, $3)`,
		agentTaskExampleCheckpointWait, waitingID, at(9, 30))

	// 7) 出网流量（按主机聚合：api.example.com 300/110，files.example.com 10/20）
	e.exec(t, `INSERT INTO platform.sandbox_egress (id, task_id, user_id, host, port, request_count, bytes_out, bytes_in, first_at, last_at) VALUES
(90001, $1, $2, 'api.example.com', 443, 2, 100, 50, $3, $3),
(90002, $1, $2, 'api.example.com', 8443, 1, 200, 60, $3, $3),
(90003, $1, $2, 'files.example.com', 443, 1, 10, 20, $4, $4)`, doneID, adminID, at(9, 4), at(9, 5))
}

// TestAgentTaskExamplesContract 对 5 个 Agent 任务能力做契约测试（输入校验 → 执行 → 输出符合 outputSchema）
// 与静态检查；不依赖 specs.go 的接线（lead 接入后 TestContractAllSpecs 也会覆盖）。
func TestAgentTaskExamplesContract(t *testing.T) {
	e := newTestEnv(t)
	e.seedAgentTaskExamples(t)
	p := &contract.Principal{UserID: uuid.MustParse(exAdminUser), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI,
		Scopes: []string{"platform:admin"}, AuthTime: time.Now()}
	specs := e.svc.agentTaskSpecs()
	if len(specs) != 5 {
		t.Fatalf("agentTaskSpecs 数量 = %d，want 5", len(specs))
	}
	ids := make([]string, 0, len(specs))
	for _, sp := range specs {
		ids = append(ids, sp.ID)
		if !sp.Expose.MCP || !sp.Expose.UI {
			t.Errorf("%s 应同时暴露给 MCP 与界面（10.12 仅界面清单不含 agent.task.*）", sp.ID)
		}
		switch sp.ID {
		case "platform.agent.task.list", "platform.agent.task.get":
			if sp.Kind != contract.KindQuery || sp.Risk != contract.RiskLow || sp.Confirm != contract.ConfirmNone {
				t.Errorf("%s 应为 low 风险 query", sp.ID)
			}
		case "platform.agent.task.cancel", "platform.agent.task.resume", "platform.agent.task.answer", "platform.agent.task.resolve_effect":
			if sp.Kind != contract.KindMutation {
				t.Errorf("%s 应为 mutation", sp.ID)
			}
			// 自助类 mutation：平台个人访问令牌需要 platform:write（第 8.2 节；文档待同步登记 agent.task.cancel/resume）
			if !slices.Equal(sp.Scopes, []string{"platform:write"}) {
				t.Errorf("%s Scopes = %v，want [platform:write]", sp.ID, sp.Scopes)
			}
		default:
			t.Errorf("出现未预期的能力 %s（任务创建能力尚未设计，不应暴露）", sp.ID)
		}
	}
	if !slices.Equal(ids, []string{"platform.agent.task.cancel", "platform.agent.task.get", "platform.agent.task.list", "platform.agent.task.resume", "platform.agent.task.answer"}) {
		t.Errorf("能力 ID = %v", ids)
	}
	for _, sp := range specs {
		t.Run(sp.ID, func(t *testing.T) { checkExamples(t, sp, p) })
	}

	// 示例种子应能重复执行（-count>1）：再次 seed 后 resume 示例仍从 blocked 开始并可成功
	e.seedAgentTaskExamples(t)
	for _, sp := range specs {
		if sp.ID == "platform.agent.task.resume" {
			checkExamples(t, sp, p)
		}
	}
}
