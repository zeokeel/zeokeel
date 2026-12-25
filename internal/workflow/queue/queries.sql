-- 任务队列（第 11.1 节、第 4.5.7 节）。除 enqueue 外全部以 zeokeel_platform_rw 执行。

-- name: enqueue
-- 去重必须写出部分索引的谓词（第 11.1.3 节）。不带 RETURNING：应用 rw 角色只有列 unique_key、status 的 SELECT。
INSERT INTO platform.job (id, queue, kind, app_key, payload, priority, run_at, max_attempts,
                          status, unique_key, created_by, created_at, env)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'queued', $9, $10, now(), $11)
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running')
DO NOTHING;

-- name: enqueue_many
-- 一批任务一条语句入队（ADR-537）：参数为各列的数组；批内与已有任务的 unique_key 冲突都跳过。
-- 应用 rw 角色不能 RETURNING，因此对本批出现的每个队列都 NOTIFY（去重后没有新任务时只是一次空唤醒）。
WITH ins AS (
  INSERT INTO platform.job (id, queue, kind, app_key, payload, priority, run_at, max_attempts,
                            status, unique_key, created_by, created_at, env)
  SELECT v.id, v.queue, v.kind, v.app_key, v.payload::jsonb, v.priority, v.run_at, v.max_attempts,
         'queued', v.unique_key, v.created_by, now(), v.env
    FROM unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::int2[], $7::timestamptz[], $8::int4[],
                $9::text[], $10::uuid[], $11::text[])
         AS v(id, queue, kind, app_key, payload, priority, run_at, max_attempts, unique_key, created_by, env)
  ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running')
  DO NOTHING
)
SELECT pg_notify($12, q) FROM (SELECT DISTINCT unnest($2::text[]) AS q) d;

-- name: claim
UPDATE platform.job SET status = 'running', locked_by = $2,
       locked_until = now() + interval '60 seconds', attempts = attempts + 1
 WHERE id IN (SELECT id FROM platform.job
               WHERE queue = $1 AND status = 'queued' AND run_at <= now()
               ORDER BY priority DESC, run_at
               LIMIT $3 FOR UPDATE SKIP LOCKED)
RETURNING id, queue, kind, coalesce(app_key, ''), payload, priority, run_at, attempts, max_attempts, status,
          locked_by, locked_until, coalesce(last_error, ''), coalesce(unique_key, ''), created_by, progress, result,
          created_at, finished_at, env;

-- name: get
SELECT id, queue, kind, coalesce(app_key, ''), payload, priority, run_at, attempts, max_attempts, status,
       locked_by, locked_until, coalesce(last_error, ''), coalesce(unique_key, ''), created_by, progress, result,
       created_at, finished_at, env
  FROM platform.job WHERE id = $1;

-- name: renew
UPDATE platform.job SET locked_until = now() + interval '60 seconds'
 WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: complete
UPDATE platform.job SET status = 'succeeded', result = $3, finished_at = now(),
       locked_by = NULL, locked_until = NULL
 WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: fail
UPDATE platform.job SET status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
       run_at = now() + $4::interval, last_error = $3,
       finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
       locked_by = NULL, locked_until = NULL
 WHERE id = $1 AND locked_by = $2 AND status = 'running'
RETURNING status;

-- name: fail_now
UPDATE platform.job SET status = 'failed', last_error = $3, finished_at = now(),
       locked_by = NULL, locked_until = NULL
 WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: continue
-- 续推进不新插入任务：把当前任务行改回 queued（第 11.4.2 节）。
UPDATE platform.job
   SET status = 'queued', run_at = $3, attempts = 0, releases = 0,
       locked_by = NULL, locked_until = NULL,
       payload = jsonb_set(payload, '{seq}', to_jsonb($4::int)),
       unique_key = $5
 WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: release
-- 优雅退出时归还未完成的任务（第 3.4 节）。前 $3 次归还本次尝试不计数；之后计数，attempts 已达上限时改为 failed
-- （ADR-474：每次都跑到实例退出的任务不会无限循环）。
UPDATE platform.job SET
       attempts = CASE WHEN releases < $3 THEN greatest(attempts - 1, 0) ELSE attempts END,
       status = CASE WHEN releases >= $3 AND attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
       finished_at = CASE WHEN releases >= $3 AND attempts >= max_attempts THEN now() END,
       last_error = CASE WHEN releases >= $3 AND attempts >= max_attempts
                         THEN '多次在实例退出时仍未完成，已停止重试' ELSE last_error END,
       releases = releases + 1,
       locked_by = NULL, locked_until = NULL
 WHERE id = $1 AND locked_by = $2 AND status = 'running'
RETURNING status;

-- name: cancel
UPDATE platform.job SET status = 'cancelled', finished_at = now(), locked_by = NULL, locked_until = NULL
 WHERE id = $1 AND status IN ('queued', 'running');

-- name: progress
UPDATE platform.job SET progress = $3
 WHERE id = $1 AND locked_by = $2 AND status = 'running';

-- name: reap
-- 租约过期的任务改回 queued；attempts 已达上限时改为 failed（第 11.1.2 节）。
UPDATE platform.job SET
       status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
       finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
       last_error = coalesce(last_error, '租约过期（实例中断）'),
       locked_by = NULL, locked_until = NULL
 WHERE status = 'running' AND locked_until < now()
RETURNING id, status;

-- name: purge
-- succeeded、cancelled 保留 7 天，failed 保留 30 天。
DELETE FROM platform.job
 WHERE (status IN ('succeeded', 'cancelled') AND finished_at < now() - interval '7 days')
    OR (status = 'failed' AND finished_at < now() - interval '30 days');

-- name: health_failed
-- 近 24 小时最终失败的任务数，按 kind（doctor 队列健康，ADR-474）。
SELECT kind, count(*)::int FROM platform.job
 WHERE status = 'failed' AND finished_at > now() - interval '24 hours'
 GROUP BY kind ORDER BY count(*) DESC, kind;

-- name: health_oldest_queued
-- 最老的到期排队任务已等待的秒数；没有到期排队任务时为 0。
SELECT coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8 FROM platform.job
 WHERE status = 'queued' AND run_at <= now();
