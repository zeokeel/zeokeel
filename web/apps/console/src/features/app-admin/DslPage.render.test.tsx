import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { DslPage } from './DslPage.tsx'

describe('DslPage（整份草稿源文本）', () => {
  it('读取 draft.get 的 source 后显示编辑器与保存 / 校验 / 发布', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['dsl.schema', 'crm'], { schemas: {} })
    qc.setQueryData(['dsl.source', 'crm'], { source: 'kind: Object\n', fromDraft: true })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient({ transport: async () => new Response('{}') })}>
          <Routes>
            <Route path="/apps/:app/admin/dsl" element={<DslPage />} />
          </Routes>
        </RendererProvider>
      </QueryClientProvider>,
      'zh-CN',
      '/apps/crm/admin/dsl',
    )
    expect(html).toContain('data-testid="dsl-editor"')
    expect(html).toContain('data-action="save"')
    expect(html).toContain('data-action="validate"')
    expect(html).toContain('data-action="publish"')
  }, 30_000)
})
