-- 微信入站媒体（第 21.12.5 节，ADR-477）。

-- name: wechat_inbound_seen
-- 这条消息是否已处理过（下载媒体前先查，避免重复消息重复下载、重复保存）。
SELECT EXISTS (SELECT 1 FROM platform.agent_wechat_inbound WHERE binding_id = $1 AND msg_key = $2);
