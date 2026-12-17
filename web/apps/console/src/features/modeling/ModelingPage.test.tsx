import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { collectMessages } from '../registry.ts'
import * as pageMessages from './i18n.lazy.ts'
import * as eager from './i18n.ts'
import { ModelingPage } from './ModelingPage.tsx'
import { nav, routes } from './routes.tsx'

const SRC = `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  schema:
    type: object
    properties:
      name: {type: string, title: 客户名称}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: asset, title: 资产}
spec:
  schema:
    type: object
    properties:
      tag: {type: string, title: 资产编号}
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: claim, id: apv_01ABCDEF, title: 领用审批}
spec:
  object: asset
  steps:
    - {name: boss, title: 主管, assignees: [{managerOf: self.owner_id}], mode: single}
`

async function page(cached: boolean, path = '/studio/crm/model', focus?: 'model' | 'flows' | 'pages') {
  const qc = new QueryClient()
  if (cached) {
    qc.setQueryData(['modeling.schema', 'crm'], {})
    qc.setQueryData(['modeling.source', 'crm'], { source: SRC, fromDraft: true })
  }
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient({ transport: async () => new Response('{}') })}>
        <Routes>
          <Route path="/studio/:app/model/:object?" element={<ModelingPage focus="model" />} />
          <Route path="/studio/:app/flows/:name?" element={<ModelingPage focus={focus ?? 'flows'} />} />
          <Route path="/studio/:app/pages" element={<ModelingPage focus="pages" />} />
        </Routes>
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

describe('可视化建模页（第 12.5 节）', () => {
  it('路由在构建工作室 /studio/:app/model（含深链接 /model/:object）、导航在应用管理分组，按 draft.save 能力显示', () => {
    expect(routes[0]).toMatchObject({ id: 'app-admin-modeling', path: 'model/:object?', handle: { frame: 'studio' } })
    expect(nav[0]).toMatchObject({
      key: 'modeling',
      group: 'app-admin',
      path: 'model',
      label: 'modeling.title',
      requires: { capability: '{app}.dsl.draft.save' },
    })
  })

  it('文案：两种语言的 modeling 键一致，并带上设计器文案', () => {
    // 首屏文案（导航标签）+ 页面文案（ADR-215）
    const messages = collectMessages({ eager, page: pageMessages } as never) as unknown as {
      'zh-CN': { modeling: object; designer: { wf: { trigger: string } } }
      'en-US': { modeling: object }
    }
    expect(Object.keys(messages['en-US'].modeling).sort()).toEqual(Object.keys(messages['zh-CN'].modeling).sort())
    expect(messages['zh-CN'].designer.wf.trigger).toBe('触发方式')
  })

  it('数据模型：只列对象与关系图，默认选中第一个对象；有保存 / 校验，没有页内发布（发布在顶部条）', async () => {
    const html = await page(true)
    expect(html).toContain('数据模型')
    expect(html).toContain('对象关系图')
    expect(html).toContain('客户名称')
    expect(html).not.toContain('领用审批')
    expect(html).toContain('data-action="save"')
    expect(html).toContain('data-action="validate"')
    expect(html).not.toContain('data-action="publish"')
  }, 30_000) // 首次加载设计器（xyflow、Monaco）较慢

  it('深链接 /model/:object 选中该对象', async () => {
    const html = await page(true, '/studio/crm/model/asset')
    expect(html).toContain('资产编号')
    expect(html).not.toContain('客户名称')
  })

  it('流程与审批：只列审批与流程，不显示 ID；/flows/:name 选中该审批', async () => {
    const html = await page(true, '/studio/crm/flows/claim')
    expect(html).toContain('流程与审批')
    expect(html).toContain('领用审批')
    expect(html).toContain('主管')
    expect(html).not.toContain('apv_01ABCDEF')
    expect(html).not.toContain('对象关系图')
    expect(html).not.toContain('客户名称')
  })

  it('页面与导航：没有视图时提示新建', async () => {
    const html = await page(true, '/studio/crm/pages')
    expect(html).toContain('页面与导航')
    expect(html).toContain('data-zk="workbench-empty"')
    expect(html).not.toContain('领用审批')
  })

  it('加载中显示骨架屏', async () => {
    expect(await page(false)).toContain('ant-skeleton')
  })
})
