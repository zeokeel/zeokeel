-- 组织内多公司与分级管理员（规格第 4.5.2、4.5.3 节，第 9.7 节；ADR-095、096）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

-- 公司是带标记的部门（可嵌套）；company_info 为法人信息：{legalName, shortName, taxId, address}。
ALTER TABLE platform.department ADD COLUMN is_company boolean NOT NULL DEFAULT false, ADD COLUMN company_info jsonb;

-- 分级管理员 org_admin 的绑定带管理范围（该部门及全部下级部门）；其他平台角色的该列为空。
ALTER TABLE platform.role_binding ADD COLUMN scope_dept_id uuid REFERENCES platform.department(id);
ALTER TABLE platform.role_binding DROP CONSTRAINT role_binding_pkey;
CREATE UNIQUE INDEX ux_platform_role_binding ON platform.role_binding
  (role, subject_type, subject_id, coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid));
ALTER TABLE platform.role_binding ADD CONSTRAINT ck_role_binding_scope CHECK ((role = 'org_admin') = (scope_dept_id IS NOT NULL));

-- 用户组的归属部门：分级管理员只能管理归属在其范围内的用户组；为空表示由平台管理员管理。
ALTER TABLE platform.groups ADD COLUMN owner_dept_id uuid REFERENCES platform.department(id);

-- 应用归属公司：创建时取创建者的主公司，平台管理员可修改。
ALTER TABLE platform.app ADD COLUMN company_id uuid REFERENCES platform.department(id);

-- 行范围 company 的 RLS 子查询需要读取公司标记（第 8.10 节）：已有应用（含测试版）的 rw 角色补授列级 SELECT；
-- 新应用由 GrantAppPrivileges 授予。
DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT rolname FROM pg_roles WHERE rolname LIKE 'zeokeel\_app\_%\_rw' LOOP
    EXECUTE format('GRANT SELECT (id, is_company) ON platform.department TO %I', r.rolname);
  END LOOP;
END $$;
