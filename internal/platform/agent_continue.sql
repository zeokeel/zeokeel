-- 继续被停止的任务（ADR-372，fix5 N8）：取同一对话里本任务之前的最近一个任务，以及它的步骤 / 交付事件。

-- name: continue_prev_task
SELECT id, state, created_at, updated_at
  FROM platform.agent_task
 WHERE conversation_id = $1 AND id <> $2 AND created_at <= $3 AND parent_task_id IS NULL
 ORDER BY created_at DESC, id DESC
 LIMIT 1;

-- name: continue_task_events
SELECT type, payload
  FROM platform.agent_task_event
 WHERE task_id = $1 AND type IN ('tool_started', 'tool_result', 'files_presented')
 ORDER BY seq
 LIMIT 1000;
