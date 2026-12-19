import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileAssistantPage } from './AssistantPages.tsx'
import { MobileFilesPage } from './MobileFilesPage.tsx'

const wrap = (qc: QueryClient, node: React.ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

const file = {
  path: 'reports/合同.pdf',
  name: '合同.pdf',
  bytes: 30 << 20,
  mime: 'application/pdf',
  modifiedAt: '2026-12-15T08:00:00Z',
  previewable: true,
  source: 'workspace',
}

describe('手机端 "我的文件"（/m/assistant/files，ADR-301）', () => {
  it('列出文件（含大小），点按出操作面板', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.file.list', 'mobile'], { items: [file], workspace: { available: true } })
    const html = await renderHtml(wrap(qc, <MobileFilesPage />))
    expect(html).toContain('data-zk="m-files"')
    expect(html).toContain('合同.pdf')
    expect(html).toContain('30.0 MB')
    expect(html).not.toContain('m-files-degraded')
    // 助理电脑可用时有 "新建文件夹"（ADR-481）
    expect(html).toContain('data-action="m-files-mkdir"')
  })
  it('助理电脑未开启：提示降级；空列表显示引导', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.file.list', 'mobile'], { items: [], workspace: { available: false } })
    const html = await renderHtml(wrap(qc, <MobileFilesPage />))
    expect(html).toContain('m-files-degraded')
    expect(html).toContain('还没有文件')
  })
  it('助理首页有 "我的文件" 入口', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.conversation.list'], { items: [] })
    const html = await renderHtml(wrap(qc, <MobileAssistantPage />))
    expect(html).toContain('data-action="m-assistant-files"')
    expect(html).toContain('我的文件')
  })
})
