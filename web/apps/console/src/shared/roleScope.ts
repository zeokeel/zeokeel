// 按部门授予的角色（ADR-071，第 8.3 节）：角色声明 scopedByDepartment 时，绑定成员须同时选择负责的部门（可含下级）。
import type { AppRoleMember, RoleBindInput } from '@zeokeel/api-client'

export interface RoleScope {
  departmentId?: string | undefined
  includeChildren: boolean
}

/** 不能提交绑定的原因（i18n 键）；可以提交时为 undefined。 */
export function roleBindBlocker(scoped: boolean, scope: RoleScope): string | undefined {
  return scoped && !scope.departmentId ? 'appRoles.scopeRequired' : undefined
}

/** <app>.role.bind 的参数：按部门授予的角色带 scopeDepartmentId / scopeIncludeChildren。 */
export function roleBindArgs(input: RoleBindInput, scoped: boolean, scope: RoleScope): RoleBindInput {
  if (!scoped || !scope.departmentId) return { ...input }
  return { ...input, scopeDepartmentId: scope.departmentId, scopeIncludeChildren: scope.includeChildren }
}

type MemberRef = Pick<AppRoleMember, 'subjectType' | 'subjectId'> & { scopeDepartmentId?: string | null }

/** 成员行的键：同一成员可以在不同部门各有一条绑定。 */
export const memberKey = (m: MemberRef) => `${m.subjectType}/${m.subjectId}/${m.scopeDepartmentId ?? ''}`

/** <app>.role.unbind 的参数：按部门的绑定带上部门。 */
export function roleUnbindArgs(role: string, m: MemberRef): Record<string, unknown> {
  const out: Record<string, unknown> = { role, subjectType: m.subjectType, subjectId: m.subjectId }
  if (m.scopeDepartmentId) out.scopeDepartmentId = m.scopeDepartmentId
  return out
}
