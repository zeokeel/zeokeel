import type { DepartmentAssign, PlatformUser, UserCreateInput, UserUpdateInput } from '@zeokeel/api-client'

/** 用户表单的值。 */
export interface UserForm {
  username: string
  displayName: string
  email?: string
  phone?: string
  password?: string
  managerId?: string
  departmentIds?: string[]
  /** 省略时第一个部门为主部门。 */
  primaryDepartmentId?: string
}

const blank = (v: string | undefined): string | null => (v === undefined || v.trim() === '' ? null : v.trim())

function assigns(f: UserForm, titles: ReadonlyMap<string, string | null | undefined> = new Map()): DepartmentAssign[] {
  const ids = f.departmentIds ?? []
  const primary = f.primaryDepartmentId && ids.includes(f.primaryDepartmentId) ? f.primaryDepartmentId : ids[0]
  return ids.map((id) => {
    const a: DepartmentAssign = { id, isPrimary: id === primary }
    const title = titles.get(id)
    if (title) a.title = title
    return a
  })
}

/** 新建用户的参数：省略空值；部门按表单顺序，第一个（或指定的）为主部门。 */
export function userCreateInput(f: UserForm): UserCreateInput {
  const out: UserCreateInput = { username: f.username.trim(), displayName: f.displayName.trim() }
  const email = blank(f.email)
  const phone = blank(f.phone)
  if (email) out.email = email
  if (phone) out.phone = phone
  if (f.password) out.password = f.password
  if (f.managerId) out.managerId = f.managerId
  if (f.departmentIds?.length) out.departments = assigns(f)
  return out
}

/** 修改用户的参数：只给出改动的字段；清空的 email / phone / managerId 提交 null；部门变化时整体替换并保留原职务。 */
export function userUpdatePatch(u: PlatformUser, f: UserForm): UserUpdateInput {
  const out: UserUpdateInput = { id: u.id }
  const name = f.displayName.trim()
  if (name !== u.displayName) out.displayName = name
  const email = blank(f.email)
  if (email !== (u.email ?? null)) out.email = email
  const phone = blank(f.phone)
  if (phone !== (u.phone ?? null)) out.phone = phone
  const manager = f.managerId ?? null
  if (manager !== (u.managerId ?? null)) out.managerId = manager
  const titles = new Map(u.departments.map((d) => [d.id, d.title]))
  const next = assigns(f, titles)
  const same =
    next.length === u.departments.length &&
    next.every((a, i) => a.id === u.departments[i]?.id && a.isPrimary === u.departments[i]?.isPrimary)
  if (!same) out.departments = next
  return out
}

/** system 用户的 ID（规格第 4.5.2 节；不能登录，用户管理能力禁止修改或停用）。 */
export const SYSTEM_USER_ID = '00000000-0000-7000-8000-000000000001'

export type UserAction = 'edit' | 'disable' | 'resetPassword' | 'revokeSessions'

/**
 * 不可对该用户执行的操作 → 原因的 i18n 键（admin.user.guard.*）。
 * system 用户全部不可操作；不能停用、重置或强制退出自己（在 "安全" 页修改本人密码、管理本人会话）；服务账号没有密码。
 */
export function userActionBlocks(
  u: Pick<PlatformUser, 'id' | 'username' | 'isService'>,
  meId: string | undefined,
): Partial<Record<UserAction, string>> {
  if (u.id === SYSTEM_USER_ID) {
    return { edit: 'system', disable: 'system', resetPassword: 'system', revokeSessions: 'system' }
  }
  const out: Partial<Record<UserAction, string>> = {}
  if (meId && u.id === meId) {
    out.disable = 'self'
    out.resetPassword = 'selfPassword'
    out.revokeSessions = 'selfSessions'
  }
  if (u.isService) out.resetPassword = 'servicePassword'
  return out
}
