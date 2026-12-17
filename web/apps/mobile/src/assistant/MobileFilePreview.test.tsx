import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { filePreviewHref, MobileFilePreviewView } from './MobileFilePreview.tsx'

const wrap = (qc: QueryClient, node: React.ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

const meta = {
  path: 'r/周报.md',
  name: '周报.md',
  bytes: 20,
  mime: 'text/markdown',
  modifiedAt: '2026-12-16T00:00:00Z',
}

describe('手机端文件预览（/m/assistant/files/view，ADR-347）', () => {
  it('预览地址带编码后的路径', () => {
    expect(filePreviewHref('r/周报 1.md')).toBe('/assistant/files/view?path=r%2F%E5%91%A8%E6%8A%A5%201.md')
  })
  it('Markdown：标题、下载、导出 Word 与历史版本入口', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.file.preview', 'r/周报.md', '', '', 0], {
      ...meta,
      kind: 'markdown',
      text: '# 周报',
    })
    qc.setQueryData(['platform.assistant.file.versions', 'r/周报.md'], {
      path: 'r/周报.md',
      exists: true,
      items: [{ id: 'v1', bytes: 3, source: 'task', createdAt: '2026-12-16T00:00:00Z', current: true }],
    })
    const html = await renderHtml(wrap(qc, <MobileFilePreviewView path="r/周报.md" />))
    expect(html).toContain('周报.md')
    expect(html).toContain('data-zk="file-preview-markdown"')
    expect(html).toContain('data-action="m-preview-download"')
    expect(html).toContain('data-action="m-preview-export"')
    expect(html).toContain('data-action="m-preview-versions"')
  })
  it('无法预览时给出原因与下载按钮', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.file.preview', 'a.bin', '', '', 0], {
      ...meta,
      path: 'a.bin',
      name: 'a.bin',
      kind: 'unsupported',
    })
    const html = await renderHtml(wrap(qc, <MobileFilePreviewView path="a.bin" />))
    expect(html).toContain('暂不支持在线预览')
    expect(html).not.toContain('data-action="m-preview-export"')
  })
})
