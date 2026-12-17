-- 通知偏好与通知中心（第 10.13 节，ADR-093）。

-- name: pref_list
SELECT kind, channels FROM platform.notify_pref WHERE user_id = $1;

-- name: pref_upsert
INSERT INTO platform.notify_pref (user_id, kind, channels) VALUES ($1, $2, $3)
ON CONFLICT (user_id, kind) DO UPDATE SET channels = EXCLUDED.channels;

-- name: notification_count
-- 本人未读通知按类别计数。
SELECT kind, count(*) FROM platform.notification WHERE user_id = $1 AND read_at IS NULL GROUP BY kind;

-- name: notification_mark_all
-- 全部已读：可按类别、应用缩小范围（'' 为不限）。
UPDATE platform.notification SET read_at = $2
 WHERE user_id = $1 AND read_at IS NULL AND ($3 = '' OR kind = $3) AND ($4 = '' OR app_key = $4);
