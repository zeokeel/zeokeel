import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { describe, expect, it } from 'vitest'
import { COMPOSITION } from './composition.ts'
import { LinesTable } from './LinesTable.tsx'
import { render } from './testing.tsx'

const lines = {
  type: 'array',
  title: '申请明细',
  items: {
    type: 'object',
    properties: {
      item: { type: 'string', title: '物品' },
      level: { type: 'string', title: '等级', oneOf: [{ const: 'a', title: '一级' }] },
      amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money' },
    },
  },
  [COMPOSITION]: { name: 'lines', totals: ['amount'] },
}

describe('LinesTable（详情页的只读明细）', () => {
  it('行号、按显示格式的值与合计行', async () => {
    const html = await render(
      <QueryClientProvider client={new QueryClient()}>
        <LinesTable
          lines={lines as never}
          rows={[
            { id: 'l1', item: '螺丝', level: 'a', amount: '1000.5' },
            { id: 'l2', item: '螺母', amount: '0.5' },
          ]}
        />
      </QueryClientProvider>,
    )
    expect(html).toContain('螺丝')
    expect(html).toContain('一级')
    expect(html).toContain('物品')
    expect(html).toContain('data-lines-total')
    expect(html).toContain('合计')
    expect(html).toMatch(/1,001\.00/)
  })
})
