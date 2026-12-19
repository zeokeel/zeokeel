-- 助理行为审计 agent_activity（第 21.17.2 节，ADR-476）与离职清理（第 21.17.3 节）。

-- name: activity_insert
INSERT INTO platform.agent_activity (at, user_id, task_id, kind, action, summary, outcome)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7);

-- name: activity_task_turns
SELECT count(*) FROM platform.agent_turn_record WHERE task_id = $1;

-- name: activity_query
SELECT id, at, user_id, task_id, kind, action, summary, outcome
  FROM platform.agent_activity
 WHERE ($1::uuid IS NULL OR user_id = $1)
   AND ($2::text IS NULL OR kind = $2)
   AND ($3::timestamptz IS NULL OR at >= $3)
   AND ($4::timestamptz IS NULL OR at < $4)
   AND ($5::bigint IS NULL OR id < $5)
 ORDER BY id DESC
 LIMIT $6;

-- name: offboard_active_tasks
SELECT t.id FROM platform.agent_task t JOIN platform.users u ON u.id = t.user_id
 WHERE u.status = 'disabled' AND t.state NOT IN ('done', 'failed', 'cancelled')
 ORDER BY t.created_at
 LIMIT $1;

-- name: offboard_due_users
SELECT u.id FROM platform.users u
 WHERE u.status = 'disabled' AND u.left_at IS NOT NULL AND u.left_at < $1
   AND (EXISTS (SELECT 1 FROM platform.assistant_conversation c WHERE c.user_id = u.id AND c.kind = 'personal')
     OR EXISTS (SELECT 1 FROM platform.agent_task t WHERE t.user_id = u.id)
     OR EXISTS (SELECT 1 FROM platform.agent_memory m WHERE m.user_id = u.id)
     OR EXISTS (SELECT 1 FROM platform.agent_profile p WHERE p.user_id = u.id)
     OR EXISTS (SELECT 1 FROM platform.agent_routine r WHERE r.user_id = u.id)
     OR EXISTS (SELECT 1 FROM platform.agent_auto_rule a WHERE a.user_id = u.id)
     OR EXISTS (SELECT 1 FROM platform.agent_grant_token g WHERE g.user_id = u.id))
 ORDER BY u.left_at
 LIMIT $2;

-- name: offboard_lock_user
SELECT status, left_at FROM platform.users WHERE id = $1 FOR UPDATE;

-- name: offboard_clear_blackboard_refs
-- 黑板的 created_by_task_id 外键不级联（0015）：先置空指向待删任务的引用，否则删除任务失败。
UPDATE platform.agent_blackboard SET created_by_task_id = NULL
 WHERE created_by_task_id IN (SELECT id FROM platform.agent_task WHERE user_id = $1 AND state IN ('done', 'failed', 'cancelled'));

-- name: offboard_delete_tasks
DELETE FROM platform.agent_task WHERE user_id = $1 AND state IN ('done', 'failed', 'cancelled');

-- name: offboard_delete_conversations
DELETE FROM platform.assistant_conversation c WHERE c.user_id = $1 AND c.kind = 'personal'
   AND NOT EXISTS (SELECT 1 FROM platform.agent_task t WHERE t.conversation_id = c.id);

-- name: offboard_delete_memory
DELETE FROM platform.agent_memory WHERE user_id = $1;

-- name: offboard_delete_profile
DELETE FROM platform.agent_profile WHERE user_id = $1;

-- name: offboard_delete_routines
DELETE FROM platform.agent_routine WHERE user_id = $1;

-- name: offboard_delete_rules
DELETE FROM platform.agent_auto_rule WHERE user_id = $1;

-- name: offboard_delete_grants
DELETE FROM platform.agent_grant_token WHERE user_id = $1;
