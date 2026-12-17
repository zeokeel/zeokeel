-- 组织同步写入平台（第 9.4.2 节）与调度存储（第 9.4.3 节）。

-- name: sync_departments
-- 属于该同步的部门：code 以 "<provider>:" 开头（含已归档）。
SELECT id, code, name, parent_id, sort, leader_id, status = 'archived'
FROM platform.department WHERE starts_with(code, $1)
ORDER BY code;

-- name: sync_users
-- 经 user_identity 关联到该 IdP 的用户；is_service 与 system 用户永远不参与同步。
SELECT u.id, i.subject, u.username, u.display_name, coalesce(u.email, ''), coalesce(u.phone, ''), u.manager_id, u.status = 'active'
FROM platform.user_identity i JOIN platform.users u ON u.id = i.user_id
WHERE i.idp_id = $1 AND NOT u.is_service AND u.id <> $2
ORDER BY i.subject;

-- name: sync_memberships
SELECT user_id, dept_id, is_primary, coalesce(title, '')
FROM platform.user_department WHERE user_id = ANY($1::uuid[])
ORDER BY user_id, dept_id;

-- name: dept_insert
INSERT INTO platform.department (id, parent_id, name, code, leader_id, sort, status) VALUES ($1, $2, $3, $4, $5, $6, 'active');

-- name: dept_lock
SELECT parent_id FROM platform.department WHERE id = $1 FOR UPDATE;

-- name: dept_update
UPDATE platform.department SET parent_id = $2, name = $3, sort = $4, leader_id = $5, status = 'active' WHERE id = $1;

-- name: dept_active_children
SELECT count(*) FROM platform.department WHERE parent_id = $1 AND status = 'active';

-- name: dept_archive
UPDATE platform.department SET status = 'archived' WHERE id = $1;

-- name: user_insert
-- 同步新建的用户：active、无本地密码；用户名或 email 冲突时不插入（返回 0 行）。
INSERT INTO platform.users (id, username, display_name, email, phone, status, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, 'active', $6, $6)
ON CONFLICT DO NOTHING;

-- name: identity_insert
INSERT INTO platform.user_identity (idp_id, subject, user_id) VALUES ($1, $2, $3);

-- name: email_taken
SELECT EXISTS (SELECT 1 FROM platform.users WHERE lower(email) = lower($1) AND id <> $2);

-- name: user_update
UPDATE platform.users SET display_name = $2, email = $3, phone = $4, updated_at = $5 WHERE id = $1;

-- name: user_set_status
-- 停用时记录离职时间 left_at（已有则保留），恢复为 active 时清空（ADR-076）。
UPDATE platform.users SET status = $2, updated_at = $3,
       left_at = CASE WHEN $2 = 'disabled' THEN coalesce(left_at, $3) END
 WHERE id = $1;

-- name: identity_set_im_users
-- $2 subject 数组、$3 对应的 IM 用户 ID 数组（ADR-084）；只更新有变化的行。
UPDATE platform.user_identity i SET im_user_id = x.im
  FROM unnest($2::text[], $3::text[]) AS x(sub, im)
 WHERE i.idp_id = $1 AND i.subject = x.sub AND i.im_user_id IS DISTINCT FROM x.im;

-- name: idp_credentials
SELECT kind, config, secret, enabled, sync FROM platform.idp WHERE id = $1;

-- name: sync_targets
SELECT id, sync FROM platform.idp WHERE enabled AND sync IS NOT NULL ORDER BY id;

-- name: schedule_get
SELECT last_fire_at FROM platform.schedule_state WHERE key = $1;

-- name: schedule_set
INSERT INTO platform.schedule_state (key, last_fire_at) VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET last_fire_at = excluded.last_fire_at;
