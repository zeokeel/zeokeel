-- 组织关系（expr.Org，CEL isSubordinateOf / inDepartment 的内存求值；与 sqlgen 的翻译一致，第 8.6 节）。

-- name: is_subordinate
-- 直接或间接下属：汇报关系闭包表中 depth > 0。
SELECT EXISTS (SELECT 1 FROM platform.user_closure WHERE descendant_id = $1 AND ancestor_id = $2 AND depth > 0);

-- name: in_department
-- 用户属于该部门或其下级部门：用户的部门（含兼职）经部门闭包表上溯。
SELECT EXISTS (SELECT 1 FROM platform.user_department ud
                 JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
                WHERE ud.user_id = $1 AND dc.ancestor_id = $2);

-- name: dept_under
-- 部门是祖先部门本身或其下级部门（ADR-077，CEL deptUnder）：闭包表含 depth = 0 的自身行。
SELECT EXISTS (SELECT 1 FROM platform.department_closure WHERE descendant_id = $1 AND ancestor_id = $2);
