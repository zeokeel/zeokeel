import { type Department, hasAbility, type OrgDepartment } from '@zeokeel/api-client'
import { usePermissionSet } from '@zeokeel/renderer'
import { useOrgTree } from '../../shared/pickers.tsx'

/** 分级管理员的管理范围（ADR-096）：范围根与范围内全部部门。平台管理员没有范围（undefined，不受限）。 */
export interface AdminScope {
  roots: ReadonlySet<string>
  depts: ReadonlySet<string>
}

/** 由部门列表与范围根计算管理范围（范围根及其全部下级）。 */
export function buildAdminScope(
  flat: readonly Pick<Department, 'id' | 'parentId'>[],
  roots: readonly string[],
): AdminScope {
  const children = new Map<string, string[]>()
  for (const d of flat) {
    if (!d.parentId) continue
    const list = children.get(d.parentId) ?? []
    list.push(d.id)
    children.set(d.parentId, list)
  }
  const depts = new Set<string>()
  const stack = [...roots]
  while (stack.length) {
    const id = stack.pop() as string
    if (depts.has(id)) continue
    depts.add(id)
    stack.push(...(children.get(id) ?? []))
  }
  return { roots: new Set(roots), depts }
}

/** 能否在该部门下新建部门、把人员放进该部门（部门在范围内）。 */
export function canAddUnder(scope: AdminScope | undefined, id: string): boolean {
  return !scope || scope.depts.has(id)
}

/** 能否修改、移动、归档该部门（在范围内且不是范围根）。 */
export function canManageDept(scope: AdminScope | undefined, id: string): boolean {
  return !scope || (scope.depts.has(id) && !scope.roots.has(id))
}

/** 部门所属公司：部门自身或最近的公司祖先（ADR-095）；没有时为 undefined。 */
export function companyOfDept(flat: readonly OrgDepartment[], id: string): OrgDepartment | undefined {
  const byId = new Map(flat.map((d) => [d.id, d]))
  const seen = new Set<string>()
  for (let d = byId.get(id); d && !seen.has(d.id); d = d.parentId ? byId.get(d.parentId) : undefined) {
    seen.add(d.id)
    if (d.isCompany) return d
  }
  return undefined
}

/** 当前用户的管理范围：分级管理员返回范围（部门树加载前 depts 只含范围根），其他人返回 undefined。 */
export function useAdminScope(): AdminScope | undefined {
  const perms = usePermissionSet()
  const tree = useOrgTree()
  const scope = perms?.orgScope
  // 管理范围读权限集（ADR-232）：有 orgScope 且不是全平台管理（admin.overview 只给平台管理员）时才按范围裁剪
  if (!scope?.length || hasAbility(perms, 'admin.overview')) return undefined
  return buildAdminScope(
    tree.data?.departments ?? [],
    scope.map((s) => s.id),
  )
}
