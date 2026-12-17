-- 助理联网工具（第 21.8.6 节，ADR-274；迁移 0027）。

-- name: web_search_usage_insert
-- 一次成功的联网搜索：按次计量（token 与费用为 0、直接结清），部门取员工主部门。
INSERT INTO platform.usage_record
  (at, user_id, department_id, task_id, conversation_id, app, purpose, model_id, input_tokens, output_tokens, cache_read_tokens,
   cost, reserved, settled, currency, price_snapshot, request_id)
SELECT $1, $2,
       (SELECT dept_id FROM platform.user_department WHERE user_id = $2 AND is_primary = true LIMIT 1),
       $3, $4, NULL, 'web_search', $5, 0, 0, 0, 0, 0, true, 'CNY', $6::jsonb, $7;
