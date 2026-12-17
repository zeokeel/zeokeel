import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, WECHAT_KEY } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ConnectorsPage } from './ConnectorsPage.tsx'
import { CONNECTORS_KEY } from './connectors.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(caps: string[], servers: unknown[] = []) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData(['capabilities', ''], new Set(caps))
  qc.setQueryData(CONNECTORS_KEY, { customAllowed: true, items: [] })
  qc.setQueryData(WECHAT_KEY, { available: false, binding: null })
  qc.setQueryData(['platform.federation.mine.list'], { allowed: true, max: 20, servers })
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <ConnectorsPage />
      </RendererProvider>
    </QueryClientProvider>
  )
}

// 连接器页按能力显示分组：没有连接器能力时不显示 "助理能去办事的地方"，没有自定义连接能力时不显示 "自定义连接"
describe('ConnectorsPage 分组', () => {
  it('两种能力都有：三组都在', async () => {
    const html = await renderHtml(wrap(['platform.connector.mine', 'platform.federation.mine.list']))
    expect(html).toContain('data-zk="connectors-group-find"')
    expect(html).toContain('data-zk="connectors-group-work"')
    expect(html).toContain('data-zk="connectors-group-custom"')
  })
  it('只有自定义连接能力：不显示连接器组', async () => {
    const html = await renderHtml(wrap(['platform.federation.mine.list']))
    expect(html).not.toContain('data-zk="connectors-group-work"')
    expect(html).toContain('data-zk="connectors-group-custom"')
  })
  it('只有连接器能力：不显示自定义连接组', async () => {
    const html = await renderHtml(wrap(['platform.connector.mine']))
    expect(html).toContain('data-zk="connectors-group-work"')
    expect(html).not.toContain('data-zk="connectors-group-custom"')
  })
  it('自定义连接为空：用 "自定义连接" 的说法，不再说 "MCP 连接"', async () => {
    const html = await renderHtml(wrap(['platform.connector.mine', 'platform.federation.mine.list']))
    expect(html).toContain('还没有自定义连接')
    expect(html).not.toContain('还没有添加 MCP 连接')
  })
})
