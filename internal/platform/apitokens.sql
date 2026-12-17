-- 开放 API 长期令牌（第 9.6 节，ADR-080）。

-- name: token_insert
INSERT INTO platform.api_token (id, kind, user_id, client_id, name, token_hash, display_prefix, scopes, expires_at, created_by, created_at)
VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7, $8, $9, $10, $11);

-- name: token_get
SELECT id, kind, user_id, coalesce(client_id, ''), name, display_prefix, scopes, expires_at, last_used_at, last_used_ip, revoked_at, created_by, created_at
FROM platform.api_token WHERE id = $1;

-- name: token_list_by_user
-- 本人的个人访问令牌（$2 为 false 时不含已吊销的），新的在前。
SELECT id, kind, user_id, coalesce(client_id, ''), name, display_prefix, scopes, expires_at, last_used_at, last_used_ip, revoked_at, created_by, created_at
FROM platform.api_token WHERE user_id = $1 AND kind = 'personal' AND ($2 OR revoked_at IS NULL)
ORDER BY created_at DESC, id DESC LIMIT 200;

-- name: token_list_by_client
SELECT id, kind, user_id, coalesce(client_id, ''), name, display_prefix, scopes, expires_at, last_used_at, last_used_ip, revoked_at, created_by, created_at
FROM platform.api_token WHERE client_id = $1 AND ($2 OR revoked_at IS NULL)
ORDER BY created_at DESC, id DESC LIMIT 200;

-- name: token_revoke
UPDATE platform.api_token SET revoked_at = $2, revoked_by = $3 WHERE id = $1 AND revoked_at IS NULL;

-- name: token_service_client
SELECT kind, status, service_user_id FROM platform.oauth_client WHERE id = $1;

-- name: token_expiry_notice
-- 在 [$1, $2) 之间到期、未吊销的令牌，通知本人（服务密钥通知创建者）。每日执行一次，窗口为一天，因而每个令牌只提醒一次。
-- 链接到 API 令牌页（ADR-245）。
INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, created_at, link)
SELECT gen_random_uuid(), CASE WHEN t.kind = 'service' THEN t.created_by ELSE t.user_id END, NULL, 'system',
       'API 令牌「' || t.name || '」将在 7 天内到期',
       '到期后使用该令牌的集成将无法访问。如需继续使用，请创建新令牌并替换。', $3,
       CASE WHEN t.kind = 'service' THEN '{"page":"admin_clients"}' ELSE '{"page":"me_tokens"}' END::jsonb
FROM platform.api_token t JOIN platform.users u ON u.id = CASE WHEN t.kind = 'service' THEN t.created_by ELSE t.user_id END
WHERE t.revoked_at IS NULL AND t.expires_at >= $1 AND t.expires_at < $2 AND u.status = 'active';
