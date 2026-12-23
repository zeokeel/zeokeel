-- 组织目录（data.Directory，第 7.12.1、7.12.2 节）：导入时按名称解析人员、部门，导出时给出可读名称。以 zeokeel_platform_rw 只读执行。

-- name: match_users
-- 候选用户：ID、用户名、显示名、邮箱（不区分大小写）任一命中；不含服务账号。$1 原文，$2 小写。
SELECT id, username, display_name, coalesce(lower(email), ''), status
  FROM platform.users
 WHERE NOT is_service
   AND (id = ANY (ARRAY(SELECT r::uuid FROM unnest($1::text[]) r WHERE pg_input_is_valid(r, 'uuid')))
        OR username = ANY($1) OR display_name = ANY($1) OR lower(email) = ANY($2));

-- name: user_labels
-- 显示名与同名用户数（不含服务账号）。
SELECT u.id, u.display_name, u.username,
       (SELECT count(*) FROM platform.users x WHERE x.display_name = u.display_name AND NOT x.is_service)
  FROM platform.users u
 WHERE u.id = ANY($1);

-- name: departments
-- 全部部门（构建路径；部门数量在数千以内）。
SELECT id, parent_id, name, coalesce(code, ''), status FROM platform.department;
