import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileRefButtons, MobileRefChips } from './MobileRefs.tsx'

const wrap = (node: ReactNode) => (
  <QueryClientProvider client={new QueryClient()}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

// 手机端输入框引用（ADR-346）：@ 与 # 按钮、已选标签
describe('MobileRefs', () => {
  it('@ 与 # 按钮有业务化的无障碍名称', async () => {
    const html = await renderHtml(wrap(<MobileRefButtons onOpen={() => {}} />))
    expect(html).toContain('data-action="m-ref-at"')
    expect(html).toContain('data-action="m-ref-hash"')
    expect(html).toContain('引用应用或记录')
    expect(html).toContain('引用文件')
  })
  it('标签：显示名称并可移除；没有引用时不渲染', async () => {
    const html = await renderHtml(
      wrap(<MobileRefChips refs={[{ type: 'file', path: 'uploads/a.docx', label: 'a.docx' }]} onRemove={() => {}} />),
    )
    expect(html).toContain('data-zk="m-ref-chips"')
    expect(html).toContain('a.docx')
    expect(html).toContain('移除 a.docx')
    expect(await renderHtml(wrap(<MobileRefChips refs={[]} onRemove={() => {}} />))).not.toContain('m-ref-chips')
  })
})
