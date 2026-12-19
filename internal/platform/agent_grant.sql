-- GrantToken（第 20.4.5 节，ADR-476）。

-- name: grant_insert
INSERT INTO platform.agent_grant_token (jti, user_id, message_id, caps, issued_at, expires_at)
VALUES ($1, $2, $3, $4::jsonb, $5, $6);

-- name: grant_bind_task
UPDATE platform.agent_task SET grant_jti = $2 WHERE id = $1;

-- name: grant_inherit
UPDATE platform.agent_task SET grant_jti = (SELECT grant_jti FROM platform.agent_task WHERE id = $2) WHERE id = $1;

-- name: grant_for_task
SELECT g.jti, g.user_id, g.caps, g.issued_at, g.expires_at, g.revoked_at
  FROM platform.agent_task t JOIN platform.agent_grant_token g ON g.jti = t.grant_jti
 WHERE t.id = $1;

-- name: grant_lock_task
SELECT user_id, grant_jti FROM platform.agent_task WHERE id = $1 FOR UPDATE;

-- name: grant_revoke
UPDATE platform.agent_grant_token SET revoked_at = $2 WHERE jti = $1 AND revoked_at IS NULL;
