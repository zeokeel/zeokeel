-- 企业应用与连接器框架（第 23.5.1.1、23.6.1.1 节，ADR-381～385）的平台库 SQL。

-- name: pkg_clear_current
UPDATE platform.connector_package SET current = false WHERE current

-- name: pkg_upsert
INSERT INTO platform.connector_package (name, version, sha256, license, manifest, current, imported_at, synced_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (name, version) DO UPDATE SET sha256 = EXCLUDED.sha256, license = EXCLUDED.license, manifest = EXCLUDED.manifest,
  current = EXCLUDED.current, imported_at = EXCLUDED.imported_at, synced_at = EXCLUDED.synced_at

-- name: pkg_delete_missing
-- 磁盘上已不存在的版本（$1 为仍存在的 name@version 列表）。
DELETE FROM platform.connector_package WHERE NOT (name || '@' || version = ANY ($1::text[]))

-- name: granted_connectors
-- 设置了开放范围的连接器（没有出现的 = 全员可用，ADR-493）。
SELECT DISTINCT connector FROM platform.connector_grant

-- name: open_for_user
-- 开放范围包含该员工的连接器名称（全员 / 用户组 / 部门含下级）。
SELECT DISTINCT g.connector FROM platform.connector_grant g WHERE
     g.subject_type = 'all'
  OR (g.subject_type = 'group' AND g.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $1))
  OR (g.subject_type = 'department' AND g.subject_id IN (
        SELECT c.ancestor_id FROM platform.user_department ud
          JOIN platform.department_closure c ON c.descendant_id = ud.dept_id WHERE ud.user_id = $1))

-- name: grants_all
-- 全部开放范围及显示名（已删除的部门 / 用户组显示为空名）。
SELECT g.connector, g.subject_type, g.subject_id, coalesce(CASE g.subject_type
    WHEN 'group' THEN (SELECT gr.name FROM platform.groups gr WHERE gr.id = g.subject_id)
    WHEN 'department' THEN (SELECT d.name FROM platform.department d WHERE d.id = g.subject_id)
  END, '') AS label
FROM platform.connector_grant g ORDER BY g.connector, g.created_at, g.subject_type, g.subject_id

-- name: grants_clear
DELETE FROM platform.connector_grant WHERE connector = $1

-- name: grant_insert
INSERT INTO platform.connector_grant (connector, subject_type, subject_id, created_by, created_at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING

-- name: subject_exists
SELECT CASE $1::text
  WHEN 'group' THEN EXISTS (SELECT 1 FROM platform.groups WHERE id = $2)
  WHEN 'department' THEN EXISTS (SELECT 1 FROM platform.department WHERE id = $2)
  ELSE false END

-- name: options_all
SELECT connector, allow_personal_auth, allow_session_rule, enabled FROM platform.connector_option

-- name: option_upsert
INSERT INTO platform.connector_option (connector, allow_personal_auth, allow_session_rule, updated_by, updated_at, enabled)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (connector) DO UPDATE SET allow_personal_auth = EXCLUDED.allow_personal_auth,
  allow_session_rule = EXCLUDED.allow_session_rule, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at,
  enabled = EXCLUDED.enabled

-- name: accounts_of_user
SELECT connector, mode, status, expires_at, coalesce(last_error, ''), enabled, last_used_at, token_cipher IS NOT NULL
FROM platform.connector_account WHERE user_id = $1

-- name: account_lock
SELECT mode, status, expires_at, coalesce(last_error, ''), enabled, last_used_at, token_cipher IS NOT NULL
FROM platform.connector_account WHERE user_id = $1 AND connector = $2 FOR UPDATE

-- name: account_token
SELECT mode, coalesce(token_cipher, '') FROM platform.connector_account WHERE user_id = $1 AND connector = $2

-- name: account_upsert_connected
INSERT INTO platform.connector_account (user_id, connector, mode, status, token_cipher, expires_at, last_error, enabled, connected_at, updated_at)
VALUES ($1, $2, $3, 'connected', $4, $5, NULL, true, $6, $6)
ON CONFLICT (user_id, connector) DO UPDATE SET mode = EXCLUDED.mode, status = 'connected', token_cipher = EXCLUDED.token_cipher,
  expires_at = EXCLUDED.expires_at, last_error = NULL, connected_at = EXCLUDED.connected_at, updated_at = EXCLUDED.updated_at

-- name: account_set_status
UPDATE platform.connector_account SET status = $3, last_error = nullif($4, ''), updated_at = $5 WHERE user_id = $1 AND connector = $2

-- name: account_delete
DELETE FROM platform.connector_account WHERE user_id = $1 AND connector = $2

-- name: account_set_enabled
-- 员工开关：没有账号行时（企业凭据方式）写一行 status = connected 的 org 账号。
INSERT INTO platform.connector_account (user_id, connector, mode, status, enabled, updated_at)
VALUES ($1, $2, 'org', 'connected', $3, $4)
ON CONFLICT (user_id, connector) DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = EXCLUDED.updated_at

-- name: account_touch
-- 记录使用：更新最近使用时间；企业凭据方式第一次使用时写一行 org 账号（目录页"已连接人数"）。
INSERT INTO platform.connector_account (user_id, connector, mode, status, enabled, last_used_at, connected_at, updated_at)
VALUES ($1, $2, 'org', 'connected', true, $3, $3, $3)
ON CONFLICT (user_id, connector) DO UPDATE SET last_used_at = EXCLUDED.last_used_at

-- name: session_off_of
SELECT connector FROM platform.connector_session_off WHERE conversation_id = $1 AND user_id = $2

-- name: session_off_insert
INSERT INTO platform.connector_session_off (conversation_id, connector, user_id, created_at) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING

-- name: session_off_delete
DELETE FROM platform.connector_session_off WHERE conversation_id = $1 AND connector = $2 AND user_id = $3

-- name: call_insert
INSERT INTO platform.connector_call (id, user_id, connector, kind, summary, ok, task_id, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)

-- name: calls_recent
SELECT created_at, summary, kind, ok FROM platform.connector_call
WHERE user_id = $1 AND connector = $2 ORDER BY created_at DESC, id DESC LIMIT 10

-- name: usage_all
-- 目录页使用情况：已连接人数（状态为 connected 的账号）、近 7 天调用与对外发送次数。
SELECT n.connector,
  (SELECT count(*) FROM platform.connector_account a WHERE a.connector = n.connector AND a.status = 'connected'),
  (SELECT count(*) FROM platform.connector_call c WHERE c.connector = n.connector AND c.created_at >= $2),
  (SELECT count(*) FROM platform.connector_call c WHERE c.connector = n.connector AND c.created_at >= $2 AND c.kind = 'outbound')
FROM unnest($1::text[]) AS n(connector)

-- name: app_cred_get
SELECT item, app_id, secret FROM platform.enterprise_app_credential

-- name: app_cred_upsert
INSERT INTO platform.enterprise_app_credential (item, app_id, secret, updated_by, updated_at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (item) DO UPDATE SET app_id = EXCLUDED.app_id, secret = EXCLUDED.secret, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at

-- name: app_cred_delete
DELETE FROM platform.enterprise_app_credential WHERE item = $1

-- name: app_idps
-- IM 三家各取一条身份源作为企业应用：启用的优先，再按名称。
SELECT DISTINCT ON (kind) id, kind, name, enabled, config, secret, sync
FROM platform.idp WHERE kind IN ('wecom', 'dingtalk', 'feishu')
ORDER BY kind, enabled DESC, name, id
