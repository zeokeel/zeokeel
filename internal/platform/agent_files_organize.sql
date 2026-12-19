-- 工作区整理：重命名 / 移动后让历史版本与来源记录跟随新路径（第 21.11.1 节，ADR-477）。
-- $2 为原路径、$3 为新路径；文件夹时其下所有路径按前缀替换。

-- name: organize_version_move
UPDATE platform.agent_file_version
   SET path = $3 || substr(path, length($2) + 1)
 WHERE user_id = $1 AND (path = $2 OR left(path, length($2) + 1) = $2 || '/');

-- name: organize_origin_clear_target
-- 目标位置上残留的来源记录（文件早已不在）先删掉，避免主键冲突。
DELETE FROM platform.agent_file_origin
 WHERE user_id = $1 AND (path = $2 OR left(path, length($2) + 1) = $2 || '/');

-- name: organize_origin_move
UPDATE platform.agent_file_origin
   SET path = $3 || substr(path, length($2) + 1), updated_at = $4
 WHERE user_id = $1 AND (path = $2 OR left(path, length($2) + 1) = $2 || '/');

-- name: organize_cleanup_pending
-- 原路径（或文件夹下）是否有仍在重试的待删除文件。
SELECT EXISTS (
  SELECT 1 FROM platform.agent_file_cleanup
   WHERE user_id = $1 AND attempts < $3 AND (path = $2 OR left(path, length($2) + 1) = $2 || '/'));

-- name: organize_artifacts_move
-- 任务产物里的工作区路径跟随新路径（ADR-481）：workspace_path / workspacePath 按整路径或文件夹前缀替换；
-- 产物名称等于原文件名时改为新文件名。只改本人的任务，保持数组顺序。
UPDATE platform.agent_task t
   SET artifacts = (
     SELECT jsonb_agg(
              CASE WHEN m.k IS NULL THEN a.e
                   ELSE (CASE WHEN a.e->>'name' = regexp_replace(a.e->>m.k, '^.*/', '')
                              THEN jsonb_set(a.e, '{name}', to_jsonb(regexp_replace(m.np, '^.*/', '')))
                              ELSE a.e END)
                        || jsonb_build_object(m.k, m.np)
              END ORDER BY a.ord)
       FROM jsonb_array_elements(t.artifacts) WITH ORDINALITY AS a(e, ord)
       LEFT JOIN LATERAL (
         SELECT k.k, $3 || substr(a.e->>k.k, length($2) + 1) AS np
           FROM (VALUES ('workspace_path'), ('workspacePath')) AS k(k)
          WHERE jsonb_typeof(a.e) = 'object'
            AND (a.e->>k.k = $2 OR left(a.e->>k.k, length($2) + 1) = $2 || '/')
          LIMIT 1) m ON true)
 WHERE t.user_id = $1 AND jsonb_typeof(t.artifacts) = 'array'
   AND EXISTS (SELECT 1 FROM jsonb_array_elements(t.artifacts) e
                WHERE jsonb_typeof(e) = 'object'
                  AND (e->>'workspace_path' = $2 OR left(e->>'workspace_path', length($2) + 1) = $2 || '/'
                    OR e->>'workspacePath' = $2 OR left(e->>'workspacePath', length($2) + 1) = $2 || '/'));
