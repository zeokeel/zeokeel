-- 权限可见性与接管应用（第 8.11 节，ADR-232/235/237/239）。

-- name: org_scope_roots
SELECT d.id, d.name FROM platform.department d WHERE d.id = ANY($1::uuid[]) ORDER BY d.name, d.id;

-- name: user_display
SELECT coalesce(nullif(display_name, ''), username), status, is_service FROM platform.users WHERE id = $1;

-- name: apps_with_roles
SELECT key, name FROM platform.app WHERE status = 'active' ORDER BY key;

-- name: user_exists
SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1);

-- name: has_platform_role
SELECT EXISTS (
  SELECT 1 FROM platform.role_binding rb
  WHERE rb.role = $2
    AND ((rb.subject_type = 'user' AND rb.subject_id = $1)
      OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = $1))));
