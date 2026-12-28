-- 本地登录与 BFF 会话使用的平台库查询（第 4.5.2、4.5.4 节）。每段以 "-- name: <名称>" 开头。
-- 全部在 zeokeel_platform_rw 的事务中执行（第 4.2.3 节）。

-- name: user_by_username
SELECT id, status, is_service, coalesce(password_hash, ''), coalesce(totp_secret, '')
FROM platform.users WHERE username = $1;

-- name: user_by_id
SELECT username, status, is_service, coalesce(password_hash, ''), coalesce(totp_secret, '')
FROM platform.users WHERE id = $1;

-- name: locked_until
SELECT locked_until FROM platform.login_failure WHERE key = $1;

-- name: record_failure
-- $1 键，$2 当前时间，$3 窗口，$4 阈值，$5 锁定时长
INSERT INTO platform.login_failure AS f (key, count, window_start, locked_until)
VALUES ($1, 1, $2::timestamptz, CASE WHEN 1 >= $4::int THEN $2::timestamptz + $5::interval END)
ON CONFLICT (key) DO UPDATE SET
  count = CASE WHEN f.window_start < $2::timestamptz - $3::interval THEN 1 ELSE f.count + 1 END,
  window_start = CASE WHEN f.window_start < $2::timestamptz - $3::interval THEN $2::timestamptz ELSE f.window_start END,
  locked_until = CASE
    WHEN (CASE WHEN f.window_start < $2::timestamptz - $3::interval THEN 1 ELSE f.count + 1 END) >= $4::int
      THEN $2::timestamptz + $5::interval
    WHEN f.window_start < $2::timestamptz - $3::interval THEN NULL
    ELSE f.locked_until END;

-- name: clear_failures
DELETE FROM platform.login_failure WHERE key = $1;

-- name: insert_session
-- $3 认证时间（auth_time），$4 当前时间（created_at、last_seen）
INSERT INTO platform.web_session (id_hash, user_id, auth_time, auth_methods, created_at, last_seen, expires_at, ip, user_agent)
VALUES ($1, $2, $3, $5, $4, $4, $6, $7, NULLIF($8, ''));

-- name: update_login
UPDATE platform.users SET last_login_at = $2 WHERE id = $1;

-- name: rehash_password
UPDATE platform.users SET password_hash = $2, updated_at = $3 WHERE id = $1;

-- name: get_session
SELECT s.user_id, s.auth_time, s.auth_methods, s.created_at, s.last_seen, s.expires_at, u.status, u.is_service
FROM platform.web_session s JOIN platform.users u ON u.id = s.user_id
WHERE s.id_hash = $1;

-- name: touch_session
UPDATE platform.web_session SET last_seen = $2 WHERE id_hash = $1;

-- name: delete_session
DELETE FROM platform.web_session WHERE id_hash = $1;

-- name: delete_user_sessions
DELETE FROM platform.web_session WHERE user_id = $1;

-- name: reauth_session
UPDATE platform.web_session SET auth_time = $2, auth_methods = $3, last_seen = $2 WHERE id_hash = $1;

-- name: lock_totp
SELECT coalesce(totp_secret, '') FROM platform.users WHERE id = $1 FOR UPDATE;

-- name: set_totp
UPDATE platform.users SET totp_secret = $2, updated_at = $3 WHERE id = $1;

-- name: use_totp_step
-- 原子地登记已使用的 TOTP 时间步：只有比上次更新的时间步才能使用（防重放，ADR-523）。
UPDATE platform.users SET totp_last_step = $2 WHERE id = $1 AND (totp_last_step IS NULL OR totp_last_step < $2);

-- name: enable_totp
UPDATE platform.users SET totp_secret = $2, updated_at = $3 WHERE id = $1 AND totp_secret IS NULL;

-- name: disable_totp
UPDATE platform.users SET totp_secret = NULL, updated_at = $2 WHERE id = $1;

-- name: get_idp
SELECT kind, name, config, coalesce(secret, '') FROM platform.idp WHERE id = $1 AND enabled;

-- name: list_idps
SELECT id, name, kind, config FROM platform.idp WHERE enabled ORDER BY name, id;

-- name: identity_user
SELECT user_id FROM platform.user_identity WHERE idp_id = $1 AND subject = $2;

-- name: user_identities
-- 用户在某 IdP 中的外部身份（重新认证时校验 sub）。
SELECT subject FROM platform.user_identity WHERE idp_id = $1 AND user_id = $2;

-- name: user_for_link_email
-- 按 email 关联的候选用户；最后一列表示该用户在此 IdP 中是否已有其他身份。
SELECT u.id, u.status, u.is_service,
       EXISTS (SELECT 1 FROM platform.user_identity i WHERE i.user_id = u.id AND i.idp_id = $2)
FROM platform.users u WHERE lower(u.email) = $1;

-- name: user_for_link_username
SELECT u.id, u.status, u.is_service,
       EXISTS (SELECT 1 FROM platform.user_identity i WHERE i.user_id = u.id AND i.idp_id = $2)
FROM platform.users u WHERE u.username = $1;

-- name: insert_identity
INSERT INTO platform.user_identity (idp_id, subject, user_id) VALUES ($1, $2, $3);

-- name: identity_set_im_user
-- IM 登录写入或更新 IM 内的用户 ID（ADR-084）。
UPDATE platform.user_identity SET im_user_id = $3 WHERE idp_id = $1 AND subject = $2 AND im_user_id IS DISTINCT FROM $3;

-- name: email_taken
SELECT EXISTS (SELECT 1 FROM platform.users WHERE lower(email) = $1);

-- name: insert_external_user
-- 首次登录自动创建的用户（无本地密码）；用户名或 email 冲突时不插入，由调用方换用下一个候选用户名。
INSERT INTO platform.users (id, username, display_name, email, status, created_at, updated_at)
VALUES ($1, $2, $3, $4, 'active', $5, $5)
ON CONFLICT DO NOTHING;

-- name: sync_display_name
UPDATE platform.users SET display_name = $2, updated_at = $3 WHERE id = $1 AND display_name IS DISTINCT FROM $2;

-- name: user_ldap_identities
-- 用户关联的、启用的 LDAP 身份（无本地密码的用户重新认证时用目录密码校验）。
SELECT d.id, d.name, d.config, coalesce(d.secret, ''), i.subject
FROM platform.user_identity i JOIN platform.idp d ON d.id = i.idp_id
WHERE i.user_id = $1 AND d.kind = 'ldap' AND d.enabled
ORDER BY d.id;

-- name: webauthn_credentials
-- flags 为 NULL 表示迁移 0005 之前注册、标志未知的凭据。
SELECT id, public_key, sign_count, flags, coalesce(aaguid, ''::bytea), transports
FROM platform.webauthn_credential WHERE user_id = $1 ORDER BY created_at, id;

-- name: has_webauthn
SELECT EXISTS (SELECT 1 FROM platform.webauthn_credential WHERE user_id = $1);

-- name: insert_webauthn
INSERT INTO platform.webauthn_credential (id, user_id, public_key, sign_count, name, created_at, flags, aaguid, transports)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (id) DO NOTHING;

-- name: touch_webauthn
UPDATE platform.webauthn_credential SET sign_count = $2, last_used_at = $3, flags = $4 WHERE id = $1;

-- name: list_webauthn
SELECT id, name, created_at, last_used_at FROM platform.webauthn_credential WHERE user_id = $1 ORDER BY created_at, id;

-- name: delete_webauthn
DELETE FROM platform.webauthn_credential WHERE id = $1 AND user_id = $2;

-- name: user_reauth_idps
-- 用户有外部身份、启用的 OIDC 与企业微信 / 钉钉 / 飞书身份源（重新认证方式，ADR-089）。
SELECT DISTINCT d.id, d.name, d.kind, d.config
FROM platform.user_identity i JOIN platform.idp d ON d.id = i.idp_id
WHERE i.user_id = $1 AND d.enabled AND d.kind <> 'ldap'
ORDER BY d.name, d.id;

-- name: user_has_ldap_identity
SELECT EXISTS (SELECT 1 FROM platform.user_identity i JOIN platform.idp d ON d.id = i.idp_id
               WHERE i.user_id = $1 AND d.kind = 'ldap' AND d.enabled);

-- name: delete_other_sessions
-- 修改本人密码后删除其他会话（$2 为当前会话，保留）
DELETE FROM platform.web_session WHERE user_id = $1 AND id_hash <> $2;

-- name: user_is_platform_admin
-- 账号密码登录关闭后只有平台管理员（直接或经用户组绑定）仍可用账号密码登录（ADR-551）
SELECT EXISTS (
  SELECT 1 FROM platform.role_binding rb
  WHERE rb.role = 'platform_admin'
    AND ((rb.subject_type = 'user' AND rb.subject_id = $1)
      OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = $1))));
