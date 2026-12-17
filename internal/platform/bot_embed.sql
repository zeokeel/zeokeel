-- 企业机器人网页嵌入与微信服务号（第 23.6.3.2 节，ADR-409～411）的平台库 SQL。

-- name: bot_web_channel
-- 管理端：机器人与它的网页渠道（还没有渠道时渠道列为空）。
SELECT b.name, b.enabled, c.id, coalesce(c.enabled, false), coalesce(c.access_key, '')
FROM platform.bot b LEFT JOIN platform.bot_channel c ON c.bot_id = b.id AND c.kind = 'web'
WHERE b.id = $1

-- name: bot_web_ensure
-- 保存网页渠道后：没有访问密钥时生成一个；网页渠道启用即可用（没有需要等待的连接）。
UPDATE platform.bot_channel SET access_key = coalesce(access_key, $2),
  status = CASE WHEN enabled THEN 'connected' ELSE 'off' END, last_error = '', status_at = $3
WHERE id = $1

-- name: bot_web_reset
-- 重置访问密钥：没有网页渠道时建一条未启用的（只为保存密钥）。
INSERT INTO platform.bot_channel (id, bot_id, kind, enabled, access_key, created_at, updated_at)
VALUES ($1, $2, 'web', false, $3, $4, $4)
ON CONFLICT (bot_id, kind) DO UPDATE SET access_key = EXCLUDED.access_key, updated_at = EXCLUDED.updated_at

-- name: bot_web_by_key
SELECT c.id, b.id, b.name, b.avatar, b.intro, b.greeting, b.audience, b.enabled, c.enabled
FROM platform.bot_channel c JOIN platform.bot b ON b.id = c.bot_id
WHERE c.kind = 'web' AND c.access_key = $1

-- name: bot_mp_channel
SELECT c.id, b.id, b.name, b.greeting, b.audience, b.enabled, c.enabled, c.secret_cipher
FROM platform.bot_channel c JOIN platform.bot b ON b.id = c.bot_id
WHERE c.bot_id = $1 AND c.kind = 'mp'
