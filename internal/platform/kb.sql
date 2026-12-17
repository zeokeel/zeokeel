-- 企业知识库（第 22 章，ADR-355～358）的平台库 SQL。

-- name: kb_role
-- 调用者在某库中的角色：admin（库管理员）/ reader（被授权只读）/ 空串（无权）。平台管理员在 Go 中另行判定。
SELECT CASE
  WHEN EXISTS (SELECT 1 FROM platform.kb_admin a WHERE a.kb_id = $1 AND a.user_id = $2) THEN 'admin'
  WHEN EXISTS (SELECT 1 FROM platform.kb_grant g WHERE g.kb_id = $1 AND (
         g.subject_type = 'all'
      OR (g.subject_type = 'user' AND g.subject_id = $2)
      OR (g.subject_type = 'group' AND g.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $2))
      OR (g.subject_type = 'department' AND g.subject_id IN (
            SELECT c.ancestor_id FROM platform.user_department ud
              JOIN platform.department_closure c ON c.descendant_id = ud.dept_id WHERE ud.user_id = $2)))) THEN 'reader'
  ELSE '' END

-- name: kb_accessible
-- 调用者可读的库（$2 = true 时为平台管理员：全部）及其角色、页数、资料数与最近一次编译状态。
SELECT k.id, k.name, k.description, k.icon, k.created_at, k.updated_at,
  CASE WHEN $2 OR EXISTS (SELECT 1 FROM platform.kb_admin a WHERE a.kb_id = k.id AND a.user_id = $1) THEN 'admin' ELSE 'reader' END AS role,
  (SELECT count(*) FROM platform.kb_page p WHERE p.kb_id = k.id) AS pages,
  (SELECT count(*) FROM platform.kb_source s WHERE s.kb_id = k.id AND s.status <> 'uploading') AS sources,
  coalesce((SELECT c.status FROM platform.kb_compile c WHERE c.kb_id = k.id ORDER BY c.created_at DESC, c.id DESC LIMIT 1), '') AS compile_status
FROM platform.kb k
WHERE $2
   OR EXISTS (SELECT 1 FROM platform.kb_admin a WHERE a.kb_id = k.id AND a.user_id = $1)
   OR EXISTS (SELECT 1 FROM platform.kb_grant g WHERE g.kb_id = k.id AND (
         g.subject_type = 'all'
      OR (g.subject_type = 'user' AND g.subject_id = $1)
      OR (g.subject_type = 'group' AND g.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $1))
      OR (g.subject_type = 'department' AND g.subject_id IN (
            SELECT c.ancestor_id FROM platform.user_department ud
              JOIN platform.department_closure c ON c.descendant_id = ud.dept_id WHERE ud.user_id = $1))))
ORDER BY lower(k.name), k.id

-- name: kb_get
SELECT id, name, description, icon, created_at, updated_at FROM platform.kb WHERE id = $1

-- name: kb_insert
INSERT INTO platform.kb (id, name, description, icon, created_by, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)

-- name: kb_update
UPDATE platform.kb SET name = $2, description = $3, icon = $4, updated_at = $5 WHERE id = $1

-- name: kb_touch
UPDATE platform.kb SET updated_at = $2 WHERE id = $1

-- name: kb_delete
DELETE FROM platform.kb WHERE id = $1 RETURNING name

-- name: kb_admins
SELECT a.user_id, coalesce(u.display_name, u.username, '') FROM platform.kb_admin a
  LEFT JOIN platform.users u ON u.id = a.user_id WHERE a.kb_id = $1 ORDER BY a.created_at, a.user_id

-- name: kb_admins_clear
DELETE FROM platform.kb_admin WHERE kb_id = $1

-- name: kb_admin_insert
INSERT INTO platform.kb_admin (kb_id, user_id, created_at) SELECT $1, u.id, $3 FROM platform.users u WHERE u.id = ANY ($2::uuid[])
ON CONFLICT DO NOTHING

-- name: kb_grants
-- 授权及其显示名（用户 / 用户组 / 部门；已删除的对象显示为空名）。
SELECT g.subject_type, g.subject_id, coalesce(CASE g.subject_type
    WHEN 'user' THEN (SELECT coalesce(u.display_name, u.username) FROM platform.users u WHERE u.id = g.subject_id)
    WHEN 'group' THEN (SELECT gr.name FROM platform.groups gr WHERE gr.id = g.subject_id)
    WHEN 'department' THEN (SELECT d.name FROM platform.department d WHERE d.id = g.subject_id)
  END, '') AS name
FROM platform.kb_grant g WHERE g.kb_id = $1 AND g.subject_type <> 'bot' ORDER BY g.created_at, g.subject_type, g.subject_id

-- name: kb_grants_clear
-- 整体替换员工侧授权：机器人绑定（subject_type = 'bot'）由「企业机器人」管理，不受影响（ADR-393）。
DELETE FROM platform.kb_grant WHERE kb_id = $1 AND subject_type <> 'bot'

-- name: kb_grant_insert
INSERT INTO platform.kb_grant (kb_id, subject_type, subject_id, created_at) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING

-- name: kb_subject_exists
SELECT CASE $1::text
  WHEN 'user' THEN EXISTS (SELECT 1 FROM platform.users WHERE id = $2)
  WHEN 'group' THEN EXISTS (SELECT 1 FROM platform.groups WHERE id = $2)
  WHEN 'department' THEN EXISTS (SELECT 1 FROM platform.department WHERE id = $2)
  ELSE false END

-- name: kb_pages_brief
-- 目录：全部页面的路径、标题、一句话摘要与编辑状态（不含正文）。
SELECT path, title, summary, edited_by_kind, human_edited_at IS NOT NULL, locked, version, updated_at
FROM platform.kb_page WHERE kb_id = $1 ORDER BY path

-- name: kb_page_get
SELECT p.id, p.path, p.title, p.summary, p.content, p.sources, p.locked, p.version, p.edited_by_kind, p.edited_by,
  coalesce(u.display_name, u.username, ''), p.human_edited_at, p.created_at, p.updated_at
FROM platform.kb_page p LEFT JOIN platform.users u ON u.id = p.edited_by
WHERE p.kb_id = $1 AND p.path = $2

-- name: kb_page_lock_row
SELECT id, version, locked, human_edited_at, title, summary, content, sources FROM platform.kb_page WHERE kb_id = $1 AND path = $2 FOR UPDATE

-- name: kb_page_insert
INSERT INTO platform.kb_page (id, kb_id, path, title, summary, content, sources, locked, version, edited_by_kind, edited_by,
  human_edited_at, tokens, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, $9, $10, $11, to_tsvector('simple', $12), $13, $13)

-- name: kb_page_update
UPDATE platform.kb_page SET path = $2, title = $3, summary = $4, content = $5, sources = $6, locked = $7, version = version + 1,
  edited_by_kind = $8, edited_by = $9, human_edited_at = coalesce($10, human_edited_at), tokens = to_tsvector('simple', $11), updated_at = $12
WHERE id = $1 RETURNING version

-- name: kb_page_set_lock
UPDATE platform.kb_page SET locked = $2 WHERE id = $1

-- name: kb_page_version_insert
INSERT INTO platform.kb_page_version (page_id, version, path, title, summary, content, sources, edited_by_kind, edited_by, compile_id, note, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)

-- name: kb_page_delete
DELETE FROM platform.kb_page WHERE kb_id = $1 AND path = $2 RETURNING id, title, locked, human_edited_at IS NOT NULL

-- name: kb_page_versions
SELECT v.version, v.path, v.title, v.edited_by_kind, v.edited_by, coalesce(u.display_name, u.username, ''), v.compile_id, v.note,
  char_length(v.content), v.created_at
FROM platform.kb_page_version v LEFT JOIN platform.users u ON u.id = v.edited_by
WHERE v.page_id = $1 ORDER BY v.version DESC LIMIT $2

-- name: kb_page_version_get
SELECT v.version, v.path, v.title, v.summary, v.content, v.sources, v.edited_by_kind, coalesce(u.display_name, u.username, ''), v.created_at
FROM platform.kb_page_version v LEFT JOIN platform.users u ON u.id = v.edited_by
WHERE v.page_id = $1 AND v.version = $2

-- name: kb_page_search
-- 全文检索（与记忆相同的二字切分 + simple 词典，ADR-358）：$2 为 tsquery（OR），$3 为标题 / 路径子串（转义后的 ILIKE 模式）。
SELECT p.kb_id, k.name, p.path, p.title, p.summary, p.content,
  ts_rank(p.tokens, to_tsquery('simple', $2)) + CASE WHEN p.title ILIKE $3 OR p.path ILIKE $3 THEN 1 ELSE 0 END AS rank
FROM platform.kb_page p JOIN platform.kb k ON k.id = p.kb_id
WHERE p.kb_id = ANY ($1::uuid[])
  AND (($2 <> '' AND p.tokens @@ to_tsquery('simple', $2)) OR p.title ILIKE $3 OR p.path ILIKE $3 OR p.content ILIKE $3)
ORDER BY rank DESC, p.updated_at DESC, p.id
LIMIT $4

-- name: kb_source_titles
SELECT id, title FROM platform.kb_source WHERE kb_id = $1 AND id = ANY ($2::uuid[])

-- name: kb_sources
SELECT s.id, s.title, s.kind, s.file_name, s.mime, s.bytes, char_length(s.text), s.status, s.error, s.imported_by,
  coalesce(u.display_name, u.username, ''), s.imported_at, s.compiled_at
FROM platform.kb_source s LEFT JOIN platform.users u ON u.id = s.imported_by
WHERE s.kb_id = $1 AND s.status <> 'uploading' ORDER BY s.imported_at DESC, s.id DESC LIMIT $2

-- name: kb_source_get
SELECT s.id, s.kb_id, s.title, s.kind, s.file_name, s.mime, s.bytes, s.text, s.status, s.error, s.imported_by,
  coalesce(u.display_name, u.username, ''), s.imported_at, s.compiled_at
FROM platform.kb_source s LEFT JOIN platform.users u ON u.id = s.imported_by WHERE s.id = $1

-- name: kb_source_insert
INSERT INTO platform.kb_source (id, kb_id, title, kind, file_name, mime, bytes, text, status, error, imported_by, imported_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)

-- name: kb_source_blob_insert
INSERT INTO platform.kb_source_blob (source_id, content) VALUES ($1, $2)

-- name: kb_source_blob_append
UPDATE platform.kb_source_blob SET content = content || $2 WHERE source_id = $1 RETURNING octet_length(content)

-- name: kb_source_blob_get
SELECT content FROM platform.kb_source_blob WHERE source_id = $1

-- name: kb_source_uploading
SELECT kb_id, file_name, mime, imported_by FROM platform.kb_source WHERE id = $1 AND status = 'uploading' FOR UPDATE

-- name: kb_source_finish
UPDATE platform.kb_source SET status = $2, error = $3, text = $4, bytes = $5 WHERE id = $1

-- name: kb_source_delete
DELETE FROM platform.kb_source WHERE id = $1 RETURNING kb_id, title

-- name: kb_source_stale_uploads
-- 超过 1 小时仍未完成的分片上传（清理）。
DELETE FROM platform.kb_source WHERE status = 'uploading' AND imported_at < $1

-- name: kb_compile_insert
INSERT INTO platform.kb_compile (id, kb_id, mode, status, requested_by, job_id, created_at) VALUES ($1, $2, $3, 'queued', $4, $5, $6)

-- name: kb_compile_queued
-- 同一库已排队（尚未开始）的编译：新导入合并到它，不重复排队。
SELECT id, mode FROM platform.kb_compile WHERE kb_id = $1 AND status = 'queued' ORDER BY created_at LIMIT 1 FOR UPDATE

-- name: kb_compile_set_mode
UPDATE platform.kb_compile SET mode = $2 WHERE id = $1

-- name: kb_compile_list
SELECT c.id, c.kb_id, c.mode, c.status, c.requested_by, coalesce(u.display_name, u.username, ''), c.source_ids, c.summary, c.error,
  c.changes, c.log, c.model_calls, c.input_tokens, c.output_tokens, c.created_at, c.started_at, c.finished_at
FROM platform.kb_compile c LEFT JOIN platform.users u ON u.id = c.requested_by
WHERE c.kb_id = $1 ORDER BY c.created_at DESC, c.id DESC LIMIT $2

-- name: kb_compile_get
SELECT c.id, c.kb_id, c.mode, c.status, c.requested_by, coalesce(u.display_name, u.username, ''), c.source_ids, c.summary, c.error,
  c.changes, c.log, c.model_calls, c.input_tokens, c.output_tokens, c.created_at, c.started_at, c.finished_at
FROM platform.kb_compile c LEFT JOIN platform.users u ON u.id = c.requested_by
WHERE c.id = $1

-- name: kb_compile_claim
-- 开始执行：同一库已有进行中的编译时不开始（返回无行，任务稍后再试）。
UPDATE platform.kb_compile c SET status = 'running', started_at = $2
WHERE c.id = $1 AND c.status IN ('queued','running')
  AND NOT EXISTS (SELECT 1 FROM platform.kb_compile o WHERE o.kb_id = c.kb_id AND o.id <> c.id AND o.status = 'running' AND o.started_at > $3)
RETURNING c.kb_id, c.mode, c.requested_by

-- name: kb_compile_take_sources
-- 认领本次要整理的资料：增量为全部待编译资料；重建为全部可用资料（待编译与已编译）。
UPDATE platform.kb_source SET compile_id = $2
WHERE kb_id = $1 AND (status = 'pending' OR ($3 AND status = 'compiled'))
RETURNING id

-- name: kb_compile_set_sources
UPDATE platform.kb_compile SET source_ids = $2 WHERE id = $1

-- name: kb_compile_progress
UPDATE platform.kb_compile SET changes = $2, log = $3, model_calls = $4, input_tokens = $5, output_tokens = $6 WHERE id = $1

-- name: kb_compile_finish
UPDATE platform.kb_compile SET status = $2, summary = $3, error = $4, finished_at = $5 WHERE id = $1

-- name: kb_compile_sources_done
UPDATE platform.kb_source SET status = 'compiled', compiled_at = $2 WHERE id = ANY ($1::uuid[]) AND status IN ('pending','compiled')

-- name: kb_source_brief
SELECT id, title, char_length(text), status FROM platform.kb_source WHERE id = ANY ($1::uuid[]) ORDER BY imported_at, id

-- name: kb_source_text
SELECT title, text FROM platform.kb_source WHERE id = $1 AND kb_id = $2

-- ---- 按机器人主体判定（第 23 章 6.2，ADR-393）----

-- name: kb_bot_role
-- 机器人能否查阅某库：只看 subject_type = 'bot' 的授权（不看员工、部门、全员授权）。
SELECT EXISTS (SELECT 1 FROM platform.kb_grant g WHERE g.kb_id = $1 AND g.subject_type = 'bot' AND g.subject_id = $2)

-- name: kb_bot_accessible
-- 机器人可查阅的库（与 kb_accessible 同一顺序）：ID、名称、简介、页数。
SELECT k.id, k.name, k.description, (SELECT count(*) FROM platform.kb_page p WHERE p.kb_id = k.id) AS pages
FROM platform.kb k JOIN platform.kb_grant g ON g.kb_id = k.id AND g.subject_type = 'bot' AND g.subject_id = $1
ORDER BY lower(k.name), k.id

-- name: kb_bot_grants_clear
DELETE FROM platform.kb_grant WHERE subject_type = 'bot' AND subject_id = $1

-- name: kb_bot_grant_insert
-- 库不存在时不插入（调用方按影响行数报错）。
INSERT INTO platform.kb_grant (kb_id, subject_type, subject_id, created_at)
SELECT k.id, 'bot', $2, $3 FROM platform.kb k WHERE k.id = $1
ON CONFLICT DO NOTHING

-- name: kb_bots
-- 绑定了某库的机器人（知识库管理员在「设置与授权」里看到）。
SELECT b.id, b.name, b.enabled, b.audience FROM platform.kb_grant g JOIN platform.bot b ON b.id = g.subject_id
WHERE g.kb_id = $1 AND g.subject_type = 'bot' ORDER BY lower(b.name), b.id
