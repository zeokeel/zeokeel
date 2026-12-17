-- 回答反馈、编辑重发与自动标题（第六轮 r6msg，第 21.3.4.5 节，ADR-331～333）。

-- name: feedback_task_owner
-- 反馈目标任务：所有者与所属会话（个人助理会话）。
SELECT t.user_id, t.conversation_id
  FROM platform.agent_task t
 WHERE t.id = $1;

-- name: feedback_upsert
INSERT INTO platform.assistant_feedback (task_id, user_id, conversation_id, rating, reason, comment, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
ON CONFLICT (task_id) DO UPDATE
   SET rating = EXCLUDED.rating, reason = EXCLUDED.reason, comment = EXCLUDED.comment, updated_at = EXCLUDED.updated_at;

-- name: feedback_delete
DELETE FROM platform.assistant_feedback WHERE task_id = $1 AND user_id = $2;

-- name: feedback_conversation_owner
SELECT user_id, kind FROM platform.assistant_conversation WHERE id = $1;

-- name: feedback_list
SELECT task_id, rating, reason, comment, updated_at
  FROM platform.assistant_feedback
 WHERE conversation_id = $1 AND user_id = $2
 ORDER BY updated_at;

-- name: feedback_stats_totals
SELECT count(*) FILTER (WHERE rating = 'up'), count(*) FILTER (WHERE rating = 'down')
  FROM platform.assistant_feedback
 WHERE updated_at >= $1;

-- name: feedback_stats_reasons
SELECT COALESCE(reason, 'none'), count(*)
  FROM platform.assistant_feedback
 WHERE rating = 'down' AND updated_at >= $1
 GROUP BY 1
 ORDER BY 2 DESC, 1;

-- name: feedback_stats_recent
-- 最近带补充说明（或原因）的踩：员工显示名、问题摘要（任务目标前 120 字）。
SELECT f.task_id, f.reason, COALESCE(f.comment, ''), f.updated_at, COALESCE(u.display_name, u.username, ''), left(t.goal, 120)
  FROM platform.assistant_feedback f
  JOIN platform.agent_task t ON t.id = f.task_id
  LEFT JOIN platform.users u ON u.id = f.user_id
 WHERE f.rating = 'down' AND f.updated_at >= $1 AND (f.comment IS NOT NULL OR f.reason IS NOT NULL)
 ORDER BY f.updated_at DESC
 LIMIT 20;

-- name: replace_target
-- replaceFrom 目标：所在会话与对应的员工消息 seq（只看未被替换的消息）。
SELECT t.conversation_id, m.seq
  FROM platform.agent_task t
  JOIN platform.assistant_message m
    ON m.conversation_id = t.conversation_id AND m.role = 'user' AND m.result->>'taskId' = t.id::text AND m.superseded_at IS NULL
 WHERE t.id = $1
 ORDER BY m.seq
 LIMIT 1;

-- name: replace_active_count
-- 将被替换的轮次（seq ≥ 目标消息）中尚未结束的任务数。
SELECT count(*)
  FROM platform.agent_task t
 WHERE t.conversation_id = $1
   AND t.state NOT IN ('done', 'failed', 'cancelled')
   AND EXISTS (SELECT 1 FROM platform.assistant_message m
                WHERE m.conversation_id = $1 AND m.seq >= $2 AND m.superseded_at IS NULL
                  AND m.result->>'taskId' = t.id::text);

-- name: replace_supersede
UPDATE platform.assistant_message
   SET superseded_at = $3
 WHERE conversation_id = $1 AND seq >= $2 AND superseded_at IS NULL;

-- name: title_candidate
-- 自动标题：会话为个人助理且仍在等待生成（title_source = message）；返回任务状态、首条员工消息与对应回复，
-- 以及任务是否已有步骤或模型回复（被停止的任务据此判断是否值得起标题，ADR-372）。
SELECT c.id, t.state,
       COALESCE((SELECT content FROM platform.assistant_message
                  WHERE conversation_id = c.id AND role = 'user' AND superseded_at IS NULL ORDER BY seq LIMIT 1), '[]'::jsonb),
       COALESCE((SELECT content FROM platform.assistant_message
                  WHERE conversation_id = c.id AND role = 'assistant' AND superseded_at IS NULL ORDER BY seq LIMIT 1), '[]'::jsonb),
       EXISTS (SELECT 1 FROM platform.agent_task_event e
                WHERE e.task_id = t.id AND e.type IN ('tool_started', 'assistant_message'))
  FROM platform.agent_task t
  JOIN platform.assistant_conversation c ON c.id = t.conversation_id
 WHERE t.id = $1 AND c.kind = 'personal' AND c.title_source = 'message';

-- name: title_set
-- 只在仍为 message 时写入（与员工改名并发时以员工为准）；title 为空表示保留原话、只改来源。
UPDATE platform.assistant_conversation
   SET title = CASE WHEN $2 = '' THEN title ELSE $2 END, title_source = 'auto'
 WHERE id = $1 AND title_source = 'message';

-- name: title_reset_after_replace
-- 编辑首条消息重新运行（ADR-365）：替换后会话里已没有有效的员工消息时，标题回到新问题原话、来源回到 message，
-- 完成后重新生成自动标题；员工手动改过名（user）的不动。
UPDATE platform.assistant_conversation c
   SET title = $2, title_source = 'message'
 WHERE c.id = $1 AND c.title_source IN ('message', 'auto')
   AND NOT EXISTS (SELECT 1 FROM platform.assistant_message m
                    WHERE m.conversation_id = c.id AND m.role = 'user' AND m.superseded_at IS NULL);
