-- 授权服务器使用的平台库查询（第 4.5.4 节）。每段以 "-- name: <名称>" 开头。
-- 全部在 zeokeel_platform_rw 的事务中执行（第 4.2.3 节）。

-- name: get_client
SELECT id, kind, name, redirect_uris, coalesce(secret_hash, ''), service_user_id, metadata, status
FROM platform.oauth_client WHERE id = $1;

-- name: upsert_cimd_client
INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, metadata, status, created_at)
VALUES ($1, 'cimd', $2, $3, $4, 'active', $5)
ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, redirect_uris = EXCLUDED.redirect_uris, metadata = EXCLUDED.metadata
WHERE platform.oauth_client.kind = 'cimd';

-- name: app_active
SELECT EXISTS (SELECT 1 FROM platform.app WHERE key = $1 AND status = 'active');

-- name: insert_auth_request
INSERT INTO platform.oauth_auth_request
  (id, client_id, redirect_uri, scopes, resource, state, code_challenge, nonce, user_id, expires_at, created_at)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, NULLIF($8, ''), $9, $10, $11);

-- name: get_auth_request
SELECT id, client_id, redirect_uri, scopes, resource, coalesce(state, ''), code_challenge, coalesce(nonce, ''), user_id
FROM platform.oauth_auth_request WHERE id = $1 AND expires_at > $2
FOR UPDATE;

-- name: bind_auth_request_user
UPDATE platform.oauth_auth_request SET user_id = $2 WHERE id = $1 AND user_id IS NULL;

-- name: delete_auth_request
DELETE FROM platform.oauth_auth_request WHERE id = $1;

-- name: get_consent_scopes
SELECT scopes FROM platform.oauth_consent
WHERE user_id = $1 AND client_id = $2 AND resource = $3 AND revoked_at IS NULL;

-- name: upsert_consent
INSERT INTO platform.oauth_consent (user_id, client_id, resource, scopes, granted_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id, client_id, resource) DO UPDATE SET
  scopes = CASE WHEN platform.oauth_consent.revoked_at IS NULL
    THEN ARRAY(SELECT DISTINCT s FROM unnest(platform.oauth_consent.scopes || EXCLUDED.scopes) AS s ORDER BY 1)
    ELSE EXCLUDED.scopes END,
  granted_at = EXCLUDED.granted_at,
  revoked_at = NULL;

-- name: insert_grant
INSERT INTO platform.oauth_grant
  (id, kind, user_id, client_id, resource, scopes, pkce_challenge, redirect_uri, nonce, auth_time, family_id, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''), $10, $11, $12);

-- name: lock_grant
SELECT kind, user_id, client_id, resource, scopes, coalesce(pkce_challenge, ''), coalesce(redirect_uri, ''),
       auth_time, family_id, expires_at, used_at, revoked_at
FROM platform.oauth_grant WHERE id = $1
FOR UPDATE;

-- name: use_grant
UPDATE platform.oauth_grant SET used_at = $2 WHERE id = $1;

-- name: family_last_use
SELECT max(used_at) FROM platform.oauth_grant WHERE family_id = $1;

-- name: revoke_family
UPDATE platform.oauth_grant SET revoked_at = $2 WHERE family_id = $1 AND revoked_at IS NULL;

-- name: revoke_user_grants
UPDATE platform.oauth_grant SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL;

-- name: revoke_client_grants
UPDATE platform.oauth_grant SET revoked_at = $2 WHERE client_id = $1 AND revoked_at IS NULL;

-- name: revoke_consent_grants
UPDATE platform.oauth_grant SET revoked_at = $4
WHERE user_id = $1 AND client_id = $2 AND resource = $3 AND revoked_at IS NULL;

-- name: revoke_consent
UPDATE platform.oauth_consent SET revoked_at = $4
WHERE user_id = $1 AND client_id = $2 AND resource = $3 AND revoked_at IS NULL;

-- name: revoke_client
UPDATE platform.oauth_client SET status = 'revoked' WHERE id = $1;

-- name: user_status
SELECT status, is_service FROM platform.users WHERE id = $1;

-- name: client_status
SELECT status FROM platform.oauth_client WHERE id = $1;

-- name: list_signing_keys
SELECT kid, alg, private_key, public_jwk, status, created_at
FROM platform.signing_key WHERE status IN ('active', 'retiring')
ORDER BY created_at DESC, kid;

-- name: lock_signing_keys
LOCK TABLE platform.signing_key IN SHARE ROW EXCLUSIVE MODE;

-- name: newest_active_key
SELECT max(created_at) FROM platform.signing_key WHERE status = 'active';

-- name: demote_active_keys
UPDATE platform.signing_key SET status = 'retiring' WHERE status = 'active';

-- name: retire_keys
UPDATE platform.signing_key SET status = 'retired' WHERE status = 'retiring';

-- name: insert_signing_key
INSERT INTO platform.signing_key (kid, alg, private_key, public_jwk, status, created_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: insert_first_party_client
INSERT INTO platform.oauth_client (id, kind, name, status, created_at)
VALUES ($1, 'first_party', $2, 'active', $3)
ON CONFLICT (id) DO NOTHING;

-- name: insert_service_user
-- 服务账号对应的服务用户（第 9.5 节）：is_service = true，无密码，用户名 = client_id。
INSERT INTO platform.users (id, username, display_name, status, is_service, created_at, updated_at)
VALUES ($1, $2, $3, 'active', true, $4, $4);

-- name: insert_client
INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, secret_hash, service_user_id, metadata, status, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'active', $8, $9);

-- name: insert_assertion_jti
-- private_key_jwt 断言的 jti 防重放：借用 platform.idempotency（principal_id 为零 UUID，按 created_at 每小时清理 24 小时前的行）。
INSERT INTO platform.idempotency (principal_id, client_id, capability_id, key, args_hash, status, created_at)
VALUES ('00000000-0000-0000-0000-000000000000', $1, 'oauth.client_assertion', $2, '', 'done', $3)
ON CONFLICT DO NOTHING;

-- name: app_test_env_active
SELECT EXISTS (SELECT 1 FROM platform.app WHERE key = $1 AND status = 'active'
  AND test_env_status IN ('ready', 'syncing', 'blocked', 'failed'));

-- ======== 开放 API 长期令牌（第 9.6 节，ADR-080） ========

-- name: api_token_get
SELECT kind, user_id, coalesce(client_id, ''), token_hash, scopes, expires_at, revoked_at IS NOT NULL, created_at
FROM platform.api_token WHERE id = $1;

-- name: api_token_touch
UPDATE platform.api_token SET last_used_at = $2, last_used_ip = NULLIF($3, '') WHERE id = $1;

-- name: setting_get
SELECT value FROM platform.setting WHERE key = $1;
