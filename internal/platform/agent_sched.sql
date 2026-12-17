-- Agent 调度可靠性（ADR-319；迁移 0038）。

-- name: task_quarantine
-- 无法解码的任务直接转 failed（不经 transitionTaskTx：它需要先解码任务行）；已是终态的不动。
UPDATE platform.agent_task
   SET state = 'failed', waiting_for = NULL, lease_until = NULL, heartbeat_at = NULL, retry_after = NULL,
       error = jsonb_build_object('reason', $2::text, 'message', $3::text), updated_at = GREATEST(updated_at, $4)
 WHERE id = $1 AND state NOT IN ('done', 'failed', 'cancelled')
RETURNING state;

-- name: task_run_error_lock
-- 本 worker 仍持有租约时锁定任务并读取连续出错次数（租约已变化 = 已被他人接管或已结束，不计数）。
SELECT run_errors FROM platform.agent_task
 WHERE id = $1 AND state = 'running' AND lease_until = $2
   FOR UPDATE;

-- name: task_run_error_backoff
-- 记一次执行出错：释放租约并在 retry_after 之前不再领取。
UPDATE platform.agent_task
   SET run_errors = run_errors + 1, retry_after = $2, lease_until = NULL, heartbeat_at = NULL, updated_at = GREATEST(updated_at, $3)
 WHERE id = $1;

-- name: task_run_ok
-- 执行正常返回：清零连续出错计数。
UPDATE platform.agent_task SET run_errors = 0, retry_after = NULL
 WHERE id = $1 AND (run_errors <> 0 OR retry_after IS NOT NULL);
