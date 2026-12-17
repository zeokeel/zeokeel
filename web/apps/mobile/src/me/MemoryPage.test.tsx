import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { AGENT_MEMORY_KEY, AGENT_PROFILE_KEY, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileMemoryPage } from './MemoryPage.tsx'

const wrap = (qc: QueryClient) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      <MobileMemoryPage />
    </RendererProvider>
  </QueryClientProvider>
)

const profile = (over: Record<string, unknown> = {}) => ({
  name: '',
  avatar: '',
  guidelines: '',
  guidelinesSet: false,
  memoryEnabled: true,
  memoryAuto: true,
  effectiveName: '小舟',
  defaults: { name: '小舟', guidelines: '' },
  orgGuidelines: '',
  memory: { longTerm: 1, daily: 0 },
  ...over,
})

// 移动端 "我的" → 助理记得什么（ADR-345）
describe('MobileMemoryPage', () => {
  it('列出记忆（类别、来源、内容），可编辑删除；有记忆时提供全部清除；自动记忆开关', async () => {
    const qc = new QueryClient()
    qc.setQueryData(AGENT_PROFILE_KEY, profile())
    qc.setQueryData([...AGENT_MEMORY_KEY, 'm', 'all', ''], {
      items: [
        {
          id: 'm1',
          kind: 'fact',
          content: '我负责华东区',
          source: 'conversation',
          createdAt: '2026-12-15T01:00:00Z',
          updatedAt: '2026-12-15T01:00:00Z',
        },
      ],
      total: 1,
    })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('data-zk="m-memory"')
    expect(html).toContain('我负责华东区')
    expect(html).toContain('对话中记住')
    expect(html).toContain('data-action="m-memory-edit"')
    expect(html).toContain('data-action="m-memory-delete"')
    expect(html).toContain('data-action="m-memory-clear"')
    expect(html).toContain('自动记忆')
  })

  it('工作日志里的旧回答不显示 Markdown 记号（U7，ADR-367）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(AGENT_PROFILE_KEY, profile({ memory: { longTerm: 0, daily: 1 } }))
    qc.setQueryData([...AGENT_MEMORY_KEY, 'm', 'all', ''], {
      items: [
        {
          id: 'd1',
          kind: 'daily',
          day: '2026-12-16',
          content: '00:46 水果 → ## 水果对比 | 名称 | 颜色 | **甜**',
          source: 'conversation',
          createdAt: '2026-12-16T00:46:00Z',
          updatedAt: '2026-12-16T00:46:00Z',
        },
      ],
      total: 1,
    })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('00:46 水果 → 水果对比 名称 颜色 甜')
    expect(html).not.toContain('## 水果对比')
  })

  it('没有任何记忆：空态说明，不显示全部清除（B10）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(AGENT_PROFILE_KEY, profile({ memory: { longTerm: 0, daily: 0 } }))
    qc.setQueryData([...AGENT_MEMORY_KEY, 'm', 'all', ''], { items: [], total: 0 })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('助理还没有记住什么')
    expect(html).not.toContain('m-memory-clear')
  })

  it('记忆功能关闭：提示并可一键开启', async () => {
    const qc = new QueryClient()
    qc.setQueryData(AGENT_PROFILE_KEY, profile({ memoryEnabled: false }))
    qc.setQueryData([...AGENT_MEMORY_KEY, 'm', 'all', ''], { items: [], total: 0 })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('记忆功能已关闭')
    expect(html).toContain('data-action="m-memory-on"')
  })
})
