-- 浏览器插件长期配对设备（第 20.6.5 节，ADR-191）。

-- name: device_insert
INSERT INTO platform.browser_device (id, user_id, name, browser, ext_version, token_hash, created_at, last_seen_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7);

-- name: device_replace
-- 同一员工重新配对同一浏览器：旧设备标记移除。
UPDATE platform.browser_device SET revoked_at = $3, revoked_by = $2
WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: device_lookup
-- 有效设备：未移除、员工在职、90 天内连接过（从未连接的按配对时间计）。
SELECT d.id, d.user_id, coalesce(nullif(u.display_name, ''), u.username), d.name, d.browser
FROM platform.browser_device d JOIN platform.users u ON u.id = d.user_id
WHERE d.token_hash = $1 AND d.revoked_at IS NULL AND u.status = 'active'
  AND coalesce(d.last_seen_at, d.created_at) > $2;

-- name: device_touch
UPDATE platform.browser_device SET last_seen_at = $2, ext_version = CASE WHEN $3 = '' THEN ext_version ELSE $3 END
WHERE id = $1;

-- name: device_list_user
SELECT d.id, d.user_id, coalesce(nullif(u.display_name, ''), u.username), d.name, d.browser, d.ext_version, d.created_at, d.last_seen_at
FROM platform.browser_device d JOIN platform.users u ON u.id = d.user_id
WHERE d.user_id = $1 AND d.revoked_at IS NULL
ORDER BY d.created_at DESC, d.id DESC LIMIT 50;

-- name: device_list_all
SELECT d.id, d.user_id, coalesce(nullif(u.display_name, ''), u.username), d.name, d.browser, d.ext_version, d.created_at, d.last_seen_at
FROM platform.browser_device d JOIN platform.users u ON u.id = d.user_id
WHERE d.revoked_at IS NULL
ORDER BY coalesce(d.last_seen_at, d.created_at) DESC, d.id DESC LIMIT 1000;

-- name: device_revoke
-- 本人或平台管理员（$3 = true）移除设备；返回所属员工。
UPDATE platform.browser_device SET revoked_at = $4, revoked_by = $2
WHERE id = $1 AND revoked_at IS NULL AND (user_id = $2 OR $3)
RETURNING user_id;
