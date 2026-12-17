-- 助理任务通知（第 20.3.4 节，ADR-244、245）。

-- name: wait_question
-- 任务最近一次追问（ask_user / 命令审批）的第一个问题：随 tool_result 事件下发。
SELECT payload->'questions'->0 FROM platform.agent_task_event
 WHERE task_id = $1 AND type = 'tool_result' AND payload ? 'questions'
 ORDER BY seq DESC LIMIT 1;

-- name: wait_confirmation
-- 任务等待的人工确认（本人、待决定）：能力 ID 与预览（批量确认的标题在预览第一段，ADR-387）。
SELECT capability_id, coalesce(preview #>> '{}', '') FROM platform.pending_confirmation
 WHERE id = $1 AND user_id = $2 AND client_id = $3 AND status = 'pending';

-- name: app_name
SELECT name FROM platform.app WHERE key = $1;

-- name: notification_insert
INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, link, read_at, created_at)
VALUES ($1, $2, NULL, $3, $4, $5, $6, NULL, $7)
ON CONFLICT (id) DO NOTHING;

-- name: presence_touch
-- 登记 / 续期一条事件流的在场记录（ADR-427）；顺带清理一小时前就该过期的残留行。
WITH gc AS (DELETE FROM platform.agent_conversation_presence WHERE seen_at < $4::timestamptz - interval '1 hour')
INSERT INTO platform.agent_conversation_presence (stream_id, user_id, conversation_id, seen_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (stream_id) DO UPDATE SET seen_at = EXCLUDED.seen_at;

-- name: presence_clear
DELETE FROM platform.agent_conversation_presence WHERE stream_id = $1;

-- name: presence_active
-- 本人此刻是否在看这个对话：$3 之后续期过的在场记录（$3 = 迁移时间 - presenceTTL，ADR-427）。
SELECT EXISTS (SELECT 1 FROM platform.agent_conversation_presence
 WHERE conversation_id = $1 AND user_id = $2 AND seen_at > $3);
