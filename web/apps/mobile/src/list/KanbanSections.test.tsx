import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider, type UiManifest } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { KanbanSections } from './KanbanSections.tsx'
import { kanbanCountRequest, kanbanGroups, listRequest } from './model.ts'

const m: UiManifest = {
  objects: {
    asset: {
      title: '资产',
      titleField: 'name',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          status: {
            type: 'string',
            title: '状态',
            oneOf: [
              { const: 'idle', title: '闲置' },
              { const: 'repair', title: '维修中' },
            ],
          },
        },
      },
      stateMachine: { field: 'status', transitions: [] },
    },
  },
  views: { board: { title: '资产看板', spec: { object: 'asset', type: 'kanban' } } },
}
const view = m.views?.board

describe('KanbanSections（移动端看板：按分组字段分段）', () => {
  it('每个分组一个分段标题（含记录数），记录卡片在所属分段下；空分组折叠，只显示 "0 条"', async () => {
    const qc = new QueryClient()
    const groups = kanbanGroups(m, view)
    if (!groups) throw new Error('应有分组')
    const count = kanbanCountRequest({ app: 'am', m, object: 'asset', view })
    qc.setQueryData(['aggregate', 'am', 'asset', 'mobile-kanban', count.args], {
      items: [{ status: 'idle', n: 27 }],
    })
    const idle = listRequest({ app: 'am', m, object: 'asset', view, group: { field: 'status', value: 'idle' } })
    qc.setQueryData(['query', 'am', 'mobile-kanban', idle.args], {
      pages: [{ items: [{ id: 'r1', name: '笔记本 A', status: 'idle' }], hasMore: true, nextCursor: 'c' }],
      pageParams: [undefined],
    })
    const repair = listRequest({ app: 'am', m, object: 'asset', view, group: { field: 'status', value: 'repair' } })
    qc.setQueryData(['query', 'am', 'mobile-kanban', repair.args], {
      pages: [{ items: [], hasMore: false }],
      pageParams: [undefined],
    })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient()}>
          <KanbanSections app="am" m={m} object="asset" view={view} groups={groups} canCount onOpen={() => {}} />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('闲置')
    expect(html).toContain('27 条')
    expect(html).toContain('维修中')
    expect(html.indexOf('笔记本 A')).toBeGreaterThan(html.indexOf('闲置'))
    expect(html.indexOf('笔记本 A')).toBeLessThan(html.indexOf('维修中'))
    expect(html).toContain('加载更多')
    expect(html).not.toContain('该分组没有记录')
    expect(html).toMatch(/data-group="repair"[^>]*data-empty="true"/)
    expect(html).toMatch(/data-group="idle"[^>]*data-empty="false"/)
    // 空分组默认折叠：只有有记录的分组展开
    expect(html.match(/adm-collapse-panel-content-active/g)).toHaveLength(1)
  })

  const render = (qc: QueryClient, canCount: boolean) => {
    const groups = kanbanGroups(m, view)
    if (!groups) throw new Error('应有分组')
    return renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient()}>
          <KanbanSections
            app="am"
            m={m}
            object="asset"
            view={view}
            groups={groups}
            canCount={canCount}
            onOpen={() => {}}
          />
        </RendererProvider>
      </QueryClientProvider>,
    )
  }

  it('整板没有记录（各组计数都是 0）时显示整体空状态，不显示分组', async () => {
    const qc = new QueryClient()
    const count = kanbanCountRequest({ app: 'am', m, object: 'asset', view })
    qc.setQueryData(['aggregate', 'am', 'asset', 'mobile-kanban', count.args], { items: [] })
    const html = await render(qc, true)
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('还没有资产')
    expect(html).not.toContain('m-kanban-head')
  })

  it('没有计数能力时空分组只显示简洁占位', async () => {
    const qc = new QueryClient()
    for (const value of ['idle', 'repair']) {
      const r = listRequest({ app: 'am', m, object: 'asset', view, group: { field: 'status', value } })
      qc.setQueryData(['query', 'am', 'mobile-kanban', r.args], {
        pages: [{ items: [], hasMore: false }],
        pageParams: [undefined],
      })
    }
    const html = await render(qc, false)
    expect(html).not.toContain('该分组没有记录')
    expect(html).toContain('data-group-list="repair"')
    expect(html).toContain('暂无')
  })
})
