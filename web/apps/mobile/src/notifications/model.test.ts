import { describe, expect, it } from 'vitest'
import { badgeText, kindUnread, notificationTarget } from './model.ts'

describe('移动端通知未读数（ADR-093）', () => {
  const count = { unread: 7, byKind: { approval: 3, sla: 4 } }
  it('kindUnread：全部取总数，类别取该类别的未读数（"全部已读" 按当前类别显示）', () => {
    expect(kindUnread(count, 'all')).toBe(7)
    expect(kindUnread(count, 'sla')).toBe(4)
    expect(kindUnread(count, 'mention')).toBe(0)
    expect(kindUnread(undefined, 'all')).toBe(0)
  })
  it('badgeText：0 不显示，超过 99 显示 99+', () => {
    expect(badgeText(0)).toBeUndefined()
    expect(badgeText(5)).toBe(5)
    expect(badgeText(120)).toBe('99+')
  })
})

describe('通知点开去哪（ADR-428）', () => {
  const base = { id: 'n', appKey: null, body: null, readAt: null, createdAt: '2026-12-16T00:00:00Z' }
  it('有手机页面的直达；只在电脑上有的页面提示去电脑；没有去处的只标为已读', () => {
    expect(
      notificationTarget({
        ...base,
        kind: 'agent_task',
        title: '任务已完成',
        link: { page: 'assistant', conversation: 'c1', task: 't1' },
      }),
    ).toEqual({ to: '/assistant/c/c1?task=t1' })
    expect(
      notificationTarget({
        ...base,
        kind: 'approval',
        title: '待审批',
        link: { app: 'crm', object: 'approval', id: 'i1' },
      }),
    ).toEqual({
      to: '/a/crm/approvals/i1',
    })
    expect(
      notificationTarget({
        ...base,
        kind: 'approval',
        title: '待审批',
        link: { app: 'crm', object: 'approval', id: 'i1' },
        env: 'test',
      }),
    ).toEqual({ to: '/t/crm/approvals/i1' })
    // 旧通知没有链接：按类别推断（助理任务 → 助理）
    expect(notificationTarget({ ...base, kind: 'agent_task', title: '任务已完成', link: null })).toEqual({
      to: '/assistant',
    })
    expect(notificationTarget({ ...base, kind: 'system', title: '预算告警', link: { page: 'admin_billing' } })).toEqual(
      { desktop: true },
    )
    expect(notificationTarget({ ...base, kind: 'automation', title: '日报已生成', link: null })).toBeNull()
  })
})
