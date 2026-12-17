-- 有效角色与所属部门（第 8.3 节、第 4.2.3 节）。{{sys}} 替换为已加引号的 app_<key>_sys。

-- name: effective_roles
-- 有效角色 = 直接绑定 ∪ 所在用户组绑定 ∪ 所在部门绑定（include_sub_departments 时按部门闭包含下级部门）。
SELECT DISTINCT rb.role_id FROM {{sys}}.role_binding rb
WHERE (rb.subject_type = 'user' AND rb.subject_id = $1)
   OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $1))
   OR (rb.subject_type = 'department' AND rb.subject_id IN (SELECT ud.dept_id FROM platform.user_department ud WHERE ud.user_id = $1))
   OR (rb.subject_type = 'department' AND rb.include_sub_departments AND rb.subject_id IN (
         SELECT dc.ancestor_id FROM platform.user_department ud
           JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
          WHERE ud.user_id = $1))
ORDER BY rb.role_id;

-- name: user_departments
-- 直属部门（含兼职）；zeokeel.dept_ids 不含下级部门（第 8.5 节）。
SELECT dept_id::text, is_primary FROM platform.user_department WHERE user_id = $1 ORDER BY 1;

-- name: role_scope_departments
-- 按部门授予（ADR-071）：用户经直接、用户组、部门成为成员的每条绑定。带部门的绑定给出该部门（含下级时按闭包展开）；
-- unscoped 为 true 表示不带部门的普通绑定。与 authz 谓词中 RLS 的子查询（predicate.go rlsRoleDepts）一致。
SELECT rb.role_id, dc.descendant_id::text, rb.scope_dept_id IS NULL AS unscoped
  FROM {{sys}}.role_binding rb
  LEFT JOIN platform.department_closure dc ON dc.ancestor_id = rb.scope_dept_id AND (rb.scope_include_children OR dc.depth = 0)
 WHERE (rb.subject_type = 'user' AND rb.subject_id = $1)
    OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $1))
    OR (rb.subject_type = 'department' AND rb.subject_id IN (SELECT ud.dept_id FROM platform.user_department ud WHERE ud.user_id = $1))
    OR (rb.subject_type = 'department' AND rb.include_sub_departments AND rb.subject_id IN (
          SELECT dc2.ancestor_id FROM platform.user_department ud
            JOIN platform.department_closure dc2 ON dc2.descendant_id = ud.dept_id
           WHERE ud.user_id = $1))
 ORDER BY 1, 2;

-- name: user_level
-- 职级（ADR-070）：以 zeokeel_platform_rw 读取（应用 rw 角色没有 platform.users 的权限）。
SELECT level FROM platform.users WHERE id = $1;

-- name: user_companies
-- 所属公司（ADR-095）：每个所属部门向上最近的公司部门；is_primary 标记主部门的公司。与 RLS 的子查询（predicate.go rlsCompanyIDs）一致。
SELECT DISTINCT ON (ud.dept_id) dc.ancestor_id::text, ud.is_primary
  FROM platform.user_department ud
  JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
  JOIN platform.department d ON d.id = dc.ancestor_id AND d.is_company
 WHERE ud.user_id = $1
 ORDER BY ud.dept_id, dc.depth;
