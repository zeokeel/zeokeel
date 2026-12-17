-- 服务时限计时（第 11.12 节，ADR-091）。

-- name: sla_lock
-- 同一条记录的计时串行处理（事务级 advisory lock）。
SELECT pg_advisory_xact_lock(hashtextextended('sla:' || $1 || ':' || $2::text, 0));

-- name: sla_load
SELECT sla, calendar, status, coalesce(title, ''), started_at, segment_from, elapsed_s, paused_s, paused_at, target_s, due_at, warn_at, warned,
       breached_at, stopped_at, row_version, coalesce(notify_to, '{}'::jsonb)
  FROM {{sys}}.sla_clock WHERE object_id = $1 AND record_id = $2;

-- name: sla_upsert
INSERT INTO {{sys}}.sla_clock (object_id, record_id, sla, calendar, status, title, started_at, segment_from, elapsed_s, paused_s, paused_at,
       target_s, due_at, warn_at, warned, breached_at, stopped_at, row_version, notify_to, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
ON CONFLICT (object_id, record_id, sla) DO UPDATE SET calendar = EXCLUDED.calendar, status = EXCLUDED.status, title = EXCLUDED.title,
       segment_from = EXCLUDED.segment_from, elapsed_s = EXCLUDED.elapsed_s, paused_s = EXCLUDED.paused_s, paused_at = EXCLUDED.paused_at,
       target_s = EXCLUDED.target_s, due_at = EXCLUDED.due_at, warn_at = EXCLUDED.warn_at, warned = EXCLUDED.warned,
       breached_at = EXCLUDED.breached_at, stopped_at = EXCLUDED.stopped_at, row_version = EXCLUDED.row_version,
       notify_to = EXCLUDED.notify_to, updated_at = EXCLUDED.updated_at;

-- name: sla_due
-- 每分钟扫描：到期或到预警时刻的运行中计时（其他实例正在处理的跳过）。
SELECT object_id, record_id, sla, calendar, status, coalesce(title, ''), started_at, segment_from, elapsed_s, paused_s, paused_at, target_s,
       due_at, warn_at, warned, breached_at, stopped_at, row_version, coalesce(notify_to, '{}'::jsonb)
  FROM {{sys}}.sla_clock
 WHERE status = 'running' AND (due_at <= $1 OR (warn_at <= $1 AND NOT warned))
 ORDER BY due_at LIMIT $2 FOR UPDATE SKIP LOCKED;

-- name: sla_running_on
-- 日历变更后的批量重算：使用该日历的运行中计时（第 11.12 节第 5 条）。
SELECT object_id, record_id, sla, calendar, status, coalesce(title, ''), started_at, segment_from, elapsed_s, paused_s, paused_at, target_s,
       due_at, warn_at, warned, breached_at, stopped_at, row_version, coalesce(notify_to, '{}'::jsonb)
  FROM {{sys}}.sla_clock
 WHERE status = 'running' AND calendar = $1 AND segment_from IS NOT NULL
 ORDER BY object_id, record_id
   FOR UPDATE;
