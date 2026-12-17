import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { NOTIFICATION_KEY } from '../layout/TabLayout.tsx'
import { renderHtml } from '../testing.tsx'
import { NotificationsPage } from './NotificationsPage.tsx'
import { TodoPage } from './TodoPage.tsx'

// 第 12.10.4 节：待办、通知列表为空时显示空状态（插图 + 一句话说明），不只显示 "暂无数据"。

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(qc: QueryClient, node: ReactNode) {
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

describe('移动端空状态', () => {
  it('待办：没有需要处理的审批', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.app.list'], [{ key: 'crm', name: 'CRM', status: 'active' }])
    // 我的待办来自服务端汇总的统一待办（platform.todo.list，ADR-092）
    qc.setQueryData(['todo', 'mobile', 'tasks', null], { pages: [{ items: [] }], pageParams: [undefined] })
    const html = await renderHtml(wrap(qc, <TodoPage />))
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('没有需要你处理的审批')
    expect(html).toContain('待我审批')
  })

  it('通知：暂时没有通知', async () => {
    const qc = new QueryClient()
    qc.setQueryData([NOTIFICATION_KEY, 'mobile', 'all', false], {
      pages: [{ items: [], unreadCount: 0 }],
      pageParams: [undefined],
    })
    const html = await renderHtml(wrap(qc, <NotificationsPage />))
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('暂时没有通知')
    expect(html).not.toContain('暂无数据')
  })
  it('委托的待办显示原审批人姓名；"全部已读" 按当前类别的未读数显示', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.app.list'], [{ key: 'crm', name: 'CRM', status: 'active' }])
    qc.setQueryData(['platform.org.tree', 'members'], {
      departments: [
        { id: 'd1', name: '总部', parentId: null, depth: 0, members: [{ id: 'u9', displayName: '王经理' }] },
      ],
    })
    const item = {
      id: 't1',
      source: 'approval',
      status: 'open',
      title: '采购申请',
      app: 'crm',
      appName: 'CRM',
      delegatedFrom: 'u9',
      createdAt: '2026-12-12T00:00:00Z',
    }
    qc.setQueryData(['todo', 'mobile', 'tasks', null], { pages: [{ items: [item] }], pageParams: [undefined] })
    expect(await renderHtml(wrap(qc, <TodoPage />))).toContain('代 王经理 处理')

    const nq = new QueryClient()
    nq.setQueryData([NOTIFICATION_KEY, 'mobile', 'all', false], {
      pages: [{ items: [], unreadCount: 5 }],
      pageParams: [undefined],
    })
    nq.setQueryData(['platform.notification.count'], { unread: 0, byKind: {} })
    expect(await renderHtml(wrap(nq, <NotificationsPage />))).not.toContain('全部已读')
    nq.setQueryData(['platform.notification.count'], { unread: 2, byKind: { sla: 2 } })
    expect(await renderHtml(wrap(nq, <NotificationsPage />))).toContain('全部已读')
  })
})
