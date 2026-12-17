-- name: session_list
-- 用户未过期的浏览器会话（登录设备，ADR-292）
SELECT id_hash, created_at, last_seen, host(ip), coalesce(user_agent, ''), auth_methods
FROM platform.web_session
WHERE user_id = $1 AND expires_at > $2
ORDER BY last_seen DESC, created_at DESC;

-- name: session_hashes
-- 用户的全部会话 id_hash（按句柄匹配用，含已过期未清理的）
SELECT id_hash FROM platform.web_session WHERE user_id = $1;

-- name: session_delete
DELETE FROM platform.web_session WHERE user_id = $1 AND id_hash = $2;

-- name: session_delete_others
DELETE FROM platform.web_session WHERE user_id = $1 AND id_hash <> $2;
