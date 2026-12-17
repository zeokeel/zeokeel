import type { TodoItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { TodoList, todoHref } from './TodoList.tsx'

const now = Date.parse('2026-12-10T08:00:00Z')
const base: TodoItem = {
  id: 't1',
  source: 'approval',
  app: 'crm',
  appName: '客户管理',
  env: 'prod',
  system: null,
  refId: 'task-1',
  title: '大额商机审批',
  summary: '华东区服务器采购',
  link: { app: 'crm', object: 'approval', id: 'inst-1' },
  url: null,
  status: 'open',
  dueAt: null,
  delegatedFrom: null,
  createdAt: '2026-12-10T07:00:00Z',
  updatedAt: '2026-12-10T07:00:00Z',
  doneAt: null,
}
const ext: TodoItem = {
  ...base,
  id: 't2',
  source: 'external',
  app: null,
  appName: null,
  system: 'erp',
  title: '采购订单待确认',
  summary: null,
  link: null,
  url: 'https://erp.example.com/po/1',
  dueAt: '2026-12-10T06:00:00Z',
}

describe('todoHref', () => {
  it('审批与抄送进入应用站点审批页（测试版走 /t/）', () => {
    expect(todoHref(base)).toEqual({ kind: 'internal', path: '/a/crm/approvals?instance=inst-1' })
    expect(todoHref({ ...base, source: 'cc', env: 'test' })).toEqual({
      kind: 'internal',
      path: '/t/crm/approvals?instance=inst-1',
    })
  })
  it('外部待办在新窗口打开 http(s) 地址，其他协议不打开', () => {
    expect(todoHref(ext)).toEqual({ kind: 'external', url: 'https://erp.example.com/po/1' })
    expect(todoHref({ ...ext, url: 'javascript:alert(1)' })).toBeNull()
  })
})

describe('TodoList', () => {
  it('审批行：应用名 · 摘要；抄送、测试版、委托标签；外部行新窗口打开并可标记完成', async () => {
    const html = await renderHtml(
      <TodoList
        now={now}
        items={[{ ...base, delegatedFrom: 'u9' }, { ...base, id: 't3', source: 'cc', env: 'test' }, ext]}
        apps={[{ key: 'crm', name: '客户管理' }]}
        onDismiss={() => {}}
      />,
    )
    expect(html).toContain('href="/a/crm/approvals?instance=inst-1"')
    expect(html).toContain('客户管理 · 华东区服务器采购')
    expect(html).toContain('抄送')
    expect(html).toContain('委托')
    expect(html).toContain('data-zk="env-badge"')
    expect(html).toContain('href="https://erp.example.com/po/1"')
    expect(html).toContain('target="_blank"')
    expect(html).toContain('rel="noopener noreferrer"')
    expect(html).toContain('外部系统 · erp')
    expect(html).toContain('已超时')
    expect(html.match(/data-action="dismiss"/g)?.length).toBe(1)
  })
  it('委托的待办显示原审批人姓名', async () => {
    const html = await renderHtml(
      <TodoList
        now={now}
        items={[{ ...base, delegatedFrom: 'u9' }]}
        apps={[{ key: 'crm', name: '客户管理' }]}
        userName={(id) => (id === 'u9' ? '王经理' : '')}
        onDismiss={() => {}}
      />,
    )
    expect(html).toContain('代 王经理 处理')
  })
  it('已处理的外部待办不能再标记完成', async () => {
    const html = await renderHtml(
      <TodoList now={now} items={[{ ...ext, status: 'done' }]} apps={[]} onDismiss={() => {}} />,
    )
    expect(html).not.toContain('data-action="dismiss"')
    expect(html).not.toContain('已超时')
  })
})

describe('todoFilters', () => {
  it('默认待处理、全部来源；非法值回到默认', async () => {
    const { todoFilters } = await import('./TodoCenterPage.tsx')
    expect(todoFilters(new URLSearchParams(''))).toEqual({ status: 'open', source: 'all' })
    expect(todoFilters(new URLSearchParams('status=done&source=external'))).toEqual({
      status: 'done',
      source: 'external',
    })
    expect(todoFilters(new URLSearchParams('status=x&source=y'))).toEqual({ status: 'open', source: 'all' })
  })
})

describe('待办中心入口', () => {
  it('侧边栏主导航有 "我的待办"（/todo）', async () => {
    const { nav } = await import('./routes.tsx')
    expect(nav).toContainEqual(
      expect.objectContaining({ key: 'todo', group: 'main', path: '/todo', label: 'todo.title' }),
    )
  })
})
