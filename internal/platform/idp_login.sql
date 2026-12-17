-- 企业应用用途开关与登录方式兜底（第 23.6.1.1 节，ADR-422、ADR-423）。

-- name: login_local_password
-- 有本地密码、可以用账号密码登录的在用账号（服务账号不能登录浏览器）。
SELECT EXISTS (SELECT 1 FROM platform.users WHERE password_hash IS NOT NULL AND status = 'active' AND NOT is_service)

-- name: login_other_idps
SELECT kind, config FROM platform.idp WHERE enabled AND id <> $1

-- name: idp_set_use
UPDATE platform.idp SET enabled = $2, config = $3, sync = $4 WHERE id = $1

-- name: password_accounts
SELECT count(*)::int FROM platform.users WHERE password_hash IS NOT NULL AND status = 'active' AND NOT is_service
