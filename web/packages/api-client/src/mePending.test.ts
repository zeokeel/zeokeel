import { describe, expect, it } from 'vitest'
// 与后端共用的通知链接用例（不依赖 node:fs，本包没有 node 类型）
import fixtureJson from '../../../../test/fixtures/notification_links.json' with { type: 'json' }
import {
  conversationTaskPath,
  inferNotificationLink,
  pageLinkPath,
  pendingAssistantPath,
  pendingConfirmationPath,
} from './mePending.ts'
import type { NotificationLink } from './platform.ts'

const fixture = fixtureJson as unknown as { cases: Array<{ link: NotificationLink | null; path: string | null }> }

describe('pageLinkPath（与后端 workflow.pageLinkPath 共用用例，ADR-245）', () => {
  it.each(fixture.cases.filter((c) => c.link && typeof c.link.page === 'string'))('$link', ({ link, path }) => {
    expect(pageLinkPath(link) ?? null).toBe(path)
  })
  it('应用链接不是平台页面链接', () => {
    expect(pageLinkPath({ app: 'crm' })).toBeUndefined()
    expect(pageLinkPath(null)).toBeUndefined()
  })
})

describe('待我处理的去处', () => {
  it('助理项回到对话并定位任务卡片', () => {
    expect(pendingAssistantPath({ conversationId: 'c1', taskId: 't1' })).toBe('/assistant/c/c1?task=t1')
    expect(conversationTaskPath('c 1')).toBe('/assistant/c/c%201')
  })
  it('客户端发起的确认到确认页，助理发起的回到对话', () => {
    expect(pendingConfirmationPath({ id: 'x', source: 'client' })).toBe('/confirm/x')
    expect(pendingConfirmationPath({ id: 'x', source: 'agent', conversationId: 'c', taskId: 't' })).toBe(
      '/assistant/c/c?task=t',
    )
  })
})

describe('inferNotificationLink（旧通知没有链接）', () => {
  const n = (kind: string, title = '') => ({ kind, title, link: null }) as Parameters<typeof inferNotificationLink>[0]
  it('按类别', () => {
    expect(inferNotificationLink(n('agent_task'))).toEqual({ page: 'assistant' })
    expect(inferNotificationLink(n('agent_waiting'))).toEqual({ page: 'assistant' })
    expect(inferNotificationLink(n('approval'))).toEqual({ page: 'todo' })
    expect(inferNotificationLink(n('sla'))).toEqual({ page: 'todo' })
  })
  it('系统通知按标题', () => {
    expect(inferNotificationLink(n('system', '用户计费账户预算已使用 80%'))).toEqual({ page: 'me_usage' })
    expect(inferNotificationLink(n('system', '部门计费账户预算已使用 80%'))).toEqual({ page: 'admin_billing' })
    expect(inferNotificationLink(n('system', 'API 令牌「ci」将在 7 天内到期'))).toEqual({ page: 'me_tokens' })
    expect(inferNotificationLink(n('system', '工作区已按保留策略清理'))).toEqual({ page: 'assistant_files' })
    expect(inferNotificationLink(n('system', '人员离职待交接：张三'))).toEqual({ page: 'admin_handover' })
    expect(inferNotificationLink(n('system', '后台任务执行失败：导出'))).toBeNull()
  })
  it('有链接时原样返回', () => {
    expect(inferNotificationLink({ kind: 'system', title: '', link: { app: 'crm' } })).toEqual({ app: 'crm' })
  })
})
