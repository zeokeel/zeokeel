import { SYSTEM_USER_ID } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  approvalListRequest,
  canDecide,
  type ListItemBase,
  mergeRows,
  recordApprovals,
  rowDescription,
  todoApps,
  todoTab,
} from './model.ts'

describe('approvalListRequest', () => {
  it('待办 → list_tasks(pending)；我发起的 / 我参与的 → list_instances(role)', () => {
    expect(approvalListRequest('crm', 'tasks')).toEqual({
      capability: 'crm.approval.list_tasks',
      args: { status: 'pending', limit: 50 },
    })
    expect(approvalListRequest('crm', 'initiated')).toEqual({
      capability: 'crm.approval.list_instances',
      args: { role: 'initiated', limit: 50 },
    })
    expect(approvalListRequest('crm', 'participated').args.role).toBe('involved')
  })
})

describe('todoApps / todoTab', () => {
  const apps = [
    { key: 'crm', name: 'CRM', status: 'active' },
    { key: 'hr', name: 'HR', status: 'active' },
    { key: 'old', name: 'Old', status: 'archived' },
  ]
  it('只取活动应用；指定 app 时只取该应用', () => {
    expect(todoApps(apps).map((a) => a.key)).toEqual(['crm', 'hr'])
    expect(todoApps(apps, 'hr').map((a) => a.key)).toEqual(['hr'])
    expect(todoApps(apps, 'zzz')).toEqual([])
  })
  it('页签参数非法时为待办', () => {
    expect(todoTab('initiated')).toBe('initiated')
    expect(todoTab('x')).toBe('tasks')
    expect(todoTab(null)).toBe('tasks')
  })
})

describe('审批处理', () => {
  it('有本人待办任务且实例审批中时可以处理', () => {
    expect(canDecide({ status: 'running', myTaskId: 't1' })).toBe(true)
    expect(canDecide({ status: 'running' })).toBe(false)
    expect(canDecide({ status: 'approved', myTaskId: 't1' })).toBe(false)
  })
})

describe('mergeRows', () => {
  it('多个应用的待办按发起时间倒序合并，带应用信息与实例 ID', () => {
    const crm = { key: 'crm', name: 'CRM', status: 'active' }
    const hr = { key: 'hr', name: 'HR', status: 'active' }
    const rows = mergeRows<ListItemBase>([
      { app: crm, items: [{ taskId: 't1', instanceId: 'i1', createdAt: '2026-12-01T00:00:00Z' }] },
      { app: hr, items: [{ id: 'i9', createdAt: '2026-12-02T00:00:00Z' }, { id: 'i8' }] },
    ])
    expect(rows.map((r) => [r.app.key, r.instanceId, r.key])).toEqual([
      ['hr', 'i9', 'hr/i9'],
      ['crm', 'i1', 'crm/t1'],
      ['hr', 'i8', 'hr/i8'],
    ])
  })
})

describe('recordApprovals（后端 list_instances 不支持按记录过滤）', () => {
  it('合并我发起的与我参与的，去重后只取当前记录，按时间倒序', () => {
    const a = { id: 'i1', status: 'running', recordId: 'r1', createdAt: '2026-12-01T00:00:00Z' }
    const b = { id: 'i2', status: 'approved', recordId: 'r1', createdAt: '2026-12-03T00:00:00Z' }
    const c = { id: 'i3', status: 'running', recordId: 'r2', createdAt: '2026-12-02T00:00:00Z' }
    expect(
      recordApprovals(
        [
          [a, c],
          [a, b],
        ],
        'r1',
      ).map((x) => x.id),
    ).toEqual(['i2', 'i1'])
  })
})

describe('rowDescription（待办列表行的发起人 · 时间）', () => {
  const nameOf = (id: string | null | undefined) => (id === 'u1' ? '张三' : (id ?? ''))
  const at = (s: string) => `T${s.slice(0, 4)}`
  it('系统用户发起显示系统文案；没有时间只显示发起人', () => {
    expect(rowDescription({ initiatorId: SYSTEM_USER_ID, createdAt: '2026-01-01T00:00:00Z' }, nameOf, '系统', at)).toBe(
      '系统 · T2026',
    )
    expect(rowDescription({ initiatorId: 'u1' }, nameOf, '系统', at)).toBe('张三')
    expect(rowDescription({}, nameOf, '系统', at)).toBe('')
  })
})

describe('抄送我的（ADR-073）', () => {
  it('页签含 cc：list_tasks(kind=cc)；文案键在 approvalFlow 下', async () => {
    const m = await import('./model.ts')
    expect(m.approvalTabs).toEqual(['tasks', 'cc', 'initiated', 'participated', 'delegated'])
    expect(approvalListRequest('crm', 'cc')).toEqual({
      capability: 'crm.approval.list_tasks',
      args: { kind: 'cc', limit: 50 },
    })
    expect(m.tabKey('cc')).toBe('approvalFlow.tabs.cc')
    expect(m.tabKey('tasks')).toBe('approval.tabs.tasks')
    expect(m.emptyKey('cc')).toBe('approvalFlow.empty.cc')
    expect(m.emptyKey('initiated')).toBe('approval.empty.initiated')
  })
})

describe('我委托的（ADR-075；移动端补齐，ADR-110）', () => {
  it('我委托的 → list_tasks(delegated)，文案键在 approvalFlow 下', async () => {
    const { tabKey, emptyKey, approvalTabs } = await import('./model.ts')
    expect(approvalTabs).toEqual(['tasks', 'cc', 'initiated', 'participated', 'delegated'])
    expect(approvalListRequest('crm', 'delegated')).toEqual({
      capability: 'crm.approval.list_tasks',
      args: { delegated: true, limit: 50 },
    })
    expect(tabKey('delegated')).toBe('approvalFlow.tabs.delegated')
    expect(emptyKey('delegated')).toBe('approvalFlow.empty.delegated')
    expect(todoTab('delegated')).toBe('delegated')
  })
})
