-- 0032（ADR-295）：本人确认的等待类型从 approval 改为 confirmation（与审批流区分）。
-- 升级前本人确认也以 waiting_for.type = 'approval' 记录；按确认 ID 识别后改写任务行与 state_change 事件负载，
-- 前端不再需要按"最近一个待处理步骤"推断。审批流（审批实例 ID）不受影响。只改数据，不改结构。
UPDATE platform.agent_task t
   SET waiting_for = jsonb_set(t.waiting_for, '{type}', '"confirmation"')
 WHERE t.state = 'waiting_approval'
   AND t.waiting_for->>'type' = 'approval'
   AND (EXISTS (SELECT 1 FROM platform.pending_confirmation pc WHERE pc.id::text = t.waiting_for->>'id')
     OR EXISTS (SELECT 1 FROM platform.agent_task_event r
                 WHERE r.task_id = t.id AND r.type = 'tool_result' AND r.payload->>'confirmationId' = t.waiting_for->>'id'));

UPDATE platform.agent_task_event e
   SET payload = jsonb_set(e.payload, '{waitingFor,type}', '"confirmation"')
 WHERE e.type = 'state_change'
   AND e.payload->'waitingFor'->>'type' = 'approval'
   AND (EXISTS (SELECT 1 FROM platform.agent_task_event r
                 WHERE r.task_id = e.task_id AND r.type = 'tool_result' AND r.payload->>'confirmationId' = e.payload->'waitingFor'->>'id')
     OR EXISTS (SELECT 1 FROM platform.pending_confirmation pc WHERE pc.id::text = e.payload->'waitingFor'->>'id'));

-- ADR-296：等审批流的任务进入终态时写 used.approvalWithdraw 撤回标记，维护任务按此部分索引扫描（只含待撤回的少数行）。
CREATE INDEX IF NOT EXISTS ix_task_approval_withdraw ON platform.agent_task (updated_at) WHERE used ? 'approvalWithdraw';
