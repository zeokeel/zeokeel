-- 平台内置清理任务（第 11.6 节）。{{sys}} 为 app_<key>_sys。

-- name: platform_idempotency
DELETE FROM platform.idempotency WHERE created_at < now() - interval '24 hours';

-- name: app_idempotency
DELETE FROM {{sys}}.idempotency WHERE created_at < now() - interval '24 hours';

-- name: confirmation_expire
UPDATE platform.pending_confirmation SET status = 'expired'
 WHERE status = 'pending' AND expires_at < now();

-- 说明：approved 超时的恢复不再由 SQL 直接置 failed（会绕过幂等表恢复与 agent_result 写入）；
-- 由 workflow.Deps.ConfirmCleanup → platform.CleanupConfirmations 在 auth_cleanup 中执行（审计第十轮高 1）。

-- name: confirmation_purge
DELETE FROM platform.pending_confirmation
 WHERE (status IN ('executed', 'failed', 'rejected') AND coalesce(decided_at, expires_at) < now() - interval '24 hours')
    OR (status = 'expired' AND expires_at < now() - interval '24 hours');

-- name: session_purge
DELETE FROM platform.web_session WHERE expires_at < now();

-- name: auth_request_purge
DELETE FROM platform.oauth_auth_request WHERE expires_at < now();

-- name: auth_code_purge
DELETE FROM platform.oauth_grant WHERE kind = 'code' AND expires_at < now();

-- name: login_failure_purge
DELETE FROM platform.login_failure
 WHERE window_start < now() - interval '24 hours' AND (locked_until IS NULL OR locked_until < now());

-- name: instance_purge
-- 超过 10 分钟未上报心跳的实例视为已退出（进程被强制终止、未能在优雅退出时删除自己的行）。
-- 仍在运行的实例在下次心跳发现行不存在时重新登记（platform.RunInstance）。
DELETE FROM platform.instance WHERE last_seen < now() - interval '10 minutes';

-- name: quota_usage_purge
DELETE FROM platform.quota_usage WHERE day < current_date - 30;

-- name: record_share_purge
DELETE FROM {{sys}}.record_share WHERE expires_at IS NOT NULL AND expires_at < now();

-- name: outbox_purge
DELETE FROM {{sys}}.outbox WHERE dispatched_at IS NOT NULL AND dispatched_at < now() - interval '3 days';

-- name: partitions
SELECT c.relname, pg_get_expr(c.relpartbound, c.oid)
  FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
 WHERE i.inhparent = to_regclass($1);

-- name: is_partitioned
SELECT EXISTS (SELECT 1 FROM pg_partitioned_table WHERE partrelid = to_regclass($1));
