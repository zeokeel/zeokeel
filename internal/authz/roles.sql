-- 应用角色成员管理（<app>.role.*，第 8.3 节、第 10.4.2 节）。
-- 每段以 "-- name: <名称>" 开头；{{sys}} 替换为已加引号的 app_<key>_sys。

-- name: member_counts
SELECT role_id, count(*) FROM {{sys}}.role_binding GROUP BY role_id;

-- name: members
SELECT subject_type, subject_id, include_sub_departments, created_by, created_at, scope_dept_id, scope_include_children
  FROM {{sys}}.role_binding
 WHERE role_id = $1
 ORDER BY subject_type, created_at, subject_id, scope_dept_id;

-- name: subject_names
-- 以 zeokeel_platform_rw 读取成员显示名（应用 rw 角色没有这些平台表的权限，第 4.2.2 节）。
SELECT 'user' AS subject_type, id, display_name FROM platform.users WHERE id = ANY($1::uuid[])
UNION ALL
SELECT 'group', id, name FROM platform.groups WHERE id = ANY($2::uuid[])
UNION ALL
SELECT 'department', id, name FROM platform.department WHERE id = ANY($3::uuid[]);

-- name: user_exists
SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1);

-- name: group_exists
SELECT EXISTS (SELECT 1 FROM platform.groups WHERE id = $1);

-- name: department_exists
SELECT EXISTS (SELECT 1 FROM platform.department WHERE id = $1);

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

-- name: bind
-- 已绑定（同一成员、同一适用部门）时只更新 include_sub_departments 与 scope_include_children；inserted 报告是否新建。
-- $7 为按部门授予的部门（ADR-071，NULL 为普通授予），$8 为是否含下级部门。
INSERT INTO {{sys}}.role_binding AS rb
       (role_id, subject_type, subject_id, include_sub_departments, created_by, created_at, scope_dept_id, scope_include_children)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (role_id, subject_type, subject_id, (coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid)))
DO UPDATE SET include_sub_departments = EXCLUDED.include_sub_departments, scope_include_children = EXCLUDED.scope_include_children
RETURNING (old.role_id IS NULL) AS inserted;

-- name: unbind
-- $4 为按部门授予的部门；NULL 只删除普通授予。
DELETE FROM {{sys}}.role_binding WHERE role_id = $1 AND subject_type = $2 AND subject_id = $3 AND scope_dept_id IS NOT DISTINCT FROM $4;

-- name: admin_holder_exists
-- 应用中是否仍有人具有 rol_admin：用户绑定；有成员的用户组绑定；有直属成员（含下级部门时含下级部门成员）的部门绑定。
SELECT EXISTS (
  SELECT 1 FROM {{sys}}.role_binding rb
   WHERE rb.role_id = 'rol_admin'
     AND (    rb.subject_type = 'user'
          OR (rb.subject_type = 'group' AND EXISTS (SELECT 1 FROM platform.group_member gm WHERE gm.group_id = rb.subject_id))
          OR (rb.subject_type = 'department' AND EXISTS (
                SELECT 1 FROM platform.user_department ud
                 WHERE ud.dept_id = rb.subject_id
                    OR (rb.include_sub_departments AND ud.dept_id IN (
                          SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = rb.subject_id)))))
);

-- name: owner_count
-- 应用负责人（rol_admin）的有效人数（与 admin_holder_exists 同口径：用户绑定、用户组成员、部门成员（含下级时按闭包），去重；
-- 不过滤用户状态）。供 /admin/apps 与 doctor app_owner_hygiene（ADR-227、ADR-235）。
SELECT count(*) FROM (
  SELECT rb.subject_id AS user_id FROM {{sys}}.role_binding rb WHERE rb.role_id = 'rol_admin' AND rb.subject_type = 'user'
  UNION
  SELECT gm.user_id FROM {{sys}}.role_binding rb JOIN platform.group_member gm ON gm.group_id = rb.subject_id
   WHERE rb.role_id = 'rol_admin' AND rb.subject_type = 'group'
  UNION
  SELECT ud.user_id FROM {{sys}}.role_binding rb JOIN platform.user_department ud ON ud.dept_id = rb.subject_id
   WHERE rb.role_id = 'rol_admin' AND rb.subject_type = 'department'
  UNION
  SELECT ud.user_id FROM {{sys}}.role_binding rb
    JOIN platform.department_closure dc ON dc.ancestor_id = rb.subject_id
    JOIN platform.user_department ud ON ud.dept_id = dc.descendant_id
   WHERE rb.role_id = 'rol_admin' AND rb.subject_type = 'department' AND rb.include_sub_departments
) owners;

-- name: explain_bindings
-- 用户经哪些绑定获得角色（role.explain，ADR-239）：条件与 subjects.sql effective_roles 相同，逐条返回绑定。
SELECT rb.role_id, rb.subject_type, rb.subject_id, rb.include_sub_departments, rb.scope_dept_id
  FROM {{sys}}.role_binding rb
 WHERE (rb.subject_type = 'user' AND rb.subject_id = $1)
    OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $1))
    OR (rb.subject_type = 'department' AND rb.subject_id IN (SELECT ud.dept_id FROM platform.user_department ud WHERE ud.user_id = $1))
    OR (rb.subject_type = 'department' AND rb.include_sub_departments AND rb.subject_id IN (
          SELECT dc.ancestor_id FROM platform.user_department ud
            JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
           WHERE ud.user_id = $1))
 ORDER BY CASE rb.subject_type WHEN 'user' THEN 0 WHEN 'group' THEN 1 ELSE 2 END, rb.created_at, rb.subject_id;

-- name: affected_users
-- 本次授予覆盖的 active 用户数（role.impact，ADR-230）：$1 成员类型，$2 成员 ID，$3 部门是否含下级。以 zeokeel_platform_rw 执行。
SELECT count(DISTINCT u.id) FROM platform.users u
 WHERE u.status = 'active' AND (
       ($1 = 'user' AND u.id = $2)
    OR ($1 = 'group' AND u.id IN (SELECT gm.user_id FROM platform.group_member gm WHERE gm.group_id = $2))
    OR ($1 = 'department' AND u.id IN (SELECT ud.user_id FROM platform.user_department ud WHERE ud.dept_id = $2
          OR ($3 AND ud.dept_id IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = $2)))));

-- name: owner_indirect
-- 经用户组或部门授予应用负责人的绑定数（doctor app_owner_hygiene，第 15.2.1 节）。
SELECT count(*) FROM {{sys}}.role_binding WHERE role_id = 'rol_admin' AND subject_type IN ('group', 'department');
