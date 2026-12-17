import type { NotificationItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { NotificationList } from './NotificationList.tsx'

const items: NotificationItem[] = [
  {
    id: 'n1',
    appKey: 'a1',
    kind: 'approval',
    title: '<i>待审批</i>',
    body: '正文',
    link: { app: 'a1', object: 'approval', id: 'i1' },
    readAt: null,
    createdAt: '2026-12-10T00:00:00Z',
  },
  {
    id: 'n2',
    appKey: null,
    kind: 'system',
    title: '系统通知',
    body: null,
    link: null,
    readAt: '2026-12-10T01:00:00Z',
    createdAt: '2026-12-10T00:00:00Z',
  },
]

describe('NotificationList', () => {
  it('标题按纯文本，未读项可标为已读，有链接的项可打开', async () => {
    const html = await renderHtml(<NotificationList items={items} onMarkRead={() => {}} />)
    expect(html).toContain('&lt;i&gt;待审批&lt;/i&gt;')
    expect(html).toContain('/a/a1/approvals?instance=i1')
    expect(html).toContain('data-unread="true"')
    expect(html.match(/data-action="mark-read"/g)?.length).toBe(1)
    expect(html).toContain('审批')
    expect(html).toContain('系统')
    // 动态流用相对时间，悬停显示绝对时间（ADR-126）
    expect(html).toMatch(/<time[^>]*title="2026\/12\/10 \d{2}:00"/)
  })
  it('旧格式的后台任务失败通知显示业务化文本，不显示内部任务名与 SQL 原文（ADR-132）', async () => {
    const legacy: NotificationItem = {
      ...(items[1] as NotificationItem),
      id: 'n3',
      title: '后台任务失败：system.task',
      body: 'asset@test: ERROR: column t.kind does not exist (SQLSTATE 42703)',
    }
    const html = await renderHtml(<NotificationList items={[legacy]} onMarkRead={() => {}} />)
    expect(html).toContain('后台任务执行失败：系统定时维护')
    expect(html).toContain('应用 asset（测试版）的后台任务没有完成')
    expect(html).not.toContain('system.task')
    expect(html).not.toContain('SQLSTATE')
  })
  it('正文写应用名称而不是应用标识（ADR-140）', async () => {
    const legacy: NotificationItem = {
      ...(items[1] as NotificationItem),
      id: 'n4',
      title: '后台任务失败：system.task',
      body: 'asset@test: ERROR: column t.kind does not exist (SQLSTATE 42703)',
    }
    const html = await renderHtml(
      <NotificationList
        items={[legacy]}
        onMarkRead={() => {}}
        appName={(k) => (k === 'asset' ? '固定资产' : undefined)}
      />,
    )
    expect(html).toContain('应用「固定资产」（测试版）的后台任务没有完成')
    expect(html).not.toContain('应用 asset')
  })
  it('整行可点：有去处的整行是链接（标题与正文都在里面），没有去处的整行点一下标为已读（ADR-428）', async () => {
    const html = await renderHtml(<NotificationList items={items} onMarkRead={() => {}} />)
    // 有链接：整行一个链接，标题与正文都在链接里
    expect(html).toMatch(
      /<a[^>]*data-action="open-notification"[^>]*href="\/a\/a1\/approvals\?instance=i1"[^>]*>[\s\S]*待审批[\s\S]*正文[\s\S]*<\/a>/,
    )
    // 没有链接且已读：不是链接、也不是按钮
    expect(html.match(/data-action="open-notification"/g)?.length).toBe(1)
    const unreadNoLink: NotificationItem = { ...(items[1] as NotificationItem), id: 'n9', readAt: null }
    const html2 = await renderHtml(<NotificationList items={[unreadNoLink]} onMarkRead={() => {}} />)
    expect(html2).toContain('data-action="read-notification"')
    expect(html2).toContain('<button type="button"')
    expect(html2).not.toContain('data-action="open-notification"')
  })
  it('空列表', async () => {
    const html = await renderHtml(<NotificationList items={[]} onMarkRead={() => {}} />)
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('暂时没有通知')
  })
  it('助理通知直达对话卡片，旧通知（没有链接）按类别推断去处（ADR-245）', async () => {
    const agent: NotificationItem[] = [
      {
        id: 'w1',
        appKey: null,
        kind: 'agent_waiting',
        title: '助理需要你确认：在客户关系管理里新建客户',
        body: '新建客户张三',
        link: { page: 'assistant', conversation: 'c1', task: 't1' },
        readAt: null,
        createdAt: '2026-12-10T00:00:00Z',
      },
      {
        id: 'w2',
        appKey: null,
        kind: 'agent_task',
        title: '任务已完成',
        body: null,
        link: null,
        readAt: null,
        createdAt: '2026-12-10T00:00:00Z',
      },
      {
        id: 'w3',
        appKey: null,
        kind: 'system',
        title: '用户计费账户预算已使用 80%',
        body: null,
        link: null,
        readAt: null,
        createdAt: '2026-12-10T00:00:00Z',
      },
    ]
    const html = await renderHtml(<NotificationList items={agent} onMarkRead={() => {}} />)
    expect(html).toContain('href="/assistant/c/c1?task=t1"')
    expect(html).toContain('href="/assistant"')
    expect(html).toContain('href="/me/usage"')
    expect(html).toContain('助理在等你')
  })
  it('弹层（紧凑）里也显示一行正文：只写 "任务已完成" 看不出是哪件事（r8 复走查）', async () => {
    const task: NotificationItem = {
      ...(items[1] as NotificationItem),
      id: 'n9',
      kind: 'agent_task',
      title: '任务已完成',
      body: '帮我看下钉钉里我今天有什么待办',
      readAt: null,
    }
    const html = await renderHtml(<NotificationList items={[task]} compact onMarkRead={() => {}} />)
    expect(html).toContain('帮我看下钉钉里我今天有什么待办')
    expect(html).toMatch(/class="[^"]*zk-notice-body[^"]*"/)
  })
  it('类别标签与标题放在一个可换行的块里，标题最多两行（不被挤成一字一行）', async () => {
    const html = await renderHtml(<NotificationList items={items} compact onMarkRead={() => {}} />)
    expect(html).toMatch(/class="[^"]*zk-notice-title[^"]*"/)
    expect(html).not.toMatch(/ant-space[^"]*"[^>]*>\s*<div[^>]*ant-space-item[^>]*>\s*<span[^>]*ant-tag/)
  })
  it('弹层里 "标为已读" 只放图标（悬停与读屏仍有文字），把宽度留给标题', async () => {
    const html = await renderHtml(<NotificationList items={items} compact onMarkRead={() => {}} />)
    expect(html).toMatch(/data-action="mark-read"/)
    expect(html).toMatch(/aria-label="标为已读"/)
    expect(html).not.toMatch(/<span>标为已读<\/span>/)
  })
})
