import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { FileCard, type useFileActions } from './ThreadView.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(node: ReactNode) {
  return (
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>
  )
}

const actions = {
  busy: undefined,
  download: async () => {},
  open: async () => {},
  modal: null,
  saveToRecord: () => {},
} as unknown as ReturnType<typeof useFileActions>

const file = {
  path: 'reports/合同.pdf',
  name: '合同.pdf',
  bytes: 30 << 20,
  mime: 'application/pdf',
  modifiedAt: '2026-12-15T08:00:00Z',
  previewable: true,
  source: 'workspace',
}

describe('对话文件卡（ADR-299、301）', () => {
  it('工作区文件：超过 20 MB 也可下载，并有 "保存到…"', async () => {
    const html = await renderHtml(wrap(<FileCard file={file} actions={actions} canRead />))
    expect(html).toContain('data-action="assistant-file-download"')
    expect(html).toContain('data-action="assistant-file-save-to"')
    expect(html).toContain('保存到…')
    expect(html).toContain('30 MB')
  })
  it('助理电脑未启用或应用附件：不显示 "保存到…"', async () => {
    const off = await renderHtml(wrap(<FileCard file={file} actions={actions} canRead={false} />))
    expect(off).not.toContain('assistant-file-save-to')
    const appFile = await renderHtml(
      wrap(
        <FileCard
          file={{ ...file, source: 'artifact', appFile: { app: 'crm', fileId: 'f1' } }}
          actions={actions}
          canRead
        />,
      ),
    )
    expect(appFile).not.toContain('assistant-file-save-to')
    expect(appFile).toContain('assistant-file-download')
  })
})
