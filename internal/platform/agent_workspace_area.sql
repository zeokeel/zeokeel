-- 工作区整理（第 21.11.9 节，ADR-359～362）：文件来源角色与一次性升级整理。

-- name: origin_upsert
-- $1 user, $2 path, $3 role, $4 task, $5 conversation, $6 presented, $7 mod_nano, $8 bytes, $9 now
INSERT INTO platform.agent_file_origin (user_id, path, role, task_id, conversation_id, presented, legacy, mod_nano, bytes, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, false, $7, $8, $9)
ON CONFLICT (user_id, path) DO UPDATE
   SET role = EXCLUDED.role, task_id = EXCLUDED.task_id, conversation_id = EXCLUDED.conversation_id,
       presented = EXCLUDED.presented, legacy = false, mod_nano = EXCLUDED.mod_nano, bytes = EXCLUDED.bytes,
       updated_at = EXCLUDED.updated_at;

-- name: origin_insert_legacy
-- 升级整理：只给还没有来源记录的路径补登（不覆盖新版登记）。
INSERT INTO platform.agent_file_origin (user_id, path, role, task_id, conversation_id, presented, legacy, mod_nano, bytes, updated_at)
VALUES ($1, $2, $3, $4, $5, false, true, $6, $7, $8)
ON CONFLICT (user_id, path) DO NOTHING;

-- name: origin_for_user
SELECT path, role, presented, legacy, mod_nano, bytes
  FROM platform.agent_file_origin
 WHERE user_id = $1;

-- name: origin_presented_for_task
SELECT path FROM platform.agent_file_origin WHERE task_id = $1 AND presented ORDER BY updated_at;

-- name: scratch_last_active
-- 草稿区目录名对应的对话（或无对话任务）的最后活动时间：对话更新时间与其任务的最近更新时间取较晚者。
SELECT c.id, greatest(c.updated_at, coalesce(max(t.updated_at), c.updated_at))
  FROM platform.assistant_conversation c
  LEFT JOIN platform.agent_task t ON t.conversation_id = c.id
 WHERE c.user_id = $1 AND c.id = ANY($2::uuid[])
 GROUP BY c.id, c.updated_at
UNION ALL
SELECT t.id, t.updated_at
  FROM platform.agent_task t
 WHERE t.user_id = $1 AND t.id = ANY($2::uuid[]);

-- name: state_migrated
SELECT EXISTS (SELECT 1 FROM platform.agent_workspace_state WHERE user_id = $1);

-- name: state_mark
INSERT INTO platform.agent_workspace_state (user_id, migrated_at) VALUES ($1, $2)
ON CONFLICT (user_id) DO NOTHING;

-- name: legacy_tasks
-- 升级整理：本人有产物记录的任务（最近的在前，有上限）。
SELECT id, conversation_id, created_at, artifacts
  FROM platform.agent_task
 WHERE user_id = $1 AND artifacts IS NOT NULL AND jsonb_typeof(artifacts) = 'array' AND jsonb_array_length(artifacts) > 0
 ORDER BY created_at DESC
 LIMIT $2;

-- name: set_task_artifacts
UPDATE platform.agent_task SET artifacts = $2::jsonb WHERE id = $1;

-- name: user_exists
SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1);
