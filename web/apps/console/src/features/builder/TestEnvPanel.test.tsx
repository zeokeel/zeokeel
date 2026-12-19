import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, type TestEnvInfo } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { createConsoleI18n } from '../../shared/i18n.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { builderKeys } from './api.ts'
import { aiFixMessage, TestEnvPanel } from './TestEnvPanel.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const info: TestEnvInfo = {
  status: 'ready',
  inSync: true,
  members: 0,
  usage: { mutations7d: 0 },
  records: {},
  interceptedEffects: 0,
}

function render(qc: QueryClient, full: boolean) {
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <TestEnvPanel app="crm" full={full} />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

function qcWith(seed: Array<[readonly unknown[], unknown]>) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  for (const [k, v] of seed) qc.setQueryData(k, v)
  return qc
}

describe('测试版面板的空状态（D3：补 inline 图标，与 "测试版成员" 一致）', () => {
  it('示例数据为空：带 inline 图标的空状态，不再只有一行灰字', async () => {
    const qc = qcWith([
      [builderKeys.testenv('crm'), info],
      [builderKeys.draft('crm'), { version: { content: { resources: [] } }, fromDraft: true, hashes: {} }],
    ])
    const html = await render(qc, false)
    const at = html.indexOf('>示例数据</h2>')
    expect(at).toBeGreaterThanOrEqual(0)
    const section = html.slice(at)
    expect(section).toContain('测试版还没有数据')
    // 空状态块：data-zk="empty" + 行内图标（inbox）
    expect(section).toMatch(/data-zk="empty"/)
    expect(section).toMatch(/aria-label="inbox"[\s\S]{0,3000}?测试版还没有数据/)
  })

  it('被拦截的外部调用为空：带 inline 图标 + 说明', async () => {
    const qc = qcWith([
      [builderKeys.testenv('crm'), info],
      [builderKeys.effects('crm'), { items: [] }],
    ])
    const html = await render(qc, true)
    const at = html.indexOf('>被拦截的外部调用</h2>')
    expect(at).toBeGreaterThanOrEqual(0)
    const section = html.slice(at)
    expect(section).toContain('没有被拦截的外部调用')
    expect(section).toMatch(/data-zk="empty"/)
    expect(section).toMatch(/aria-label="inbox"[\s\S]{0,3000}?没有被拦截的外部调用/)
  })
})

describe('测试版加载问题与 "让助手修复"（ADR-468）', () => {
  const broken: TestEnvInfo = {
    ...info,
    status: 'failed',
    inSync: false,
    lastError: '应用能力注册失败：工具名重复',
    loadError: '以下能力定义无效、未注册：crm.material_price.bulk_update（示例 0 的输入不符合 inputSchema）',
    capabilityErrors: [
      {
        capability: 'crm.material_price.bulk_update',
        title: '批量修改物料价格',
        reason: '示例 0 的输入不符合 inputSchema',
      },
    ],
  }

  it('aiFixMessage 把具体原因写进预填消息，并要求修草稿后重试测试版同步', async () => {
    const { t } = await createConsoleI18n('zh-CN')
    const msg = aiFixMessage(t, broken)
    expect(msg).toContain('工具名重复')
    expect(msg).toContain('crm.material_price.bulk_update')
    expect(msg).toContain('示例 0 的输入不符合 inputSchema')
    expect(msg).toContain('重试测试版同步')
    expect(aiFixMessage(t, info)).toBe('')
  })

  it('有加载问题时显示被丢弃的能力及原因，并给出 "让助手修复" 入口', async () => {
    const qc = qcWith([[builderKeys.testenv('crm'), broken]])
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <TestEnvPanel app="crm" onAiFix={() => {}} />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('测试版部分功能未加载')
    expect(html).toContain('批量修改物料价格')
    expect(html).not.toContain('crm.material_price.bulk_update') // 界面不显示能力 ID（第 12.10.6 节）
    expect(html).toContain('示例 0 的输入不符合 inputSchema')
    expect(html).toContain('data-action="ai-fix"')
    expect(html).toContain('让助手修复')
  })

  it('没有问题或未配置助手时不显示入口', async () => {
    const qc = qcWith([[builderKeys.testenv('crm'), info]])
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <TestEnvPanel app="crm" onAiFix={() => {}} />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).not.toContain('data-action="ai-fix"')
    const qc2 = qcWith([[builderKeys.testenv('crm'), broken]])
    const html2 = await render(qc2, false)
    expect(html2).not.toContain('data-action="ai-fix"')
    expect(html2).toContain('批量修改物料价格')
  })
})
