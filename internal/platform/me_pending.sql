-- 待我处理（platform.me.pending、platform.confirmation.list，ADR-246）。

-- name: confirmation_list
-- 本人待决定且未过期的人工确认，新的在前；Agent 发起的附带任务与会话。
SELECT c.id, c.capability_id, c.client_id, c.channel, c.risk, c.preview #>> '{}', c.created_at, c.expires_at, t.id, t.conversation_id
  FROM platform.pending_confirmation c
  LEFT JOIN platform.agent_task t ON c.channel = 'agent'
   AND t.id = CASE WHEN c.client_id LIKE 'agent:%' AND pg_input_is_valid(substr(c.client_id, 7), 'uuid') THEN substr(c.client_id, 7)::uuid END
 WHERE c.user_id = $1 AND c.status = 'pending' AND c.expires_at > $2
 ORDER BY c.created_at DESC, c.id DESC
 LIMIT $3;

-- name: assistant_waiting
-- 本人会话中最新的任务处于等待（追问、命令审批、等确认）或 $2 之后被暂停；被同会话新任务取代的不算。
SELECT t.id, t.conversation_id, c.title, t.state, t.goal, t.waiting_for, t.updated_at
  FROM platform.agent_task t
  JOIN platform.assistant_conversation c ON c.id = t.conversation_id
 WHERE t.user_id = $1 AND t.parent_task_id IS NULL
   AND (t.state IN ('waiting_user', 'waiting_approval') OR (t.state = 'blocked' AND t.updated_at > $2))
   AND NOT EXISTS (SELECT 1 FROM platform.agent_task n
                    WHERE n.conversation_id = t.conversation_id AND n.parent_task_id IS NULL
                      AND (n.created_at, n.id) > (t.created_at, t.id))
 ORDER BY t.updated_at DESC, t.id DESC
 LIMIT 50;
