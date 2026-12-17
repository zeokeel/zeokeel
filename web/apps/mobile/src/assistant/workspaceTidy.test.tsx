import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileFilesPage } from './MobileFilesPage.tsx'
import { MobileProcessFold } from './MobileWorkspaceTidy.tsx'

// 手机端工作区整理（ADR-359～362）：默认隐藏助理过程文件、显示全部、一次性整理提示、对话里过程文件折叠。

const wrap = (qc: QueryClient, node: React.ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

const file = (over: Record<string, unknown> = {}) => ({
  path: 'outputs/月报.xlsx',
  name: '月报.xlsx',
  bytes: 2048,
  mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
  modifiedAt: '2026-12-15T08:00:00Z',
  previewable: true,
  source: 'workspace',
  ...over,
})

const render = (data: Record<string, unknown>, lng = 'zh-CN') => {
  const qc = new QueryClient()
  qc.setQueryData(['platform.assistant.file.list', 'mobile'], data)
  return renderHtml(wrap(qc, <MobileFilesPage />), lng)
}

describe('手机端我的文件：助理过程文件', () => {
  it('有隐藏的过程文件：说明并给"显示全部"', async () => {
    const html = await render({ items: [file()], workspace: { available: true }, hiddenCount: 3 })
    expect(html).toContain('data-zk="m-files-process-bar"')
    expect(html).toContain('已隐藏 3 个助理过程文件')
    expect(html).toContain('data-action="m-files-show-all"')
  })
  it('没有过程文件：不出现', async () => {
    const html = await render({ items: [file()], workspace: { available: true }, hiddenCount: 0 })
    expect(html).not.toContain('m-files-process-bar')
  })
  it('全部是过程文件：不显示"还没有文件"空态，只给显示全部', async () => {
    const html = await render({ items: [], workspace: { available: true }, hiddenCount: 2 })
    expect(html).toContain('data-action="m-files-show-all"')
    expect(html).not.toContain('还没有文件')
  })
  it('升级后一次性整理提示', async () => {
    const html = await render({ items: [file()], workspace: { available: true }, hiddenCount: 4, legacyHiddenCount: 4 })
    expect(html).toContain('data-zk="m-files-tidy-hint"')
    expect(html).toContain('没有删除')
  })
  it('英文', async () => {
    const html = await render({ items: [file()], workspace: { available: true }, hiddenCount: 3 }, 'en-US')
    expect(html).toContain('3 assistant working files hidden')
  })
})

describe('手机端对话：过程文件折叠成一行', () => {
  it('显示"另有 N 个过程文件"', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(wrap(qc, <MobileProcessFold taskId="t1" count={2} />))
    expect(html).toContain('data-action="m-task-files-process"')
    expect(html).toContain('另有 2 个过程文件')
  })
  it('没有时不渲染', async () => {
    const qc = new QueryClient()
    expect(await renderHtml(wrap(qc, <MobileProcessFold taskId="t1" count={0} />))).toBe('')
  })
})
