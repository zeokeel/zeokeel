-- 统一待办（第 4.5.5 节、第 10.13 节，ADR-092）。

-- name: todo_upsert_approval
-- 审批 / 抄送待办：按 (source, app_key, env, ref_id, user_id) upsert；内容没有变化时不更新（updated_at 保持）。
INSERT INTO platform.todo AS t (id, user_id, source, app_key, env, ref_id, title, summary, link, delegated_from, status, due_at, created_at, updated_at, done_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9, $10, $11, $12, $13, $14, CASE WHEN $11 = 'open' THEN NULL ELSE $14::timestamptz END)
ON CONFLICT (source, (coalesce(app_key, system)), env, ref_id, user_id) DO UPDATE
   SET title = EXCLUDED.title, summary = EXCLUDED.summary, link = coalesce(EXCLUDED.link, t.link),
       delegated_from = EXCLUDED.delegated_from, status = EXCLUDED.status, due_at = EXCLUDED.due_at,
       updated_at = EXCLUDED.updated_at,
       done_at = CASE WHEN EXCLUDED.status = 'open' THEN NULL ELSE coalesce(t.done_at, EXCLUDED.updated_at) END
 WHERE t.status IS DISTINCT FROM EXCLUDED.status OR t.due_at IS DISTINCT FROM EXCLUDED.due_at
    OR t.delegated_from IS DISTINCT FROM EXCLUDED.delegated_from
    OR t.title IS DISTINCT FROM EXCLUDED.title OR t.summary IS DISTINCT FROM EXCLUDED.summary;

-- name: todo_close_ref
-- 对账：任务已不存在时关闭其审批或抄送待办。
UPDATE platform.todo SET status = $5, updated_at = $6, done_at = $6
 WHERE app_key = $1 AND env = $2 AND ref_id = $3 AND user_id = $4 AND source IN ('approval', 'cc') AND status = 'open';

-- name: todo_open_approval
-- 对账：应用某环境中仍为 open 的审批与抄送待办。
SELECT ref_id, user_id FROM platform.todo
 WHERE app_key = $1 AND env = $2 AND status = 'open' AND source IN ('approval', 'cc');

-- name: todo_upsert_external
INSERT INTO platform.todo AS t (id, user_id, source, system, env, ref_id, title, summary, url, status, due_at, created_at, updated_at, done_at)
VALUES ($1, $2, 'external', $3, 'prod', $4, $5, NULLIF($6, ''), $7, $8, $9, $10, $10, CASE WHEN $8 = 'open' THEN NULL ELSE $10::timestamptz END)
ON CONFLICT (source, (coalesce(app_key, system)), env, ref_id, user_id) DO UPDATE
   SET title = EXCLUDED.title, summary = EXCLUDED.summary, url = EXCLUDED.url, status = EXCLUDED.status, due_at = EXCLUDED.due_at,
       updated_at = EXCLUDED.updated_at,
       done_at = CASE WHEN EXCLUDED.status = 'open' THEN NULL ELSE coalesce(t.done_at, EXCLUDED.updated_at) END;

-- name: todo_resolve_users
-- 外部推送的 user 可以是用户 ID 或用户名（只认在职用户）。
SELECT x.ref, u.id FROM unnest($1::text[]) AS x(ref)
  JOIN platform.users u ON (u.username = x.ref OR u.id = CASE WHEN pg_input_is_valid(x.ref, 'uuid') THEN x.ref::uuid END) AND u.status = 'active';

-- name: todo_list
-- 本人的待办，新的在前；$2 为 '' 表示全部状态。停用或删除的应用的待办不列出。
SELECT t.id, t.source, t.app_key, a.name, t.env, t.system, t.ref_id, t.title, t.summary, t.link, t.url, t.status, t.due_at,
       t.delegated_from, t.created_at, t.updated_at, t.done_at
  FROM platform.todo t LEFT JOIN platform.app a ON a.key = t.app_key
 WHERE t.user_id = $1 AND ($2 = '' OR t.status = $2) AND ($3 = '' OR t.source = $3) AND ($4 = '' OR t.app_key = $4 OR t.system = $4)
   AND (t.app_key IS NULL OR a.status = 'active')
   AND (t.created_at, t.id) < ($5, $6)
 ORDER BY t.created_at DESC, t.id DESC LIMIT $7;

-- name: todo_count
SELECT t.source, coalesce(t.app_key, ''), count(*)
  FROM platform.todo t LEFT JOIN platform.app a ON a.key = t.app_key
 WHERE t.user_id = $1 AND t.status = 'open' AND (t.app_key IS NULL OR a.status = 'active')
 GROUP BY 1, 2;

-- name: todo_get_own
SELECT source, status FROM platform.todo WHERE id = $1 AND user_id = $2 FOR UPDATE;

-- name: todo_dismiss
-- 带上分区键 user_id，只访问一个分区（ADR-539）。
UPDATE platform.todo SET status = 'done', updated_at = $2, done_at = $2 WHERE id = $1 AND user_id = $3;
