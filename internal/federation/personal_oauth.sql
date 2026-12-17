-- 自定义连接（个人 MCP）的登录授权（第 23.5.6.1 节，ADR-377～380；迁移 0050）。所有查询都以 owner_id 过滤。

-- name: flow_cleanup
-- 清理过期一天以上的授权流程（创建新流程时顺手执行）。
DELETE FROM platform.fed_personal_oauth_flow WHERE expires_at < $1;

-- name: flow_insert
INSERT INTO platform.fed_personal_oauth_flow
  (id, owner_id, server_id, state_hash, code_verifier, draft, draft_cipher, status, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), 'waiting', $8, $9);

-- name: flow_take
-- 回调：按 state 哈希锁定本人、仍在等待、未过期的流程。
SELECT id, server_id, code_verifier, draft, coalesce(draft_cipher, '')
FROM platform.fed_personal_oauth_flow
WHERE state_hash = $1 AND owner_id = $2 AND status = 'waiting' AND expires_at > $3
FOR UPDATE;

-- name: flow_done
UPDATE platform.fed_personal_oauth_flow
SET status = 'done', result_server_id = $2, error = NULL, code_verifier = '', draft_cipher = NULL
WHERE id = $1;

-- name: flow_failed
UPDATE platform.fed_personal_oauth_flow
SET status = 'failed', error = $2, code_verifier = '', draft_cipher = NULL
WHERE id = $1;

-- name: flow_get
SELECT status, result_server_id, error, expires_at FROM platform.fed_personal_oauth_flow WHERE id = $1 AND owner_id = $2;

-- name: flow_cancel
-- 取消：让流程立即过期并清除密文（不创建任何连接）。
UPDATE platform.fed_personal_oauth_flow
SET expires_at = $3, code_verifier = '', draft_cipher = NULL
WHERE id = $1 AND owner_id = $2 AND status = 'waiting';

-- name: oauth_insert
INSERT INTO platform.fed_personal_server
  (id, owner_id, slug, title, url, transport, headers_cipher, auth_set, header_names, enabled, tools, tools_at, last_error,
   created_at, updated_at, auth_kind, oauth_config, oauth_client_secret, oauth_access, oauth_refresh, oauth_expires_at, oauth_expired)
VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), false, $8, true, $9, $10, $11, $12, $12, 'oauth', $13, NULLIF($14, ''), $15, NULLIF($16, ''), $17, false);

-- name: oauth_reauthorized
-- 重新授权完成：更新令牌、清除过期标记；工具读取成功时同时更新工具快照。
UPDATE platform.fed_personal_server
SET oauth_access = $3, oauth_refresh = NULLIF($4, ''), oauth_expires_at = $5, oauth_expired = false,
    tools = coalesce($6, tools), tools_at = CASE WHEN $6::jsonb IS NULL THEN tools_at ELSE $7 END, last_error = $8, updated_at = $7
WHERE id = $1 AND owner_id = $2 AND auth_kind = 'oauth';

-- name: oauth_get_for_update
SELECT coalesce(oauth_config, '{}'::jsonb), coalesce(oauth_client_secret, ''), coalesce(oauth_access, ''), coalesce(oauth_refresh, ''),
       oauth_expires_at, oauth_expired
FROM platform.fed_personal_server WHERE id = $1 AND owner_id = $2 AND auth_kind = 'oauth' FOR UPDATE;

-- name: oauth_get
SELECT coalesce(oauth_config, '{}'::jsonb), coalesce(oauth_client_secret, '')
FROM platform.fed_personal_server WHERE id = $1 AND owner_id = $2 AND auth_kind = 'oauth';

-- name: oauth_save_tokens
UPDATE platform.fed_personal_server
SET oauth_access = $3, oauth_refresh = NULLIF($4, ''), oauth_expires_at = $5, oauth_expired = false, updated_at = $6
WHERE id = $1 AND owner_id = $2;

-- name: oauth_mark_expired
UPDATE platform.fed_personal_server
SET oauth_expired = true, oauth_access = NULL, updated_at = $3
WHERE id = $1 AND owner_id = $2 AND auth_kind = 'oauth';
