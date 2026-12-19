-- Agent / 计费 / 沙箱指标与系统状态健康卡（第 15.7 节，ADR-248）。

-- name: agent_tasks
-- 未结束任务按状态计数；blocked 只计 $1 之后进入阻塞的（阻塞没有自动到期）。
SELECT state, count(*) FROM platform.agent_task
 WHERE state IN ('queued','running','waiting_user','waiting_approval','waiting_external')
    OR (state = 'blocked' AND updated_at >= $1)
 GROUP BY state;

-- name: runtimes
-- 活跃运行时按状态计数；failed 只计 $1 之后失败的（失败行永久保留用于审计）。
SELECT state, count(*) FROM platform.user_runtime
 WHERE state IN ('creating','running','resetting')
    OR (state = 'failed' AND updated_at >= $1)
 GROUP BY state;

-- name: agent_health
-- 系统状态"助理"卡：执行中（含排队）、等待员工、近 24 小时阻塞 / 失败 / 完成。
SELECT count(*) FILTER (WHERE state IN ('queued','running')),
       count(*) FILTER (WHERE state IN ('waiting_user','waiting_approval','waiting_external')),
       count(*) FILTER (WHERE state = 'blocked' AND updated_at >= $1),
       count(*) FILTER (WHERE state = 'failed' AND updated_at >= $1),
       count(*) FILTER (WHERE state = 'done' AND updated_at >= $1)
  FROM platform.agent_task
 WHERE state IN ('queued','running','waiting_user','waiting_approval','waiting_external')
    OR updated_at >= $1;

-- name: runtime_health
-- 系统状态"运行环境"卡：活跃会话运行时数、近 15 分钟失败数。
SELECT count(*) FILTER (WHERE state IN ('creating','running','resetting')),
       count(*) FILTER (WHERE state = 'failed' AND updated_at >= $1)
  FROM platform.user_runtime
 WHERE state IN ('creating','running','resetting') OR (state = 'failed' AND updated_at >= $1);

-- name: failed_jobs_recent
-- 系统状态"运维检查"卡：近 24 小时最终失败的任务（新的在前，最多 20 条；last_error 截断到 300 字）。
SELECT id, queue, kind, finished_at, left(coalesce(last_error, ''), 300)
  FROM platform.job
 WHERE status = 'failed' AND finished_at > $1
 ORDER BY finished_at DESC, id DESC
 LIMIT 20;
