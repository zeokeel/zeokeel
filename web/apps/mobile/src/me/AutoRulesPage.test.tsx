import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { AUTO_RULES_KEY, MobileAutoRulesPage } from './AutoRulesPage.tsx'

const wrap = (qc: QueryClient) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      <MobileAutoRulesPage />
    </RendererProvider>
  </QueryClientProvider>
)

// 移动端 "我的" → 助理自动执行规则：查看与撤销（ADR-264、ADR-290）
describe('MobileAutoRulesPage', () => {
  it('列出规则（范围、包括的操作、有效期、执行次数），每条可撤销；不显示能力 ID', async () => {
    const qc = new QueryClient()
    qc.setQueryData(AUTO_RULES_KEY, {
      policy: { enabled: true, maxRisk: 'medium' },
      items: [
        {
          id: 'r1',
          scope: 'object',
          label: '客户关系管理 · 客户',
          covers: ['新建客户', '修改客户'],
          expiresAt: '2027-03-15T00:00:00Z',
          useCount: 3,
        },
      ],
    })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('data-zk="m-auto-rules"')
    expect(html).toContain('客户关系管理 · 客户')
    expect(html).toContain('新建客户、修改客户')
    expect(html).toContain('已自动执行 3 次')
    expect(html).toContain('data-action="m-auto-rule-revoke"')
    expect(html).not.toMatch(/crm\.customer/)
  })

  it('没有规则：空状态说明从确认卡设置；管理员关闭时说明已停用', async () => {
    const qc = new QueryClient()
    qc.setQueryData(AUTO_RULES_KEY, { policy: { enabled: false, maxRisk: 'low' }, items: [] })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('还没有自动执行规则')
    expect(html).toContain('管理员已关闭')
  })
})
