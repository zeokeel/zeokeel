-- 个人助理工作区文件（platform.assistant.file.*，workbench 契约）。

-- name: assistant_file_task
-- 指定任务的归属、状态、时间与产物（本人校验在 Go 中进行）。
SELECT user_id, state, created_at, updated_at, artifacts
  FROM platform.agent_task
 WHERE id = $1;

-- name: assistant_file_task_artifacts
-- 本人带产物的任务（工作区不可用时只列产物记录），新的在前。
SELECT id, state, created_at, updated_at, artifacts
  FROM platform.agent_task
 WHERE user_id = $1 AND artifacts @> '[{}]'::jsonb
 ORDER BY created_at DESC, id DESC
 LIMIT $2;

-- name: file_cleanup_insert
-- 登记待删除文件（第 21.11.5 节，ADR-302）；同一路径已登记时保持原行并让它尽快重试。
-- $5～$7：文件指纹（inode、大小、修改时间），重试删除前比对（审计 6.2-4）。
INSERT INTO platform.agent_file_cleanup (id, user_id, path, created_at, next_at, file_ino, file_size, file_mtime)
VALUES ($1, $2, $3, $4, $4, $5, $6, $7)
ON CONFLICT (user_id, path) DO UPDATE SET next_at = EXCLUDED.next_at, attempts = 0,
  file_ino = EXCLUDED.file_ino, file_size = EXCLUDED.file_size, file_mtime = EXCLUDED.file_mtime;

-- name: file_cleanup_delete
DELETE FROM platform.agent_file_cleanup WHERE user_id = $1 AND path = $2;

-- name: file_cleanup_fail
UPDATE platform.agent_file_cleanup
   SET attempts = attempts + 1, last_error = $3, next_at = $4
 WHERE user_id = $1 AND path = $2;

-- name: file_cleanup_paths
-- 仍在重试的待删除路径（列表 / 打包下载隐藏它们）；超过重试上限的不再隐藏（文件实际还在）。
SELECT path FROM platform.agent_file_cleanup WHERE user_id = $1 AND attempts < $2;

-- name: file_cleanup_due
-- 到期且未超过重试次数的待删除行。
SELECT user_id, path, attempts, file_ino, file_size, file_mtime
  FROM platform.agent_file_cleanup
 WHERE next_at <= $1 AND attempts < $2
 ORDER BY next_at
 LIMIT $3;
