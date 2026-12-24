-- 企业机器人（第 23 章 6.2、5.7.5，ADR-391～396）的平台库 SQL。

-- name: bot_get
SELECT b.id, b.name, b.avatar, b.intro, b.greeting, b.persona, b.model_key, b.fallback_text, b.department_id, coalesce(d.name, ''),
  b.audience, b.enabled, b.created_at, b.updated_at
FROM platform.bot b LEFT JOIN platform.department d ON d.id = b.department_id
WHERE b.id = $1

-- name: bot_list
-- 列表：基本信息、绑定的知识库数、各渠道状态、近 7 天（$1 起）提问数与没答上来数、待处理的问题数。
SELECT b.id, b.name, b.avatar, b.intro, b.greeting, b.persona, b.model_key, b.fallback_text, b.department_id, coalesce(d.name, ''),
  b.audience, b.enabled, b.created_at, b.updated_at,
  (SELECT count(*) FROM platform.kb_grant g JOIN platform.kb k ON k.id = g.kb_id WHERE g.subject_type = 'bot' AND g.subject_id = b.id) AS kbs,
  coalesce((SELECT json_agg(json_build_object('kind', c.kind, 'enabled', c.enabled, 'status', c.status) ORDER BY c.created_at)
    FROM platform.bot_channel c WHERE c.bot_id = b.id), '[]'::json) AS channels,
  (SELECT count(*) FROM platform.bot_message m WHERE m.bot_id = b.id AND m.role = 'assistant' AND m.created_at >= $1) AS questions,
  (SELECT count(*) FROM platform.bot_message m WHERE m.bot_id = b.id AND m.role = 'assistant' AND m.created_at >= $1 AND NOT m.answered) AS unanswered,
  (SELECT count(*) FROM platform.bot_message m WHERE m.bot_id = b.id AND m.role = 'assistant' AND m.gap_status = 'open') AS open_gaps
FROM platform.bot b LEFT JOIN platform.department d ON d.id = b.department_id
ORDER BY lower(b.name), b.id

-- name: bot_insert
INSERT INTO platform.bot (id, name, avatar, intro, greeting, persona, model_key, fallback_text, department_id, audience, enabled, created_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)

-- name: bot_update
UPDATE platform.bot SET name = $2, avatar = $3, intro = $4, greeting = $5, persona = $6, model_key = $7, fallback_text = $8,
  department_id = $9, audience = $10, enabled = $11, updated_at = $12
WHERE id = $1

-- name: bot_delete
DELETE FROM platform.bot WHERE id = $1 RETURNING name

-- name: bot_dept_exists
SELECT EXISTS (SELECT 1 FROM platform.department WHERE id = $1)

-- name: bot_channels
SELECT c.id, c.kind, c.enabled, c.enterprise_app_id, coalesce(i.name, ''), c.config, c.secret_keys, c.status, c.last_error, c.status_at, c.updated_at
FROM platform.bot_channel c LEFT JOIN platform.idp i ON i.id = c.enterprise_app_id
WHERE c.bot_id = $1 ORDER BY c.created_at, c.kind

-- name: bot_channel_lock
SELECT id, enabled, enterprise_app_id, config, secret_cipher, secret_keys FROM platform.bot_channel WHERE bot_id = $1 AND kind = $2 FOR UPDATE

-- name: bot_channel_insert
INSERT INTO platform.bot_channel (id, bot_id, kind, enabled, enterprise_app_id, config, secret_cipher, secret_keys, status, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)

-- name: bot_channel_update
-- 修改配置：启用状态变化或配置变化后状态回到「等待连接」（停用为 off），由渠道适配器重新连接后回写。
UPDATE platform.bot_channel SET enabled = $2, enterprise_app_id = $3, config = $4, secret_cipher = $5, secret_keys = $6,
  status = $7, last_error = '', status_at = NULL, updated_at = $8
WHERE id = $1

-- name: bot_channel_set_status
UPDATE platform.bot_channel SET status = $2, last_error = $3, status_at = $4 WHERE id = $1 AND enabled

-- name: bot_channels_for_kind
-- 渠道适配器读取：某种渠道下全部启用的配置（机器人也须启用）。
SELECT c.id, c.bot_id, b.name, c.enterprise_app_id, c.config, c.secret_cipher, c.updated_at
FROM platform.bot_channel c JOIN platform.bot b ON b.id = c.bot_id
WHERE c.kind = $1 AND c.enabled AND b.enabled
ORDER BY c.created_at, c.id

-- name: bot_idp_kind
SELECT kind FROM platform.idp WHERE id = $1

-- name: bot_enterprise_apps
-- 可作为渠道企业应用的身份源（飞书 / 钉钉 / 企业微信）。
SELECT id, kind, name, enabled FROM platform.idp WHERE kind IN ('feishu','dingtalk','wecom') ORDER BY kind, name, id

-- name: bot_conversation_upsert
-- 会话按 id 哈希分区（ADR-534），(bot_id, channel, peer_key) 的唯一性在辅助表 bot_conversation_key 上：
-- 先占辅助表的键（已有时取原会话 ID），新键才建会话，已有会话只更新最近时间。返回会话 ID。
WITH k AS (
  INSERT INTO platform.bot_conversation_key AS x (bot_id, channel, peer_key, conversation_id)
  VALUES ($2::uuid, $3::text, $4::text, $1::uuid)
  ON CONFLICT (bot_id, channel, peer_key) DO UPDATE SET conversation_id = x.conversation_id
  RETURNING conversation_id
), ins AS (
  INSERT INTO platform.bot_conversation (id, bot_id, channel, peer_key, is_group, created_at, last_at)
  SELECT $1::uuid, $2::uuid, $3::text, $4::text, $5::boolean, $6::timestamptz, $6::timestamptz FROM k WHERE k.conversation_id = $1::uuid
), upd AS (
  UPDATE platform.bot_conversation c SET last_at = $6::timestamptz, is_group = $5::boolean
    FROM k WHERE c.id = k.conversation_id AND k.conversation_id <> $1::uuid
)
SELECT conversation_id FROM k

-- name: bot_history
-- 上下文：该对话 $2 之后最近 $3 条消息（按时间正序返回）。
SELECT role, content FROM (
  SELECT role, content, created_at, id FROM platform.bot_message
  WHERE conversation_id = $1 AND created_at >= $2
  ORDER BY created_at DESC, id DESC LIMIT $3
) x ORDER BY created_at, id

-- name: bot_message_insert
-- 渠道重投（同一外部消息 ID）时不插入（返回无行）。消息按会话哈希分区（ADR-534），外部消息 ID 的唯一性在辅助表
-- bot_message_external 上：用户消息带外部 ID 时先占辅助表的键，占到了才写消息。
WITH ext AS (
  INSERT INTO platform.bot_message_external (bot_id, channel, external_id, message_id, conversation_id)
  SELECT $3::uuid, $4::text, $12::text, $1::uuid, $2::uuid WHERE $12::text <> '' AND $5::text = 'user'
  ON CONFLICT DO NOTHING
  RETURNING 1
)
INSERT INTO platform.bot_message (id, conversation_id, bot_id, channel, role, content, question, citations, answered, error,
  gap_status, external_id, model_id, model_calls, input_tokens, output_tokens, cost, latency_ms, created_at)
SELECT $1::uuid, $2::uuid, $3::uuid, $4::text, $5::text, $6::text, $7::text, $8::jsonb, $9::boolean, $10::text,
  $11::text, $12::text, $13::text, $14::int, $15::bigint, $16::bigint, $17::numeric, $18::int, $19::timestamptz
 WHERE NOT ($12::text <> '' AND $5::text = 'user') OR EXISTS (SELECT 1 FROM ext)
ON CONFLICT DO NOTHING
RETURNING id

-- name: bot_usage_cost
SELECT cost::text FROM platform.usage_record WHERE id = $1

-- name: bot_conversations
-- 对话记录：$2 渠道（空为全部）、$3 关键词（空为全部，匹配提问或回答）、$4 早于该时间（翻页）、$5 条数。
SELECT c.id, c.channel, c.peer_key, c.is_group, c.created_at, c.last_at,
  count(m.id) FILTER (WHERE m.role = 'user') AS questions,
  count(m.id) FILTER (WHERE m.role = 'assistant' AND NOT m.answered) AS unanswered,
  count(m.id) FILTER (WHERE m.feedback = 1) AS up,
  count(m.id) FILTER (WHERE m.feedback = -1) AS down,
  coalesce((SELECT u.content FROM platform.bot_message u WHERE u.conversation_id = c.id AND u.role = 'user'
    ORDER BY u.created_at DESC, u.id DESC LIMIT 1), '') AS last_question
FROM platform.bot_conversation c LEFT JOIN platform.bot_message m ON m.conversation_id = c.id
WHERE c.bot_id = $1 AND ($2 = '' OR c.channel = $2) AND c.last_at < $4
  AND ($3 = '' OR EXISTS (SELECT 1 FROM platform.bot_message q WHERE q.conversation_id = c.id AND q.content ILIKE $3))
GROUP BY c.id
ORDER BY c.last_at DESC, c.id DESC
LIMIT $5

-- name: bot_conversation_get
SELECT id, bot_id, channel, peer_key, is_group, created_at, last_at FROM platform.bot_conversation WHERE id = $1

-- name: bot_messages
SELECT id, role, content, question, citations, answered, error, feedback, gap_status, input_tokens, output_tokens, cost::text, latency_ms, created_at
FROM platform.bot_message WHERE conversation_id = $1 ORDER BY created_at, id LIMIT $2

-- name: bot_feedback
-- 赞踩：只对回答；点踩的回答进入「没答上来的问题」待处理（已处理过的不再打开），取消踩时撤回尚未处理的。
UPDATE platform.bot_message SET feedback = $3::smallint,
  gap_status = CASE
    WHEN $3::smallint = -1 AND gap_status = '' THEN 'open'
    WHEN $3::smallint <> -1 AND answered AND gap_status = 'open' THEN ''
    ELSE gap_status END
WHERE id = $1 AND bot_id = $2 AND role = 'assistant'
RETURNING id

-- name: bot_gaps
-- 没答上来的问题：$1 机器人范围、$2 状态（open / converted / ignored）、$3 条数。
SELECT m.id, m.bot_id, b.name, m.question, m.content, m.channel, m.answered, m.feedback, m.error, m.gap_status, m.gap_kb_id,
  coalesce(k.name, ''), m.conversation_id, m.created_at
FROM platform.bot_message m JOIN platform.bot b ON b.id = m.bot_id LEFT JOIN platform.kb k ON k.id = m.gap_kb_id
WHERE m.bot_id = ANY ($1::uuid[]) AND m.role = 'assistant' AND m.gap_status = $2
ORDER BY m.created_at DESC, m.id DESC
LIMIT $3

-- name: bot_gap_lock
SELECT bot_id, question, gap_status FROM platform.bot_message WHERE id = $1 AND role = 'assistant' FOR UPDATE

-- name: bot_gap_set
UPDATE platform.bot_message SET gap_status = $2, gap_kb_id = $3 WHERE id = $1

-- name: bot_stats_daily
-- 按天用量（平台时区 $2）：$3 起的提问数、答上来数、赞、踩、模型调用、token 与费用。
SELECT (created_at AT TIME ZONE $2)::date AS day,
  count(*) AS questions,
  count(*) FILTER (WHERE answered) AS answered,
  count(*) FILTER (WHERE feedback = 1) AS up,
  count(*) FILTER (WHERE feedback = -1) AS down,
  coalesce(sum(model_calls), 0), coalesce(sum(input_tokens), 0), coalesce(sum(output_tokens), 0), coalesce(sum(cost), 0)::text
FROM platform.bot_message
WHERE bot_id = $1 AND role = 'assistant' AND created_at >= $3
GROUP BY 1 ORDER BY 1

-- name: bot_ids_for_kb
SELECT g.subject_id FROM platform.kb_grant g JOIN platform.bot b ON b.id = g.subject_id
WHERE g.kb_id = $1 AND g.subject_type = 'bot' ORDER BY b.name

-- name: bot_app_credential_exists
SELECT EXISTS (SELECT 1 FROM platform.enterprise_app_credential WHERE item = $1)

-- name: bot_app_credentials
-- 「企业应用」页的单项凭据（企业微信智能机器人、微信服务号）：只取是否已填写与 AppID / BotID（不取密钥）。
SELECT item, app_id FROM platform.enterprise_app_credential ORDER BY item

-- name: bot_channel_app_in_use
-- 一个企业应用只能接一个机器人：同一企业应用已被其他机器人的启用渠道使用时返回那个机器人的名称。
-- 身份源类（飞书 / 钉钉）按 enterprise_app_id 比较；单项凭据类（企业微信智能机器人、服务号）同一渠道只能有一个启用。
SELECT b.name FROM platform.bot_channel c JOIN platform.bot b ON b.id = c.bot_id
WHERE c.enabled AND c.bot_id <> $1 AND c.kind = $2 AND ($3::uuid IS NULL OR c.enterprise_app_id = $3)
ORDER BY b.name LIMIT 1

-- name: bot_enterprise_app_usage
-- 每种渠道启用的机器人渠道数（企业应用页「用于：机器人」）。
SELECT kind, count(*) FROM platform.bot_channel c JOIN platform.bot b ON b.id = c.bot_id WHERE c.enabled GROUP BY kind
