import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { PersonalMcpAdminCard } from './PersonalMcpAdminCard.tsx'

// 连接器目录页的"自定义连接"总开关（ADR-386）：员工入口已并入「连接器」页，文案不能再指向旧的"我的 MCP 连接"（r7 走查）。
describe('PersonalMcpAdminCard', () => {
  it('开启时说明员工在「连接器」页添加自定义连接', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.federation.personal.get'], { allowed: true, servers: 0, users: 0, enabled: 0 })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
          <App>
            <PersonalMcpAdminCard />
          </App>
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('「连接器」')
    expect(html).not.toContain('我的 MCP 连接')
    // 375 宽时文字列被统计数字挤成一字一行（r7 走查）：文字列要有最小宽度，放不下时统计换到下一行
    expect(html).toMatch(/data-zk="personal-mcp-text"[^>]*min-width:\s*(2[0-9]{2}|1[6-9][0-9])px/)
  })
})
