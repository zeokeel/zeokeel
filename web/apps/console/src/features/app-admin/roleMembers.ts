// 角色与成员页的纯逻辑（第 12.11.5 节，ADR-230、231、239）：分组、默认选中、高权限判定、授予权限、来源说明。
import type { AppAccess, AppRoleItem, AppRoleSource } from '@zeokeel/api-client'

/** 内置角色（负责人、开发者、业务管理员）是高权限；旧后端没有 level 时按 builtin 判定。 */
export function isHighRole(r: Pick<AppRoleItem, 'builtin' | 'level'>): boolean {
  if (r.level) return r.level !== 'business'
  return r.builtin
}

/** 角色列表分 "内置角色" 与 "业务角色" 两组，组内保持服务端顺序。 */
export function groupRoles(roles: readonly AppRoleItem[]): { builtin: AppRoleItem[]; business: AppRoleItem[] } {
  return { builtin: roles.filter(isHighRole), business: roles.filter((r) => !isHighRole(r)) }
}

/** 默认选中的角色：DSL 标记 default 的业务角色；没有时不选中（ADR-231）。 */
export function defaultRoleName(roles: readonly AppRoleItem[]): string | undefined {
  return roles.find((r) => r.default && !isHighRole(r))?.name
}

/** 当前用户在本应用管理成员的权限。 */
export interface RoleAccess {
  /** 负责人：可授予 / 解除全部角色。 */
  owner: boolean
  /** 可管理业务角色的成员（负责人或业务管理员）。 */
  manage: boolean
}

/**
 * 由 platform.app.list 的 myAccess 推出成员管理权限（ADR-232）。
 * 旧后端只有 admin（负责人）时按负责人处理；待统一权限集 usePermissions 就绪后改读 apps[].owner / manage。
 */
export function roleAccessFrom(a: AppAccess | undefined): RoleAccess {
  if (!a) return { owner: false, manage: false }
  const owner = a.owner ?? a.admin
  return { owner, manage: owner || (a.manage ?? false) }
}

/** 能否授予 / 解除该角色的成员：内置角色只限负责人，业务角色负责人或业务管理员（第 8.3.1 节）。 */
export function canBindRole(r: Pick<AppRoleItem, 'builtin' | 'level'>, a: RoleAccess): boolean {
  return isHighRole(r) ? a.owner : a.manage
}

/** role.* 的 role 参数：内置角色按稳定 ID，业务角色按名称（ADR-228：同名时名称指 DSL 角色）。 */
export function roleRef(r: Pick<AppRoleItem, 'id' | 'name' | 'builtin' | 'level'>): string {
  return isHighRole(r) && r.id ? r.id : r.name
}

type T = (key: string, opts: Record<string, string>) => string

/** 一条角色来源的业务化说明："直接授予"、"经用户组「销售组」"、"经部门「华东销售部」（含下级）"…… */
export function sourceText(t: T, s: AppRoleSource): string {
  const name = s.name ?? ''
  let text: string
  switch (s.type) {
    case 'group':
      text = t('appRoles.source.group', { name })
      break
    case 'department':
      text = s.includeSubDepartments
        ? t('appRoles.source.departmentWithChildren', { name })
        : t('appRoles.source.department', { name })
      break
    case 'implicit':
      text = t('appRoles.source.implicit', {})
      break
    default:
      text = t('appRoles.source.user', {})
  }
  return s.scopeDepartmentName ? `${text} · ${t('appRoles.scopeOf', { dept: s.scopeDepartmentName })}` : text
}
