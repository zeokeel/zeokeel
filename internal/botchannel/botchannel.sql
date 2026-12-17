-- 渠道层（第 23.6.3.1 节）：租约与连接状态。bot_channel 由 r7bot 建（迁移 0053），租约列见迁移 0054。

-- name: claim
-- 认领或续约：$1 渠道 ID 列表，$2 实例，$3 租约到期时间，$4 现在。只认领启用的渠道。
UPDATE platform.bot_channel
   SET lease_owner = $2, lease_until = $3
 WHERE id = ANY($1::uuid[]) AND enabled
   AND (lease_owner IS NULL OR lease_owner = $2 OR lease_until IS NULL OR lease_until < $4)
RETURNING id;

-- name: release
UPDATE platform.bot_channel SET lease_owner = NULL, lease_until = NULL
 WHERE id = ANY($1::uuid[]) AND lease_owner = $2;

-- name: statuses
-- 某个机器人的钉钉 / 飞书 / 企业微信渠道及连接状态；$2 现在（判断是否有实例在维持连接）。
SELECT id, kind, enabled, status, last_error, status_at, coalesce(lease_until > $2, false)
  FROM platform.bot_channel
 WHERE bot_id = $1 AND kind IN ('wecom','feishu','dingtalk')
 ORDER BY created_at, id;
