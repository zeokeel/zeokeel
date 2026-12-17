-- 入站接口与公开表单（第 11.10、11.11 节，ADR-081、086）。{{sys}} 为 app_<key>_sys。

-- name: inbound_log_insert
INSERT INTO {{sys}}.inbound_log (id, kind, inbound_id, name, at, status, outcome, remote_ip, dedupe_key, event_id, record_id, error, duration_ms)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: inbound_log_count_since
-- 公开表单每天的提交总数（ADR-086 第 4 条 perDay）：只计成功创建的提交。
SELECT count(*) FROM {{sys}}.inbound_log
 WHERE kind = $1 AND inbound_id = $2 AND outcome = 'accepted' AND at >= $3;

-- name: inbound_log_stats
SELECT kind, name,
       count(*) FILTER (WHERE outcome IN ('accepted', 'duplicate', 'ignored')),
       count(*) FILTER (WHERE outcome IN ('rejected', 'failed')),
       max(at)
  FROM {{sys}}.inbound_log
 WHERE at >= $1
 GROUP BY kind, name;

-- name: inbound_log_list
SELECT id, kind, name, at, status, outcome, remote_ip, dedupe_key, event_id, record_id, error, duration_ms
  FROM {{sys}}.inbound_log
 WHERE ($1::text IS NULL OR kind = $1)
   AND ($2::text IS NULL OR name = $2)
   AND ($3::text IS NULL OR outcome = $3)
   AND ($4::timestamptz IS NULL OR at >= $4)
   AND ($5::timestamptz IS NULL OR at < $5)
 ORDER BY at DESC, id DESC
 LIMIT $6;

-- name: inbound_log_purge
-- 入站日志保留 30 天（ADR-081 第 5 条），由每日清理任务 inbound_log_cleanup 执行。
DELETE FROM {{sys}}.inbound_log WHERE at < now() - interval '30 days';
