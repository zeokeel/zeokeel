import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { AssistantReadinessPage } from './AssistantReadinessPage.tsx'
import { SUSPENSIONS_KEY, summaryKey } from './aiAdminQueries.ts'
import { READINESS_KEY, type ReadinessOutput } from './readinessLogic.ts'
import { reportRange, summaryArgs } from './usageReportLogic.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const NOW = Date.parse('2026-12-15T08:00:00Z')

afterEach(() => vi.restoreAllMocks())

async function render(readiness: ReadinessOutput, roles = ['platform_admin'], suspended: string[] = []) {
  vi.spyOn(Date, 'now').mockReturnValue(NOW)
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false, staleTime: Infinity } } })
  qc.setQueryData(['platform.org.tree', 'members'], {
    departments: [{ id: 'd1', name: '法务部', members: [{ id: 'u-1', username: 'z', displayName: '张三' }] }],
  })
  qc.setQueryData(['platform.user.me'], { id: 'me-1', platformRoles: roles })
  qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(roles))
  qc.setQueryData(READINESS_KEY, readiness)
  qc.setQueryData(SUSPENSIONS_KEY, { items: suspended.map((userId) => ({ userId, at: '2026-12-10T00:00:00Z' })) })
  qc.setQueryData(summaryKey(summaryArgs({ range: 'month', group: 'user' }, reportRange('month', NOW), 'user', 500)), {
    groupBy: 'user',
    items: [
      { key: 'u-1', calls: 3, inputTokens: 1, outputTokens: 1, cacheReadTokens: 0, cost: 1234.5, currency: 'CNY' },
    ],
    totals: {
      calls: 3,
      inputTokens: 1,
      outputTokens: 1,
      cacheReadTokens: 0,
      costs: [{ currency: 'CNY', cost: 1234.5 }],
    },
    truncated: false,
  })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <AssistantReadinessPage />
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    '/admin/assistant',
  )
}

describe('/admin/assistant 就绪清单（ADR-209）', () => {
  it('有阻塞项：结论「还差 N 项」，每项业务说明 + 去配置；原因原文只在技术详情；不出现能力 ID', async () => {
    const html = await render({
      ready: false,
      billingMode: 'metering',
      items: [
        { key: 'assistant_enabled', status: 'todo', blocking: true, facts: { setting: 'assistant.enabled' } },
        { key: 'model', status: 'todo', blocking: true, facts: {} },
        { key: 'price', status: 'warn', blocking: false, facts: { missingModels: ['qwen-max'] } },
        { key: 'billing', status: 'info', blocking: false, facts: { enabled: false } },
        { key: 'budget', status: 'info', blocking: false, facts: {} },
        {
          key: 'runtime',
          status: 'warn',
          blocking: false,
          facts: { reason: 'userns 不可用：kernel.unprivileged_userns_clone=0' },
        },
        { key: 'browser', status: 'off', blocking: false, facts: {} },
        { key: 'skills', status: 'info', blocking: false, facts: { enabled: 2 } },
        { key: 'mcp', status: 'info', blocking: false, facts: { grants: 0 } },
        { key: 'suspended', status: 'info', blocking: false, facts: { count: 0 } },
      ],
    })
    expect(html).toContain('data-ready="false"')
    expect(html).toContain('还差 2 项，员工暂时无法使用 AI 助理')
    // 状态标签表达状态（ADR-218）：不再出现「说明」
    expect(html).not.toMatch(/data-zk="readiness-state"[^>]*>说明</)
    // 中性状态为安静样式（ADR-352）：文字前有一个圆点
    expect(html).toMatch(/data-state="meteringOnly"[^>]*>(<span[^>]*><\/span>)?只计量</)
    expect(html).toMatch(/data-state="noNeed"[^>]*>(<span[^>]*><\/span>)?无需配置</)
    expect(html).toContain('还没有连接 AI 模型')
    expect(html).toContain('href="/admin/models"')
    expect(html).toContain('qwen-max 还没有价目：用量照常记录，但无法折算成金额')
    expect(html).toContain('href="/admin/models/billing?tab=prices&amp;model=qwen-max"')
    expect(html).toContain('当前只记录用量，不拦截')
    expect(html).toContain('data-action="readiness-enable-billing"')
    expect(html).toContain('服务器环境不满足隔离要求')
    expect(html).toContain('data-zk="readiness-tech"')
    expect(html).toContain('无需配置：助理默认按各应用的开放度使用')
    expect(html).toContain('已启用 2 个技能')
    // 本月运营摘要
    expect(html).toContain('¥1,234.50')
    // 链接统一叫「模型与计费」，不再出现旧的 "打开计费与用量"
    expect(html).toContain('打开模型与计费')
    expect(html).not.toContain('打开计费与用量')
    expect(html).not.toContain('platform.')
  })

  it('全部就绪：结论「员工现在就可以使用」；计费开启时不再显示开启入口', async () => {
    const html = await render({
      ready: true,
      billingMode: 'enforcing',
      items: [
        { key: 'model', status: 'ok', blocking: false, facts: { model: 'qwen-max' } },
        { key: 'billing', status: 'info', blocking: false, facts: { enabled: true } },
        { key: 'budget', status: 'ok', blocking: false, facts: { orgAvailable: 50000 } },
      ],
    })
    expect(html).toContain('data-ready="true"')
    expect(html).toContain('员工现在就可以使用 AI 助理')
    expect(html).toContain('已连接：qwen-max')
    expect(html).toContain('组织本月可用额度 ¥50,000.00')
    expect(html).not.toContain('data-action="readiness-enable-billing"')
  })

  it('非平台管理员直访：无权限', async () => {
    const html = await render({ ready: true, billingMode: 'metering', items: [] }, ['org_admin'])
    expect(html).toContain('data-zk="readiness-no-access"')
    expect(html).not.toContain('data-zk="readiness-checklist"')
  })
})

describe('浏览器插件不可用（ADR-550）', () => {
  it('warn 时显示服务端给出的原因，不再显示「已就绪」', async () => {
    const html = await render({
      ready: true,
      billingMode: 'metering',
      items: [{ key: 'browser', status: 'warn', blocking: false, facts: { reason: '站点地址是 http' } }],
    })
    expect(html).toContain('暂时不可用：站点地址是 http')
    expect(html).not.toContain('已就绪：员工安装插件后')
  })
})
