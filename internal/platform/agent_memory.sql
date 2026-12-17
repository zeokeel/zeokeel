-- 助理记忆（platform.agent.memory.*、运行时工具 memory_*，第 21.14.2 节，ADR-257～259）。
-- 所有语句都带 user_id 条件：记忆只属于本人，不跨用户。

-- name: agent_memory_counts
SELECT count(*) FILTER (WHERE kind <> 'daily'), count(*) FILTER (WHERE kind = 'daily')
  FROM platform.agent_memory
 WHERE user_id = $1;

-- name: agent_memory_list
-- $2 = 类别集合；按日期（日志）/ 更新时间倒序。
SELECT id, kind, day, content, source, source_detail, created_at, updated_at, count(*) OVER ()
  FROM platform.agent_memory
 WHERE user_id = $1 AND kind = ANY($2::text[])
 ORDER BY day DESC NULLS LAST, updated_at DESC, id DESC
 LIMIT $3 OFFSET $4;

-- name: agent_memory_search
-- $2 = to_tsquery 串（可为空串）；$3 = ILIKE 模式（员工页面的子串匹配，运行时传 NULL）；相关度降序。
SELECT id, kind, day, content, source, source_detail, created_at, updated_at, count(*) OVER ()
  FROM platform.agent_memory m
 WHERE m.user_id = $1 AND m.kind = ANY($4::text[])
   AND (($2 <> '' AND m.tokens @@ to_tsquery('simple', $2)) OR ($3::text IS NOT NULL AND m.content ILIKE $3))
 ORDER BY CASE WHEN $2 <> '' THEN ts_rank(m.tokens, to_tsquery('simple', $2)) ELSE 0 END DESC, m.updated_at DESC, m.id DESC
 LIMIT $5 OFFSET $6;

-- name: agent_memory_get
SELECT id, kind, day, content, source, source_detail, created_at, updated_at
  FROM platform.agent_memory
 WHERE id = $1 AND user_id = $2;

-- name: agent_memory_find_same
SELECT id, kind, day, content, source, source_detail, created_at, updated_at
  FROM platform.agent_memory
 WHERE user_id = $1 AND kind <> 'daily' AND content = $2
 LIMIT 1;

-- name: agent_memory_insert
INSERT INTO platform.agent_memory (id, user_id, kind, day, content, source, source_detail, task_id, tokens, created_at, updated_at)
VALUES ($1, $2, $3, NULL, $4, $5, $6, $7, to_tsvector('simple', $8), $9, $9);

-- name: agent_memory_update
-- 员工编辑：来源改为 user（员工已确认内容）。
UPDATE platform.agent_memory
   SET content = $3, kind = $4, source = 'user', source_detail = '', tokens = to_tsvector('simple', $5), updated_at = $6
 WHERE id = $1 AND user_id = $2;

-- name: agent_memory_delete
DELETE FROM platform.agent_memory
 WHERE id = $1 AND user_id = $2
RETURNING kind, char_length(content);

-- name: agent_memory_clear
DELETE FROM platform.agent_memory
 WHERE user_id = $1 AND kind = ANY($2::text[]);

-- name: agent_memory_daily_append
-- 每日工作日志：当天第一行建条目，之后追加一行；超过 4000 字后当天不再追加（WHERE 不满足时不更新）。
INSERT INTO platform.agent_memory AS m (id, user_id, kind, day, content, source, source_detail, task_id, tokens, created_at, updated_at)
VALUES ($1, $2, 'daily', $3, $4, $5, $6, NULL, to_tsvector('simple', $7), $8, $8)
ON CONFLICT (user_id, day) WHERE kind = 'daily' DO UPDATE SET
       content       = m.content || E'\n' || EXCLUDED.content,
       source        = CASE WHEN EXCLUDED.source = 'external' THEN 'external' ELSE m.source END,
       source_detail = CASE WHEN EXCLUDED.source = 'external' AND m.source <> 'external' THEN EXCLUDED.source_detail ELSE m.source_detail END,
       tokens        = m.tokens || EXCLUDED.tokens,
       updated_at    = EXCLUDED.updated_at
 WHERE char_length(m.content) + char_length(EXCLUDED.content) + 1 <= 4000;

-- name: agent_memory_kind_counts
-- 【记忆】小节的按类别条数（ADR-343）。
SELECT count(*) FILTER (WHERE kind = 'fact'), count(*) FILTER (WHERE kind = 'preference'), count(*) FILTER (WHERE kind = 'daily')
  FROM platform.agent_memory
 WHERE user_id = $1;

-- name: agent_memory_recent_preferences
-- 【记忆】小节要点的补充：最近更新的偏好（不含外部来源）。
SELECT id, kind, day, content, source, source_detail, created_at, updated_at
  FROM platform.agent_memory
 WHERE user_id = $1 AND kind = 'preference' AND source <> 'external'
 ORDER BY updated_at DESC, id DESC
 LIMIT $2;

-- name: agent_memory_replace
-- memory_save 的 replaces / 自动合并（ADR-344）：原地更新内容、类别与来源，返回旧内容。
UPDATE platform.agent_memory m
   SET content = $3, kind = $4, source = $5, source_detail = $6, task_id = $7, tokens = to_tsvector('simple', $8), updated_at = $9
  FROM (SELECT id, content FROM platform.agent_memory WHERE id = $1 AND user_id = $2 AND kind <> 'daily' FOR UPDATE) old
 WHERE m.id = old.id
RETURNING old.content, m.created_at;
