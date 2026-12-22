-- 任务工具与后台命令（ADR-473；迁移 0065）。

-- name: task_spawned_by
-- 任务是否由 spawn_task 派出（派出的后台任务不能再派，只派一层）。
SELECT spawned_by_task_id FROM platform.agent_task WHERE id = $1;

-- name: task_spawned_open_count
-- 某任务派出、尚未结束的后台任务数。
SELECT count(*)::int FROM platform.agent_task
 WHERE spawned_by_task_id = $1 AND state NOT IN ('done', 'failed', 'cancelled');

-- name: task_set_spawned_by
UPDATE platform.agent_task SET spawned_by_task_id = $2, spawn_key = NULLIF($3, '') WHERE id = $1;

-- name: task_spawn_by_key
-- 幂等重放（ADR-481）：同一派出方、同一幂等键已派出的后台任务。
SELECT id FROM platform.agent_task WHERE spawned_by_task_id = $1 AND spawn_key = $2;

-- name: task_status_visible
-- task_status 只能查本任务派出的后台任务与本任务的子任务（同一员工）。
SELECT EXISTS (SELECT 1 FROM platform.agent_task
 WHERE id = $1 AND user_id = $2 AND (spawned_by_task_id = $3 OR parent_task_id = $3));

-- name: task_spawned_list
-- 任务详情：本任务派出的后台任务（按派出顺序）。
SELECT id, goal, state FROM platform.agent_task
 WHERE spawned_by_task_id = $1 ORDER BY created_at, id LIMIT 50;

-- name: shell_job_running_count
SELECT count(*)::int FROM platform.agent_shell_job WHERE task_id = $1 AND status = 'running';

-- name: shell_job_insert
INSERT INTO platform.agent_shell_job (id, task_id, user_id, command, description, wait, status, started_at, deadline_at, heartbeat_at)
VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, 'running', $7, $8, $7);

-- name: shell_job_beat
-- 存活心跳（ADR-507）：所在实例定时更新，并取回命令状态与任务状态——别的实例记了 killed、或任务已结束时终止本地进程。
UPDATE platform.agent_shell_job j SET heartbeat_at = $2 WHERE id = $1
RETURNING j.status, COALESCE((SELECT t.state FROM platform.agent_task t WHERE t.id = j.task_id), 'cancelled');

-- name: shell_job_stale
-- 判定丢失的 running 命令（ADR-507）：心跳早于 $1；旧版本启动、没有心跳的命令按截止时间早于 $2。$3 为本实例正在运行的命令（不判定）；
-- $4 为空时不限任务。
SELECT id, task_id FROM platform.agent_shell_job
 WHERE status = 'running' AND id <> ALL($3::uuid[]) AND ($4::uuid IS NULL OR task_id = $4)
   AND ((heartbeat_at IS NOT NULL AND heartbeat_at < $1) OR (heartbeat_at IS NULL AND deadline_at < $2))
 ORDER BY heartbeat_at NULLS FIRST, id LIMIT $5;

-- name: shell_job_lost
-- 判定丢失：running → lost，写入说明（不覆盖已结束的命令）。
UPDATE platform.agent_shell_job SET status = 'lost', ended_at = $2, result = $3::jsonb
 WHERE id = $1 AND status = 'running';

-- name: shell_job_finish
-- 命令结束：running 前进为 $2；已先记为 killed 的只补输出（判定 lost 的不覆盖）。
UPDATE platform.agent_shell_job
   SET status = CASE WHEN status = 'running' THEN $2 ELSE status END,
       ended_at = COALESCE(ended_at, $3), result = $4::jsonb
 WHERE id = $1 AND (status = 'running' OR (status = 'killed' AND result IS NULL));

-- name: shell_job_mark
-- 终止或判定丢失（不写输出）。
UPDATE platform.agent_shell_job SET status = $2, ended_at = $3
 WHERE id = $1 AND status = 'running';

-- name: shell_job_get
SELECT id, task_id, command, COALESCE(description, ''), wait, status, started_at, deadline_at, ended_at, result
  FROM platform.agent_shell_job WHERE id = $1;

-- name: shell_job_running_ids
SELECT id FROM platform.agent_shell_job WHERE task_id = $1 AND status = 'running';

-- name: shell_job_task_list
-- 任务卡：本任务的后台命令（按启动顺序，最近 20 个；ADR-481）。
SELECT id, command, COALESCE(description, ''), wait, status, started_at, deadline_at, ended_at
  FROM (SELECT * FROM platform.agent_shell_job WHERE task_id = $1 ORDER BY started_at DESC, id DESC LIMIT 20) j
 ORDER BY started_at, id;
