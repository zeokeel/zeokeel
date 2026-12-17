-- 离职交接（第 9.7 节，ADR-076）。

-- name: handover_apps
-- 参与交接的应用：active，$1 为空数组时全部，否则只限这些 key。
SELECT key, name FROM platform.app WHERE status = 'active' AND deleted_at IS NULL
 AND (cardinality($1::text[]) = 0 OR key = ANY($1)) ORDER BY key;

-- name: handover_user_ok
-- 普通用户（非服务账号、非 system $3）；$2 为 true 时要求在职。
SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1 AND NOT is_service AND id <> $3
 AND ($2 = false OR status = 'active'));

-- name: handover_running
SELECT id FROM platform.handover WHERE from_user = $1 AND status IN ('queued','running') LIMIT 1;

-- name: handover_insert
INSERT INTO platform.handover (id, from_user, to_user, scope, status, job_id, created_by, created_at)
VALUES ($1, $2, $3, $4, 'queued', $5, $6, $7);

-- name: handover_get
SELECT id, from_user, to_user, scope, status, job_id, report, created_by, created_at, finished_at
FROM platform.handover WHERE id = $1;

-- name: handover_get_for_update
SELECT id, from_user, to_user, scope, status, job_id, report, created_by, created_at, finished_at
FROM platform.handover WHERE id = $1 FOR UPDATE;

-- name: handover_list
SELECT id, from_user, to_user, scope, status, job_id, report, created_by, created_at, finished_at
FROM platform.handover WHERE ($1::uuid IS NULL OR from_user = $1)
 ORDER BY created_at DESC, id DESC LIMIT $2;

-- name: handover_start
UPDATE platform.handover SET status = 'running', finished_at = NULL WHERE id = $1;

-- name: handover_report
UPDATE platform.handover SET report = $2 WHERE id = $1;

-- name: handover_finish
UPDATE platform.handover SET report = $2, status = $3, finished_at = $4 WHERE id = $1;

-- name: handover_notify_admins
-- 通知全部在职的平台管理员。
-- 链接到离职交接页（ADR-245）。
INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, created_at, link)
SELECT gen_random_uuid(), rb.subject_id, NULL, 'system', $1, $2, $3, '{"page":"admin_handover"}'::jsonb FROM platform.role_binding rb JOIN platform.users x ON x.id = rb.subject_id
 WHERE rb.role = 'platform_admin' AND rb.subject_type = 'user' AND x.status = 'active';
