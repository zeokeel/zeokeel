import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type ApiClient, errorFromResponse } from '@zeokeel/api-client'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import type { UiManifest } from './manifest.ts'
import { ObjectDetailPage, ObjectListPage, RendererProvider, ViewPage } from './pages.tsx'
import { render } from './testing.tsx'

const manifest: UiManifest = {
  objects: {
    opp: {
      title: '商机',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称', 'x-zeokeel-id': 'fld_name' },
          stage: { type: 'string', title: '阶段', enum: ['a', 'b'], 'x-zeokeel-id': 'fld_stage' },
        },
      },
    },
  },
  views: {
    sales: {
      title: '销售概览',
      spec: {
        object: 'opp',
        type: 'dashboard',
        dashboard: {
          widgets: [{ type: 'metric', title: '商机数', aggregate: { metrics: [{ fn: 'count', as: 'n' }] } }],
        },
      },
    },
    list: { title: '商机列表', spec: { object: 'opp', type: 'table' } },
    open: { title: '进行中', spec: { object: 'opp', type: 'table', filter: { field: 'stage', op: 'ne', value: 'b' } } },
  },
  savedViews: [
    {
      id: 'sv1',
      object: 'opp',
      name: '只看名称',
      spec: { columns: [{ field: 'fld_stage' }, { field: 'fld_gone' }] },
      isDefault: true,
    },
    { id: 'sv2', object: 'opp', baseView: 'list', name: '列表视图的', spec: {}, isDefault: false },
    {
      id: 'sv3',
      object: 'opp',
      baseView: 'open',
      name: '名称含甲',
      spec: { filter: { field: 'fld_name', op: 'contains', value: '甲' }, sort: [{ field: 'fld_name', desc: true }] },
      isDefault: true,
    },
  ],
}

const client = {
  call: async () => ({ items: [], hasMore: false }),
  capabilities: async () => [],
} as unknown as ApiClient

function wrap(node: ReactNode, setup?: (qc: QueryClient) => void) {
  const qc = new QueryClient()
  qc.setQueryData(['manifest', 'crm'], manifest)
  qc.setQueryData(['capabilities', 'crm'], new Set<string>())
  setup?.(qc)
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={client}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

describe('列表加载失败（ADR-130）', () => {
  it('接口 500 时只显示错误与重试，不同时显示 "还没有商机 · 新建商机"', async () => {
    const err = errorFromResponse(500, { code: 'internal', message: 'column t.kind does not exist' }, 'r-9')
    const html = await render(
      wrap(<ObjectListPage app="crm" object="opp" onCreate={() => {}} />, (qc) => {
        // 服务端渲染不发起请求：挂载时不重新获取，直接呈现缓存中的错误状态
        qc.setDefaultOptions({ queries: { retryOnMount: false } })
        qc.getQueryCache()
          .build(qc, { queryKey: ['query', 'crm', 'opp', 'default', undefined, [], ['stage'], 50] })
          .setState({ status: 'error', error: err, fetchStatus: 'idle', errorUpdatedAt: 1 })
      }),
    )
    expect(html).toContain('平台内部错误，已记录，编号 r-9')
    expect(html).toContain('data-action="retry"')
    expect(html).not.toContain('还没有商机')
    expect(html).not.toContain('data-action="empty-create"')
    expect(html).not.toContain('column t.kind')
    // 错误只显示一处（不再在表格上方另起一条红色提示）
    expect(html.match(/平台内部错误/g)?.length).toBe(1)
  })
})

describe('列表页头与空状态（ADR-140）', () => {
  it('没有记录时 "新建商机" 只在页头出现一次；导入 / 导出 / 最近删除收进 "更多"', async () => {
    const html = await render(
      wrap(<ObjectListPage app="crm" object="opp" onCreate={() => {}} />, (qc) => {
        qc.setQueryData(['capabilities', 'crm'], new Set(['crm.opp.create', 'crm.opp.export', 'crm.opp.query']))
        qc.setQueryData(['query', 'crm', 'opp', 'default', undefined, [], ['stage'], 50], {
          pages: [{ items: [], hasMore: false }],
          pageParams: [undefined],
        })
      }),
    )
    expect(html).toContain('还没有商机')
    expect(html.match(/data-action="create"/g)?.length).toBe(1)
    expect(html).not.toContain('data-action="empty-create"')
    expect(html).toContain('data-action="list-more"')
    expect(html).not.toContain('data-action="export"')
    expect(html.match(/ant-btn-primary/g)?.length).toBe(1)
  })

  it('列表布局与管理列表一致：页头在卡片外，工具栏与表格在同一张卡片里（第 12.10.4 节，ADR-480）', async () => {
    const html = await render(
      wrap(<ObjectListPage app="crm" object="opp" onCreate={() => {}} />, (qc) => {
        qc.setQueryData(['capabilities', 'crm'], new Set(['crm.opp.create', 'crm.opp.query']))
        qc.setQueryData(['query', 'crm', 'opp', 'default', undefined, [], ['stage'], 50], {
          pages: [{ items: [], hasMore: false }],
          pageParams: [undefined],
        })
      }),
    )
    const card = html.indexOf('data-zk="list-card"')
    expect(card).toBeGreaterThan(html.indexOf('data-action="create"'))
    expect(html.indexOf('data-zk="table-toolbar"')).toBeGreaterThan(card)
    expect(html.slice(card - 200, card + 200)).toMatch(/class="ant-card\b/)
  })
})

describe('视图 / 对象不存在（ADR-132）', () => {
  it('不拼接内部标识，给出回到应用首页的入口', async () => {
    const html = await render(wrap(<ViewPage app="crm" view="no_such_view" />))
    expect(html).not.toContain('no_such_view')
    expect(html).toContain('页面不存在或你没有访问权限')
    expect(html).toContain('回到应用首页')
    expect(html).toContain('href="/a/crm"')
  })
  it('对象不存在同样不显示对象名', async () => {
    const html = await render(wrap(<ObjectListPage app="crm" object="no_such_obj" />))
    expect(html).not.toContain('no_such_obj')
    expect(html).toContain('数据不存在或你没有访问权限')
  })
})

describe('记录加载失败（ADR-130）', () => {
  it('记录不存在：说明原因并给出返回列表，不提供重试', async () => {
    const err = errorFromResponse(404, { code: 'not_found', message: '记录不存在', retryable: false })
    const html = await render(
      wrap(<ObjectDetailPage app="crm" object="opp" id="r404" listHref="/a/crm/objects/opp" />, (qc) => {
        qc.setDefaultOptions({ queries: { retryOnMount: false } })
        qc.getQueryCache()
          .build(qc, { queryKey: ['get', 'crm', 'opp', 'r404'] })
          .setState({ status: 'error', error: err, fetchStatus: 'idle', errorUpdatedAt: 1 })
      }),
    )
    expect(html).toContain('记录不存在')
    expect(html).toContain('返回列表')
    expect(html).toContain('href="/a/crm/objects/opp"')
    expect(html).not.toContain('data-action="retry"')
  })
})

describe('ViewPage：dashboard', () => {
  it('type = dashboard 的视图渲染仪表盘', async () => {
    const html = await render(wrap(<ViewPage app="crm" view="sales" />))
    expect(html).toContain('销售概览')
    expect(html).toContain('data-widget="metric"')
    expect(html).not.toContain('暂不支持')
  })
})

describe('表格接入保存的视图', () => {
  it('对象默认列表显示保存的视图工具条，并应用默认视图（列设置、失效提示）', async () => {
    // 默认视图的列设置只保留 "阶段"：表格按 fields = [stage] 查询（查询键中的列）
    const html = await render(
      wrap(<ObjectListPage app="crm" object="opp" />, (qc) =>
        qc.setQueryData(['query', 'crm', 'opp', 'default', undefined, [], ['stage'], 50], {
          pages: [{ items: [{ id: 'r1', name: '甲', stage: 'a' }], hasMore: false }],
          pageParams: [undefined],
        }),
      ),
    )
    expect(html).toContain('aria-label="视图"')
    expect(html).toContain('只看名称')
    expect(html).toContain('部分条件已失效')
    expect(html).toContain('阶段')
    expect(html).not.toContain('甲')
  })
  it('View(table) 只列出基于该视图的保存的视图', async () => {
    const html = await render(wrap(<ViewPage app="crm" view="list" />))
    expect(html).toContain('aria-label="视图"')
    expect(html).not.toContain('只看名称')
    expect(html).not.toContain('部分条件已失效')
  })
  it('保存的过滤与视图的默认过滤用 and 合并，排序取保存的视图', async () => {
    const filter = {
      and: [
        { field: 'stage', op: 'ne', value: 'b' },
        { field: 'name', op: 'contains', value: '甲' },
      ],
    }
    const html = await render(
      wrap(<ViewPage app="crm" view="open" />, (qc) =>
        qc.setQueryData(
          ['query', 'crm', 'opp', 'view', filter, [{ field: 'name', dir: 'desc' }], ['name', 'stage'], 50],
          {
            pages: [{ items: [{ id: 'r1', name: '甲乙丙', stage: 'a' }], hasMore: false }],
            pageParams: [undefined],
          },
        ),
      ),
    )
    expect(html).toContain('名称含甲')
    expect(html).toContain('甲乙丙')
  })
})
