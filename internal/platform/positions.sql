-- 岗位、职级与用户岗位（第 9.6 节，ADR-070、ADR-079）。

-- name: position_get
SELECT p.id, p.code, p.name, p.level, p.status,
  (SELECT count(DISTINCT up.user_id) FROM platform.user_position up WHERE up.position_id = p.id)
FROM platform.position p WHERE p.id = $1;

-- name: position_get_for_update
SELECT p.id, p.code, p.name, p.level, p.status,
  (SELECT count(DISTINCT up.user_id) FROM platform.user_position up WHERE up.position_id = p.id)
FROM platform.position p WHERE p.id = $1 FOR UPDATE;

-- name: position_list
-- $1 为 true 时包含已归档岗位；按职级从高到低、编码排序。
SELECT p.id, p.code, p.name, p.level, p.status,
  (SELECT count(DISTINCT up.user_id) FROM platform.user_position up WHERE up.position_id = p.id)
FROM platform.position p
WHERE $1 OR p.status = 'active' ORDER BY p.level DESC, p.code;

-- name: position_insert
INSERT INTO platform.position (id, code, name, level, status, created_at, updated_at)
VALUES ($1, $2, $3, $4, 'active', $5, $5);

-- name: position_update
UPDATE platform.position SET code = coalesce($2, code), name = coalesce($3, name),
  level = coalesce($4, level), updated_at = $5 WHERE id = $1;

-- name: position_sync_primary_level
-- 岗位职级变化时同步以它为主岗位的用户的 users.level。
UPDATE platform.users u SET level = $2, updated_at = $3
FROM platform.user_position up WHERE up.user_id = u.id AND up.position_id = $1 AND up.is_primary AND u.level <> $2;

-- name: position_archive
UPDATE platform.position SET status = 'archived', updated_at = $2 WHERE id = $1;

-- name: position_status_level
SELECT status, level FROM platform.position WHERE id = $1;

-- name: department_active_exists
SELECT EXISTS (SELECT 1 FROM platform.department WHERE id = $1 AND status = 'active');

-- name: user_positions_clear
DELETE FROM platform.user_position WHERE user_id = $1;

-- name: user_position_insert
INSERT INTO platform.user_position (user_id, position_id, department_id, is_primary) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: user_level_set
UPDATE platform.users SET level = $2, updated_at = $3 WHERE id = $1;

-- name: user_positions_load
-- 用户所任岗位：主岗位在前，其后按职级从高到低。
SELECT up.user_id, p.id, p.code, p.name, p.level, up.department_id, up.is_primary
FROM platform.user_position up JOIN platform.position p ON p.id = up.position_id
WHERE up.user_id = ANY($1) ORDER BY up.user_id, up.is_primary DESC, p.level DESC, p.code;

-- name: position_archived_codes
SELECT code FROM platform.position WHERE code = ANY($1) AND status <> 'active';

-- name: position_upsert_by_code
-- 组织同步按编码取岗位，不存在时新建（名称取编码、职级 0）。
INSERT INTO platform.position (id, code, name, level, status, created_at, updated_at)
VALUES ($1, $2, $2, 0, 'active', $3, $3) ON CONFLICT (code) DO UPDATE SET code = EXCLUDED.code RETURNING id, level;
