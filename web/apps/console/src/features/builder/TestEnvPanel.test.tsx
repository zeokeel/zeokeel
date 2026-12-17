import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, type TestEnvInfo } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { builderKeys } from './api.ts'
import { TestEnvPanel } from './TestEnvPanel.tsx'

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
