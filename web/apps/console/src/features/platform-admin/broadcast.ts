// 平台公告（platform.notification.send 的 toAll / toDepartments / toRole / toUsers，ADR-123）的表单逻辑。

export type BroadcastScope = 'all' | 'departments' | 'role' | 'users'

export interface BroadcastForm {
  scope: BroadcastScope
  title: string
  body?: string
  departments?: string[]
  roleApp?: string
  roleName?: string
  users?: string[]
  /** 点击通知后打开的应用（可选）。 */
  linkApp?: string
}

/** 指定人员的上限（第 10.13 节 toUsers ≤ 100）。 */
export const MAX_USERS = 100

/** 表单的问题：标题为空（title）、没有选择发送对象（target）、人员超过上限（tooMany）。 */
export function broadcastProblem(f: BroadcastForm): 'title' | 'target' | 'tooMany' | undefined {
  if (!f.title.trim()) return 'title'
  switch (f.scope) {
    case 'departments':
      if (!f.departments?.length) return 'target'
      break
    case 'role':
      if (!f.roleApp || !f.roleName?.trim()) return 'target'
      break
    case 'users':
      if (!f.users?.length) return 'target'
      if (f.users.length > MAX_USERS) return 'tooMany'
      break
  }
  return undefined
}

/** 表单 → platform.notification.send 的输入。 */
export function broadcastInput(f: BroadcastForm): Record<string, unknown> {
  const target =
    f.scope === 'all'
      ? { toAll: true }
      : f.scope === 'departments'
        ? { toDepartments: [...(f.departments ?? [])] }
        : f.scope === 'role'
          ? { toRole: `${f.roleApp}/${f.roleName?.trim()}` }
          : { toUsers: [...(f.users ?? [])] }
  const body = f.body?.trim()
  return {
    ...target,
    title: f.title.trim(),
    ...(body ? { body } : {}),
    ...(f.linkApp ? { link: { app: f.linkApp } } : {}),
  }
}
