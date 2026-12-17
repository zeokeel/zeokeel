-- 工作区报告类文件的历史版本（第 21.11.8 节，ADR-349）。

-- name: version_latest_sha
-- 该文件最近一个版本的内容摘要（没有时无行）。
SELECT sha256 FROM platform.agent_file_version
 WHERE user_id = $1 AND path = $2
 ORDER BY created_at DESC, id DESC
 LIMIT 1;

-- name: version_insert
INSERT INTO platform.agent_file_version (id, user_id, path, sha256, bytes, source, task_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: version_prune
-- 只保留每个文件最近的 $3 个版本，返回被删除的版本 ID（由调用方删除内容）。
DELETE FROM platform.agent_file_version
 WHERE id IN (
   SELECT id FROM platform.agent_file_version
    WHERE user_id = $1 AND path = $2
    ORDER BY created_at DESC, id DESC
   OFFSET $3)
RETURNING id;

-- name: version_list
SELECT id, path, sha256, bytes, source, task_id, created_at
  FROM platform.agent_file_version
 WHERE user_id = $1 AND path = $2
 ORDER BY created_at DESC, id DESC
 LIMIT $3;

-- name: version_get
SELECT id, path, sha256, bytes, source, task_id, created_at
  FROM platform.agent_file_version
 WHERE id = $1 AND user_id = $2;

-- name: version_delete
DELETE FROM platform.agent_file_version WHERE id = $1 AND user_id = $2;

-- name: version_paths_before
-- 这些路径里，说明文件早先已存在的（任务中被删掉重写时标"修改"而不是"新建"，ADR-372、ADR-376）：
--   - 在 $3（任务开始）之前就已有版本；
--   - 或者本任务（$4）覆盖前一刻才保存的旧内容：task_id = 本任务、不是助理自己写入的版本，且内容摘要与当前文件（$5，与 $2 一一对应）不同。
SELECT DISTINCT v.path
  FROM platform.agent_file_version v
  JOIN unnest($2::text[], $5::text[]) AS cur(path, sha256) ON cur.path = v.path
 WHERE v.user_id = $1
   AND (v.created_at < $3
        OR (v.task_id = $4 AND v.source <> 'ai_write' AND v.sha256 <> cur.sha256));
