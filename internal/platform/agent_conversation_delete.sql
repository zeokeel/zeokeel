-- 删除个人助理会话（第 20.3.2 节）。

-- name: lock_own_personal
SELECT id FROM platform.assistant_conversation WHERE id = $1 AND user_id = $2 AND kind = 'personal' FOR UPDATE;

-- name: active_tasks
SELECT id FROM platform.agent_task
 WHERE conversation_id = $1 AND state NOT IN ('done', 'failed', 'cancelled')
 ORDER BY created_at
 LIMIT 20;

-- name: delete
DELETE FROM platform.assistant_conversation WHERE id = $1;
