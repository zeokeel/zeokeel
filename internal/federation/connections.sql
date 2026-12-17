-- 我的外部授权（platform.federation.connections，第 10.14.4 节）：$1 = 用户，$2 = 现在 + 刷新提前量。
-- expired：OAuth 访问令牌已过期且没有刷新令牌（无法自动续期，下次调用会要求重新授权）。
SELECT s.id, s.prefix, s.title, s.auth->>'type',
       CASE WHEN s.auth->>'type' = 'apikey' THEN s.auth->>'per' END,
       c.user_id IS NOT NULL, c.created_at,
       COALESCE(s.auth->>'type' = 'oauth2' AND c.refresh_token IS NULL AND c.expires_at IS NOT NULL AND c.expires_at <= $2, false)
FROM platform.fed_server s
LEFT JOIN platform.fed_credential c ON c.server_id = s.id AND c.user_id = $1
WHERE s.status = 'active'
ORDER BY s.prefix
