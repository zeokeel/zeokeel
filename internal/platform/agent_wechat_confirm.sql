-- 微信里完成确认（第 21.12.5 节，ADR-389、390）。

-- name: pending_open
-- 该绑定未关闭的待确认项（编号升序）。
SELECT id, no, kind, ref, task_id, title, created_at FROM platform.agent_wechat_pending
 WHERE binding_id = $1 AND closed_at IS NULL ORDER BY no;

-- name: pending_insert
-- 登记一项：编号 = 未关闭项最大编号 + 1；同一项重复推送不重复登记。
INSERT INTO platform.agent_wechat_pending (id, binding_id, user_id, no, kind, ref, task_id, title, created_at)
SELECT $1, $2, $3, coalesce(max(no), 0) + 1, $4, $5, $6, $7, $8
  FROM platform.agent_wechat_pending WHERE binding_id = $2 AND closed_at IS NULL
ON CONFLICT (binding_id, kind, task_id, ref) DO NOTHING;

-- name: pending_no
SELECT no FROM platform.agent_wechat_pending WHERE binding_id = $1 AND kind = $2 AND task_id = $3 AND ref = $4;

-- name: pending_close
UPDATE platform.agent_wechat_pending SET closed_at = $2, closed_reason = $3 WHERE id = $1 AND closed_at IS NULL;

-- name: pending_recent_closed
-- 最近关闭的一项（$2 之后登记的；$3 > 0 时只看该编号）。
SELECT no, title, closed_reason FROM platform.agent_wechat_pending
 WHERE binding_id = $1 AND closed_at IS NOT NULL AND created_at > $2 AND ($3 = 0 OR no = $3)
 ORDER BY closed_at DESC, created_at DESC, id DESC LIMIT 1;

-- name: confirmation_state
SELECT status, expires_at, coalesce(decided_via, '') FROM platform.pending_confirmation WHERE id = $1;

-- name: task_waiting
SELECT state, waiting_for FROM platform.agent_task WHERE id = $1;

-- name: wait_command
-- 命令审批卡的命令原文与原因（随 tool_result 事件下发的第一个问题）。
SELECT coalesce(payload->'questions'->0->>'command', ''), coalesce(payload->'questions'->0->>'text', '') FROM platform.agent_task_event
 WHERE task_id = $1 AND type = 'tool_result' AND payload ? 'questions'
 ORDER BY seq DESC LIMIT 1;

-- name: cleanup
DELETE FROM platform.agent_wechat_pending WHERE created_at < $1;
