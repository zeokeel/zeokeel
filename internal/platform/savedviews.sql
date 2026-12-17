-- 保存的视图（第 12.9 节）。{{sys}} 替换为 app_<key>_sys；以 zeokeel_app_<key>_rw 执行，RLS 按 zeokeel.user_id 只暴露本人的行。

-- name: idempotency_placeholder
-- 幂等占位（第 10.7 节）：设置角色与会话变量之后的第一条业务语句。
INSERT INTO {{sys}}.idempotency AS i
       (principal_id, client_id, capability_id, key, args_hash, status, created_at)
VALUES ($1, $2, $3, $4, $5, 'pending', now())
ON CONFLICT (principal_id, client_id, capability_id, key) DO SELECT FOR UPDATE
RETURNING i.status, i.args_hash, i.confirmation_id, i.result, (old.key IS NULL) AS inserted;

-- name: idempotency_done
UPDATE {{sys}}.idempotency SET status = 'done', result = $5
 WHERE principal_id = $1 AND client_id = $2 AND capability_id = $3 AND key = $4;

-- name: lock_user_object
-- 串行化同一用户同一对象上的写入（数量上限检查）。
SELECT pg_advisory_xact_lock(hashtext('zeokeel.saved_view:' || $1::text || ':' || $2::text));

-- name: get
SELECT object_id, is_default FROM {{sys}}.saved_view WHERE id = $1 FOR UPDATE;

-- name: count
SELECT count(*) FROM {{sys}}.saved_view WHERE user_id = $1 AND object_id = $2;

-- name: clear_default
UPDATE {{sys}}.saved_view SET is_default = false, updated_at = $4
 WHERE user_id = $1 AND object_id = $2 AND is_default AND id <> $3;

-- name: insert
INSERT INTO {{sys}}.saved_view (id, user_id, object_id, base_view_id, name, spec, is_default, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8);

-- name: update
UPDATE {{sys}}.saved_view SET base_view_id = $2, name = $3, spec = $4, is_default = $5, updated_at = $6 WHERE id = $1;

-- name: delete
DELETE FROM {{sys}}.saved_view WHERE id = $1 RETURNING object_id;

-- name: list
SELECT id, object_id, base_view_id, name, spec, is_default, updated_at FROM {{sys}}.saved_view
 WHERE user_id = $1 ORDER BY object_id, name, id;
