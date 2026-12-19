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

-- name: user_active_counts
-- 每用户名额判定（第 20.3.6 节，ADR-473）：其他活跃主任务（running / waiting_*，子任务不计）总数，
-- 及其中用户对话任务（priority ≥ $3）的数目；$2 为要排除的任务自身（新建时传零 UUID）。
-- 定时唤醒（wait_until：waiting_external 且 waiting_for.id = timer）不占名额（ADR-473）。
SELECT count(*)::int, (count(*) FILTER (WHERE priority >= $3))::int
  FROM platform.agent_task
 WHERE user_id = $1 AND id <> $2 AND parent_task_id IS NULL
   AND state IN ('running', 'waiting_user', 'waiting_approval', 'waiting_external')
   AND NOT (state = 'waiting_external' AND waiting_for->>'id' = 'timer');
