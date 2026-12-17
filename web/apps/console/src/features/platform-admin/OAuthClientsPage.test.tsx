import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { OAuthClientsPage } from './OAuthClientsPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

describe('OAuth 客户端列表', () => {
  it('时间格式化、认证方式用业务文案、状态列有值、页面有说明', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.oauth.client.list'], {
      items: [
        {
          id: 'c1',
          name: '控制台',
          kind: 'first_party',
          tokenEndpointAuthMethod: 'none',
          createdAt: '2026-12-11T12:07:55.51377+08:00',
          status: 'active',
        },
        {
          id: 'c2',
          name: '对账服务',
          kind: 'service',
          tokenEndpointAuthMethod: 'private_key_jwt',
          createdAt: '2026-12-11T12:07:55+08:00',
          status: 'revoked',
        },
      ],
    })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <OAuthClientsPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).not.toContain('2026-12-11T12:07:55')
    expect(html).toContain('2026')
    // 统一的绝对时间：年月日两位数 + 到分钟（ADR-126）
    expect(html).toMatch(/2026\/12\/1[01] \d{2}:07</)
    expect(html).not.toContain('>none<')
    expect(html).toContain('无需密钥')
    expect(html).toContain('密钥对签名')
    // 认证方式列内容不折行
    expect(html).toMatch(/data-zk="oauth-auth-method"[^>]*style="[^"]*white-space:nowrap/)
    expect(html).toContain('正常')
    expect(html).toContain('已吊销')
    expect(html).toContain('接入平台')
  })

  it('页首显示 AI 客户端接入地址：取 platform.deployment.info 的 publicUrl（ADR-105）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.oauth.client.list'], { items: [] })
    qc.setQueryData(['platform.deployment.info'], { envLabel: '', envColor: '', publicUrl: 'https://paas.example.com' })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <OAuthClientsPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('data-zk="mcp-admin"')
    expect(html).toContain('https://paas.example.com/mcp<')
    expect(html).toContain('https://paas.example.com/mcp/platform')
  })
})
