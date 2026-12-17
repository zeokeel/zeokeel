-- 个人 MCP 连接（第 10.14.10 节，ADR-339～342；迁移 0043）。所有员工查询都以 owner_id 过滤。

-- name: personal_cols
-- （列清单，供拼接；不单独执行）
id, title, url, transport, coalesce(headers_cipher, ''), auth_set, header_names, enabled, slug, tools, tools_at, last_error, created_at, updated_at,
auth_kind, (auth_kind = 'oauth' AND (oauth_expired OR (oauth_refresh IS NULL AND oauth_expires_at IS NOT NULL AND oauth_expires_at < now()))),
coalesce(stdio::text, ''), coalesce(stdio_env, ''), stdio_env_names, coalesce(install_state, ''), installed_at, last_started_at, last_exit_at, coalesce(last_exit, '')

-- name: personal_list
SELECT {{cols}}, NOT EXISTS (SELECT 1 FROM platform.fed_personal_session_off o WHERE o.server_id = s.id AND o.conversation_id = $2)
FROM platform.fed_personal_server s WHERE owner_id = $1 ORDER BY created_at, id;

-- name: personal_get
SELECT {{cols}}, true FROM platform.fed_personal_server s WHERE id = $1 AND owner_id = $2;

-- name: personal_get_for_update
SELECT {{cols}}, true FROM platform.fed_personal_server s WHERE id = $1 AND owner_id = $2 FOR UPDATE;

-- name: personal_count
SELECT count(*) FROM platform.fed_personal_server WHERE owner_id = $1;

-- name: personal_slugs
SELECT slug FROM platform.fed_personal_server WHERE owner_id = $1;

-- name: personal_insert
INSERT INTO platform.fed_personal_server
  (id, owner_id, slug, title, url, transport, headers_cipher, auth_set, header_names, enabled, tools, tools_at, last_error, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8, $9, true, $10, $11, $12, $13, $13);

-- name: personal_update
UPDATE platform.fed_personal_server
SET title = $3, url = $4, transport = $5, headers_cipher = NULLIF($6, ''), auth_set = $7, header_names = $8, enabled = $9,
    tools = $10, tools_at = $11, last_error = $12, updated_at = $13
WHERE id = $1 AND owner_id = $2;

-- name: personal_delete
DELETE FROM platform.fed_personal_server WHERE id = $1 AND owner_id = $2;

-- name: personal_session_off
INSERT INTO platform.fed_personal_session_off (server_id, conversation_id, created_at) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: personal_session_on
DELETE FROM platform.fed_personal_session_off WHERE server_id = $1 AND conversation_id = $2;

-- name: personal_runtime
-- 运行时：本人启用、本会话未关闭的连接（管理员开关另行判断）。
SELECT {{cols}}, true FROM platform.fed_personal_server s
WHERE owner_id = $1 AND enabled
  AND NOT EXISTS (SELECT 1 FROM platform.fed_personal_session_off o WHERE o.server_id = s.id AND o.conversation_id = $2)
ORDER BY created_at, id;

-- name: personal_stats
SELECT count(*), count(DISTINCT owner_id), count(*) FILTER (WHERE enabled) FROM platform.fed_personal_server;

-- ---- 命令型（stdio）连接（第 23.5.8 节，ADR-413～416；迁移 0058）----

-- name: personal_stdio_insert
INSERT INTO platform.fed_personal_server
  (id, owner_id, slug, title, url, transport, auth_set, header_names, enabled, tools, stdio, stdio_env, stdio_env_names, install_state,
   created_at, updated_at)
VALUES ($1, $2, $3, $4, '', 'stdio', false, '{}', true, '[]', $5, NULLIF($6, ''), $7, 'installing', $8, $8);

-- name: personal_stdio_set
UPDATE platform.fed_personal_server
SET title = $3, stdio = $4, stdio_env = NULLIF($5, ''), stdio_env_names = $6, updated_at = $7
WHERE id = $1 AND owner_id = $2 AND transport = 'stdio';

-- name: personal_stdio_installing
UPDATE platform.fed_personal_server SET install_state = 'installing', last_error = NULL, updated_at = $3
WHERE id = $1 AND owner_id = $2 AND transport = 'stdio';

-- name: personal_stdio_installed
-- 安装结束：ready 时更新工具快照与安装时间；failed 时保留旧工具。
UPDATE platform.fed_personal_server
SET install_state = $3, install_log = $4,
    installed_at = CASE WHEN $3 = 'ready' THEN $7 ELSE installed_at END,
    tools = CASE WHEN $3 = 'ready' THEN $5 ELSE tools END,
    tools_at = CASE WHEN $3 = 'ready' THEN $7 ELSE tools_at END,
    last_error = $6, updated_at = $7
WHERE id = $1 AND owner_id = $2 AND transport = 'stdio';

-- name: personal_stdio_started
UPDATE platform.fed_personal_server SET last_started_at = $2 WHERE id = $1 AND transport = 'stdio';

-- name: personal_stdio_exit
UPDATE platform.fed_personal_server SET last_exit_at = $2, last_exit = $3, run_log = $4 WHERE id = $1 AND transport = 'stdio';

-- name: personal_stdio_logs
SELECT coalesce(install_log, ''), coalesce(run_log, '') FROM platform.fed_personal_server
WHERE id = $1 AND owner_id = $2 AND transport = 'stdio';
