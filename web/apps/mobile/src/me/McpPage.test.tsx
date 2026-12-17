import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MOBILE_MCP_KEY, MobileMcpPage } from './McpPage.tsx'

const server = (o: Record<string, unknown> = {}) => ({
  id: 'm1',
  title: '公司 Wiki',
  url: 'https://wiki.example.com/mcp',
  transport: 'streamable',
  enabled: true,
  authSet: true,
  headerNames: [],
  toolPrefix: 'wiki',
  toolCount: 3,
  tools: [],
  lastError: null,
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...o,
})
async function render(data: unknown) {
  const qc = new QueryClient()
  qc.setQueryData(MOBILE_MCP_KEY, data)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
        <MobileMcpPage />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

// 手机端 "我的 MCP 连接"（U14，ADR-370）：查看与开关；添加、修改在电脑上
describe('MobileMcpPage', () => {
  it('列出连接：名称、地址、工具数、开关；有问题的连接写明原因去处', async () => {
    const html = await render({
      allowed: true,
      max: 5,
      servers: [server(), server({ id: 'm2', title: '工单', enabled: false, lastError: 'context deadline exceeded' })],
    })
    expect(html).toContain('data-zk="m-mcp"')
    expect((html.match(/data-zk="m-mcp-row"/g) ?? []).length).toBe(2)
    expect(html).toContain('公司 Wiki')
    expect(html).toContain('wiki.example.com')
    expect(html).toContain('3 个工具')
    expect((html.match(/data-action="m-mcp-toggle"/g) ?? []).length).toBe(2)
    expect(html).toContain('连接有问题')
    expect(html).not.toContain('context deadline exceeded')
    expect(html).toContain('电脑')
  })
  it('空状态', async () => {
    const html = await render({ allowed: true, max: 5, servers: [] })
    // 并入"连接器"后统一叫"自定义连接"（r7 走查）
    expect(html).toContain('还没有自定义连接')
    expect(html).toContain('自定义连接')
    expect(html).not.toContain('我的 MCP 连接')
  })
  it('管理员没有开放：说明原因，已有连接不能再打开', async () => {
    const html = await render({ allowed: false, max: 5, servers: [server({ enabled: false })] })
    expect(html).toContain('管理员暂未开放')
    expect(html).toMatch(
      /data-action="m-mcp-toggle"[^>]*disabled|disabled[^>]*data-action="m-mcp-toggle"|adm-switch-disabled/,
    )
  })
})
