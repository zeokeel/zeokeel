-- 结构类能力（dsl.*、migration.*、trash.*、testenv.*）的授权（第 8.3.1 节）：调用者的有效角色（直接、用户组、
-- 部门含下级，与 authz subjects.sql 的 effective_roles 相同）含应用负责人 rol_admin 或应用开发者 rol_developer。
-- {{sys}} 替换为已加引号的 app_<key>_sys；$1 为用户 ID。
SELECT EXISTS (
  SELECT 1 FROM {{sys}}.role_binding rb
   WHERE rb.role_id IN ('rol_admin', 'rol_developer')
     AND (   (rb.subject_type = 'user' AND rb.subject_id = $1)
          OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $1))
          OR (rb.subject_type = 'department' AND rb.subject_id IN (SELECT ud.dept_id FROM platform.user_department ud WHERE ud.user_id = $1))
          OR (rb.subject_type = 'department' AND rb.include_sub_departments AND rb.subject_id IN (
                SELECT dc.ancestor_id FROM platform.user_department ud
                  JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
                 WHERE ud.user_id = $1)))
)
