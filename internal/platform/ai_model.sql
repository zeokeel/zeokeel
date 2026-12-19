-- 多模型（第 21.15 节，ADR-279、ADR-280；迁移 0029）。默认模型不在本表（仍是 assistant.* 设置）。

-- name: list
SELECT key, title, provider, base_url, api_key, model, max_output_tokens, supports_vision, context_window
FROM platform.ai_model
ORDER BY title, model, key;

-- name: get
SELECT key, title, provider, base_url, api_key, model, max_output_tokens, supports_vision, context_window
FROM platform.ai_model
WHERE key = $1;

-- name: get_for_update
SELECT key, title, provider, base_url, api_key, model, max_output_tokens, supports_vision, context_window
FROM platform.ai_model
WHERE key = $1
FOR UPDATE;

-- name: count
SELECT count(*) FROM platform.ai_model;

-- name: insert
INSERT INTO platform.ai_model (key, title, provider, base_url, api_key, model, max_output_tokens, updated_by, updated_at, supports_vision, context_window)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: update
-- api_key 为空串时保留原密文；$10 = false 时保留原 "支持读图" 开关（请求省略），否则写入 $11（NULL = 恢复推断，ADR-430）。
UPDATE platform.ai_model
SET title = $2, provider = $3, base_url = $4, api_key = CASE WHEN $5 = '' THEN api_key ELSE $5 END,
    model = $6, max_output_tokens = $7, updated_by = $8, updated_at = $9,
    supports_vision = CASE WHEN $10::boolean THEN $11::boolean ELSE supports_vision END,
    context_window = $12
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
