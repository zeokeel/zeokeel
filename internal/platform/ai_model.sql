-- 多模型（第 21.15 节，ADR-279、ADR-280；迁移 0029）。默认模型不在本表（仍是 assistant.* 设置）。
-- 渠道（ADR-491，迁移 0070）：接入方式取所属渠道；channel_key = 'default' 的行由 Go 代码改用 assistant.* 设置。

-- name: list
SELECT m.key, m.title, coalesce(c.provider, m.provider), coalesce(c.base_url, m.base_url), coalesce(c.api_key, m.api_key),
       m.model, m.max_output_tokens, m.supports_vision, m.context_window, m.channel_key, m.params
FROM platform.ai_model m LEFT JOIN platform.ai_channel c ON c.key = m.channel_key
ORDER BY m.title, m.model, m.key;

-- name: get
SELECT m.key, m.title, coalesce(c.provider, m.provider), coalesce(c.base_url, m.base_url), coalesce(c.api_key, m.api_key),
       m.model, m.max_output_tokens, m.supports_vision, m.context_window, m.channel_key, m.params
FROM platform.ai_model m LEFT JOIN platform.ai_channel c ON c.key = m.channel_key
WHERE m.key = $1;

-- name: get_for_update
SELECT m.key, m.title, coalesce(c.provider, m.provider), coalesce(c.base_url, m.base_url), coalesce(c.api_key, m.api_key),
       m.model, m.max_output_tokens, m.supports_vision, m.context_window, m.channel_key, m.params
FROM platform.ai_model m LEFT JOIN platform.ai_channel c ON c.key = m.channel_key
WHERE m.key = $1
FOR UPDATE OF m;

-- name: count
SELECT count(*) FROM platform.ai_model;

-- name: insert
-- provider / base_url / api_key 列只是建行时渠道的副本（读取一律以渠道为准，ADR-491）。
INSERT INTO platform.ai_model (key, title, provider, base_url, api_key, model, max_output_tokens, updated_by, updated_at, supports_vision, context_window, channel_key, params)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb);

-- name: update
-- $8 = false 时保留原 "支持读图" 开关（请求省略），否则写入 $9（NULL = 恢复推断，ADR-430）；接入方式在渠道上（ADR-491）。
-- $11 = false 时保留原模型参数（请求省略），否则写入 $12（NULL = 清除，ADR-520）。
UPDATE platform.ai_model
SET title = $2, channel_key = $3, model = $4, max_output_tokens = $5, updated_by = $6, updated_at = $7,
    supports_vision = CASE WHEN $8::boolean THEN $9::boolean ELSE supports_vision END,
    context_window = $10,
    params = CASE WHEN $11::boolean THEN $12::jsonb ELSE params END
WHERE key = $1;

-- name: delete
DELETE FROM platform.ai_model WHERE key = $1;

-- name: priced_models
-- 给定模型名中当前有生效价目的，及其输入 + 输出单价（每百万 token）。
SELECT model_id, (input_per_mtok + output_per_mtok)::text
FROM platform.model_price
WHERE model_id = ANY($1::text[]) AND effective_from <= $2 AND (effective_to IS NULL OR effective_to > $2);

-- name: delete_setting
-- 设为默认时清除默认模型的 "支持读图" 显式值（推断，ADR-430）或上下文长度（未设置，ADR-465）。
DELETE FROM platform.setting WHERE key = $1;

-- name: channel_list
-- 渠道与其下模型数（默认渠道不在表中）。
SELECT c.key, c.title, c.provider, c.base_url, c.api_key, (SELECT count(*) FROM platform.ai_model m WHERE m.channel_key = c.key)
FROM platform.ai_channel c
ORDER BY c.title, c.key;

-- name: channel_get
SELECT key, title, provider, base_url, api_key FROM platform.ai_channel WHERE key = $1;

-- name: channel_count
SELECT count(*) FROM platform.ai_channel;

-- name: channel_insert
INSERT INTO platform.ai_channel (key, title, provider, base_url, api_key, updated_by, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: channel_update
-- api_key 为空串时保留原密文。
UPDATE platform.ai_channel
SET title = $2, provider = $3, base_url = $4, api_key = CASE WHEN $5 = '' THEN api_key ELSE $5 END, updated_by = $6, updated_at = $7
WHERE key = $1;

-- name: channel_delete
DELETE FROM platform.ai_channel WHERE key = $1;

-- name: channel_models
SELECT count(*) FROM platform.ai_model WHERE channel_key = $1;

-- name: default_channel_models
SELECT count(*) FROM platform.ai_model WHERE channel_key = 'default';
