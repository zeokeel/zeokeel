// 个人设置入口、应用导入导出、运行记录与平台公告（ADR-120～124）用例的模拟能力。
// 结构按后端 outputSchema：internal/platform/notifications.go、internal/workflow/caps.go（flow.*）、
// platform.delegate.*（ADR-075）与 platform.notification.preferences.*（ADR-093）。
import type { Args, MockBackend, MockUser } from './backend.ts'

/** 个人设置：审批委托、通知设置、我的任务、人员搜索与显示名。 */
export function installPersonal(b: MockBackend, users: MockUser[]) {
  const delegates: Array<Record<string, unknown>> = []
  b.on('platform.delegate.list', (_a, ctx) => ({ items: delegates.filter((d) => d.userId === ctx.user.id) }))
  b.on('platform.delegate.set', (a: Args, ctx) => {
    const d = { id: `d-${delegates.length + 1}`, userId: ctx.user.id, ...a }
    delegates.push(d)
    return { id: d.id }
  })
  b.on('platform.delegate.revoke', (a: Args) => {
    const i = delegates.findIndex((d) => d.id === a.id)
    if (i >= 0) delegates.splice(i, 1)
    return {}
  })
  const prefs = new Map<string, string[]>([
    ['approval', ['email']],
    ['mention', []],
    ['automation', []],
    ['system', []],
    ['sla', []],
  ])
  const view = () => ({
    items: [...prefs.entries()].map(([kind, channels]) => ({ kind, channels, custom: kind === 'approval' })),
  })
  b.on('platform.notification.preferences.get', () => view())
  b.on('platform.notification.preferences.set', (a: Args) => {
    for (const it of a.items as Array<{ kind: string; channels: string[] }>) prefs.set(it.kind, it.channels)
    return view()
  })
  b.on('platform.job.list', () => ({ items: [] }))
  b.on('platform.org.search', (a: Args) => ({
    users: users
      .filter((u) => u.displayName.includes(String(a.query ?? '')))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  b.on('platform.user.lookup', (a: Args) => ({
    items: users
      .filter((u) => (a.ids as string[]).includes(u.id))
      .map((u) => ({ id: u.id, displayName: u.displayName, status: 'active' })),
  }))
  return { delegates, prefs }
}

/** v1 导出包（第 15.2 节）。 */
export function bundleV1(key = 'crm', name = '客户管理', versionNo = 7): string {
  return JSON.stringify({
    format: 'zeokeel.app-bundle/v1',
    app: { key, name },
    apiGroup: 'acme.zeokeel.io',
    versionNo,
    exportedAt: '2026-12-01T08:00:00Z',
    dsl: `apiVersion: acme.zeokeel.io/v1\nkind: Application\nmetadata:\n  name: ${key}\n---\nkind: Object\nmetadata:\n  name: customer\n---\nkind: View\nmetadata:\n  name: list\n`,
  })
}

/** 一个流程实例（flow.list / get 的项）。 */
export function flowInstance(id: string, workflow: string, status: string, position: string, extra: Args = {}) {
  return {
    id,
    workflow,
    status,
    position,
    startedAt: '2026-12-10T08:00:00Z',
    updatedAt: '2026-12-10T08:05:00Z',
    ...extra,
  }
}
