// 统一待办与通知中心（ADR-092、093）：AI 首页待办大数字条（ADR-441）与待办中心用服务端汇总（platform.todo.list / count），
// 审批、抄送、外部系统推送的待办混排；外部待办在新窗口打开并可标记完成；待办中心按状态与来源筛选。
// 通知中心按类型页签显示未读数，"全部已读" 只作用于当前类型；通知设置切换即保存。
import type { Args } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()

function todo(id: string, extra: Record<string, unknown>): Record<string, unknown> {
  return {
    id,
    source: 'approval',
    app: 'crm',
    appName: '客户关系管理',
    env: 'prod',
    system: null,
    refId: `ref-${id}`,
    title: '',
    summary: null,
    link: null,
    url: null,
    status: 'open',
    dueAt: null,
    delegatedFrom: null,
    createdAt: ago(5),
    updatedAt: ago(5),
    doneAt: null,
    ...extra,
  }
}

test('我的待办：审批、抄送、外部待办混排，外部待办新窗口打开并可标记完成 @mock', async ({ page, backend, loginAs }) => {
  const items = [
    todo('t1', {
      title: '华东区服务器采购审批',
      summary: '金额 120,000',
      link: { app: 'crm', object: 'approval', id: 'inst-1' },
      dueAt: ago(10),
    }),
    todo('t2', {
      source: 'cc',
      env: 'test',
      title: '合同盖章抄送',
      link: { app: 'crm', object: 'approval', id: 'inst-2', env: 'test' },
      createdAt: ago(30),
    }),
    todo('t3', {
      source: 'external',
      app: null,
      appName: null,
      system: 'erp',
      title: '采购订单待确认',
      url: 'https://erp.example.com/po/1',
      createdAt: ago(60),
    }),
  ]
  const done: Array<Record<string, unknown>> = [
    todo('t0', {
      title: '上月报销审批',
      status: 'done',
      doneAt: ago(600),
      link: { app: 'crm', object: 'approval', id: 'inst-0' },
    }),
  ]
  backend.on('platform.todo.list', (a: Args) => {
    const src = (a.status === 'done' ? done : items).filter((t) => a.source === undefined || t.source === a.source)
    return { items: src.slice(0, Number(a.limit ?? 20)) }
  })
  backend.on('platform.todo.count', () => ({
    open: items.length,
    bySource: items.reduce<Record<string, number>>((m, t) => {
      const s = String(t.source)
      m[s] = (m[s] ?? 0) + 1
      return m
    }, {}),
    byApp: {},
  }))
  backend.on('platform.todo.dismiss', (a: Args) => {
    const i = items.findIndex((t) => t.id === a.id)
    const [t] = items.splice(i, 1)
    if (t) done.unshift({ ...t, status: 'done', doneAt: new Date().toISOString() })
    return { id: a.id, status: 'done' }
  })
  await loginAs('manager1')
  await page.goto('/')

  // AI 首页的待办大数字条（ADR-441）：按来源分项，点进待办中心对应筛选
  const strip = page.locator('[data-zk="home-todo"]')
  for (const [key, n] of [['approval', '1'], ['cc', '1'], ['external', '1'], ['assistant', '0']] as const)
    await expect(strip.locator(`[data-key="${key}"] .zk-home-num`)).toHaveText(n)
  await strip.locator('[data-key="approval"]').click()
  await expect(page).toHaveURL(/\/todo\?source=approval$/)
  await page.goto('/todo')

  const list = page.locator('[data-zk="todo-center"]')
  await expect(list.locator('[data-todo-source]')).toHaveCount(3)
  // 审批：链接进入应用站点审批页；第二行 "应用名 · 摘要"；已超时高亮
  const approval = list.getByRole('link', { name: /华东区服务器采购审批/ })
  await expect(approval).toHaveAttribute('href', '/a/crm/approvals?instance=inst-1')
  await expect(approval).toContainText('客户关系管理 · 金额 120,000')
  await expect(approval).toContainText('已超时')
  // 抄送（测试版）：抄送与测试版标签，链接进入 /t/
  const cc = list.getByRole('link', { name: /合同盖章抄送/ })
  await expect(cc).toHaveAttribute('href', '/t/crm/approvals?instance=inst-2')
  await expect(cc.locator('[data-zk="todo-cc"]')).toHaveText('抄送')
  await expect(cc.locator('[data-zk="env-badge"]')).toBeVisible()
  // 外部待办：新窗口打开
  const ext = list.getByRole('link', { name: /采购订单待确认/ })
  await expect(ext).toHaveAttribute('href', 'https://erp.example.com/po/1')
  await expect(ext).toHaveAttribute('target', '_blank')
  await expect(ext).toHaveAttribute('rel', /noopener/)
  await expect(ext).toContainText('外部系统 · erp')

  // 标记完成
  await list.locator('[data-todo-source="external"]').getByRole('button', { name: '标记完成' }).click()
  await expect(page.getByText('已标记完成')).toBeVisible()
  await expect(list.getByRole('link', { name: /采购订单待确认/ })).toHaveCount(0)
  expect(backend.callsOf('platform.todo.dismiss').map((c) => c.args.id)).toEqual(['t3'])

  // 待办中心：来源筛选、已处理页签
  await expect(list.locator('[data-todo-source]')).toHaveCount(2)
  await page.locator('.ant-segmented').getByText(/^抄送/).click()
  await expect(page).toHaveURL(/source=cc/)
  await expect(list.locator('[data-todo-source]')).toHaveCount(1)
  await expect(list.getByRole('link', { name: /合同盖章抄送/ })).toBeVisible()
  await page
    .locator('.ant-segmented')
    .getByText(/^外部系统/)
    .click()
  await expect(list.locator('[data-zk="empty"]')).toContainText('没有待处理的事项')
  await page.getByRole('tab', { name: '已处理' }).click()
  await expect(page).toHaveURL(/status=done/)
  await expect(list.getByRole('link', { name: /采购订单待确认/ })).toBeVisible()
  await expect(list.getByRole('button', { name: '标记完成' })).toHaveCount(0)
  expect(
    backend.callsOf('platform.todo.list').some((c) => c.args.status === 'done' && c.args.source === 'external'),
  ).toBe(true)
})

test('通知中心：按类型页签显示未读数，全部已读只作用于当前类型；通知设置切换即保存 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const notes = [
    {
      id: 'n1',
      appKey: 'crm',
      kind: 'approval',
      title: '待你审批：大额商机',
      body: null,
      link: null,
      readAt: null as string | null,
    },
    {
      id: 'n2',
      appKey: 'crm',
      kind: 'sla',
      title: '审批即将超时',
      body: null,
      link: null,
      readAt: null as string | null,
    },
    {
      id: 'n3',
      appKey: null,
      kind: 'system',
      title: '系统维护通知',
      body: null,
      link: null,
      readAt: null as string | null,
    },
  ].map((n) => ({ ...n, createdAt: ago(5) }))
  const unread = () => notes.filter((n) => n.readAt === null)
  backend.on('platform.notification.list', (a: Args) => {
    const xs = notes.filter((n) => (a.kind === undefined || n.kind === a.kind) && (!a.unread || n.readAt === null))
    return { items: xs, unreadCount: unread().length }
  })
  backend.on('platform.notification.count', () => ({
    unread: unread().length,
    byKind: unread().reduce<Record<string, number>>((m, n) => {
      m[n.kind] = (m[n.kind] ?? 0) + 1
      return m
    }, {}),
  }))
  backend.on('platform.notification.mark_all_read', (a: Args) => {
    let updated = 0
    for (const n of notes)
      if (n.readAt === null && (a.kind === undefined || n.kind === a.kind)) {
        n.readAt = new Date().toISOString()
        updated++
      }
    return { updated }
  })
  const prefs = [
    { kind: 'approval', channels: ['im'], custom: false },
    { kind: 'mention', channels: ['im'], custom: false },
    { kind: 'automation', channels: [], custom: false },
    { kind: 'system', channels: [], custom: false },
    { kind: 'sla', channels: ['im'], custom: false },
  ]
  backend.on('platform.notification.preferences.get', () => ({ items: prefs }))
  backend.on('platform.notification.preferences.set', (a: Args) => {
    for (const it of a.items as Array<{ kind: string; channels: string[] }>) {
      const p = prefs.find((x) => x.kind === it.kind)
      if (p) Object.assign(p, { channels: it.channels, custom: true })
    }
    return { items: prefs }
  })
  await loginAs('manager1')
  await page.goto('/')
  // 顶栏徽标来自服务端未读数
  await expect(page.getByRole('button', { name: /通知（3 条未读）/ })).toBeVisible()

  await page.goto('/me/notifications')
  await expect(page.getByRole('tab', { name: /时限/ })).toContainText('1')
  await page.getByRole('tab', { name: /时限/ }).click()
  await expect(page).toHaveURL(/kind=sla/)
  await expect(page.getByText('审批即将超时')).toBeVisible()
  await expect(page.getByText('系统维护通知')).toHaveCount(0)
  await page.getByRole('button', { name: '全部已读' }).click()
  await expect(page.getByRole('button', { name: '全部已读' })).toBeDisabled()
  expect(backend.callsOf('platform.notification.mark_all_read').map((c) => c.args.kind)).toEqual(['sla'])
  // 其他类型仍未读
  await page.getByRole('tab', { name: /全部/ }).click()
  await expect(page.getByRole('tab', { name: /全部/ })).toContainText('2')

  // 通知设置：通知页右上角的入口（第六轮外壳的侧栏 "我的" 分组里也有同名链接，这里点页面内的那个）
  await page.locator('#main').getByRole('link', { name: '通知设置' }).click()
  await expect(page).toHaveURL(/\/me\/notification-settings$/)
  await expect(page.getByLabel('审批 · 站内')).toBeDisabled()
  await expect(page.getByLabel('审批 · IM 工作通知')).toBeChecked()
  const email = page.getByLabel('提及 · 邮件')
  await expect(email).not.toBeChecked()
  await email.click()
  await expect(page.getByText('已保存')).toBeVisible()
  await expect(email).toBeChecked()
  const set = backend.callsOf('platform.notification.preferences.set')
  expect(set.map((c) => c.args.items)).toEqual([[{ kind: 'mention', channels: ['email', 'im'] }]])
  // 设置过的类型不再显示 "默认"
  await expect(page.locator('[data-zk="pref-default"]')).toHaveCount(4)
})
