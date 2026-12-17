-- 审批委托（第 9.8 节，ADR-075）。

-- name: delegate_list_by_user
SELECT id, user_id, delegate_id, starts_at, ends_at, apps, reason, created_by, created_at
FROM platform.approval_delegate WHERE user_id = $1 ORDER BY starts_at DESC, id DESC LIMIT 200;

-- name: delegate_list_by_delegate
SELECT id, user_id, delegate_id, starts_at, ends_at, apps, reason, created_by, created_at
FROM platform.approval_delegate WHERE delegate_id = $1 ORDER BY starts_at DESC, id DESC LIMIT 200;

-- name: delegate_lock_user
SELECT pg_advisory_xact_lock(hashtextextended('zeokeel:delegate:' || $1::text, 0));

-- name: delegate_overlap
-- 该用户在 [$2, $3) 期间是否已有委托。
SELECT EXISTS (SELECT 1 FROM platform.approval_delegate WHERE user_id = $1 AND starts_at < $3 AND ends_at > $2);

-- name: delegate_insert
INSERT INTO platform.approval_delegate (id, user_id, delegate_id, starts_at, ends_at, apps, reason, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: delegate_get
SELECT id, user_id, delegate_id, starts_at, ends_at, apps, reason, created_by, created_at
FROM platform.approval_delegate WHERE id = $1;

-- name: delegate_get_for_update
SELECT id, user_id, delegate_id, starts_at, ends_at, apps, reason, created_by, created_at
FROM platform.approval_delegate WHERE id = $1 FOR UPDATE;

-- name: delegate_delete
DELETE FROM platform.approval_delegate WHERE id = $1;

-- name: delegate_end
UPDATE platform.approval_delegate SET ends_at = $2 WHERE id = $1;
