-- 处理过程与工作日志（第 21.3.4.6 节，ADR-367）：编辑重发 / 重新生成时把被替换的回答从工作日志里去掉。

-- name: superseded_answers
-- 将被替换的轮次（seq ≥ 目标员工消息）里的助理回答：所属员工、任务目标与回答内容。
SELECT t.user_id, t.goal, m.content
  FROM platform.assistant_message m
  JOIN platform.agent_task t ON t.id = CASE WHEN pg_input_is_valid(m.result->>'taskId', 'uuid') THEN (m.result->>'taskId')::uuid END
 WHERE m.conversation_id = $1 AND m.seq >= $2 AND m.role = 'assistant' AND m.superseded_at IS NULL;

-- name: recent_daily_logs
-- 员工最近 7 天的工作日志（被替换的回答一般就在这几天里）。
SELECT id, content
  FROM platform.agent_memory
 WHERE user_id = $1 AND kind = 'daily'
 ORDER BY day DESC
 LIMIT 7
   FOR UPDATE;

-- name: update_daily_log
UPDATE platform.agent_memory
   SET content = $3, tokens = to_tsvector('simple', $4), updated_at = now()
 WHERE id = $1 AND user_id = $2 AND kind = 'daily';

-- name: delete_daily_log
DELETE FROM platform.agent_memory
 WHERE id = $1 AND user_id = $2 AND kind = 'daily';
