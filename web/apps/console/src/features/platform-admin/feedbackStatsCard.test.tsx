import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, type FeedbackStats } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { FEEDBACK_STATS_KEY, FeedbackStatsCard, satisfaction } from './FeedbackStatsCard.tsx'

// 管理员 "回答反馈" 卡片（第 21.3.4.5 节，ADR-331）
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function render(data?: FeedbackStats) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false, staleTime: Infinity } } })
  if (data) qc.setQueryData(FEEDBACK_STATS_KEY, data)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <FeedbackStatsCard />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

describe('FeedbackStatsCard', () => {
  it('满意度、原因分布与最近的踩', async () => {
    const html = await render({
      days: 30,
      up: 9,
      down: 3,
      reasons: [
        { reason: 'inaccurate', count: 2 },
        { reason: 'none', count: 1 },
      ],
      recent: [
        {
          taskId: 't1',
          reason: 'inaccurate',
          comment: '数字不对',
          updatedAt: '2026-12-16T01:00:00Z',
          userName: '张三',
          question: '统计合同',
        },
      ],
    })
    expect(html).toContain('data-zk="feedback-stats"')
    expect(html).toContain('75%')
    expect(html).toContain('不准确')
    expect(html).toContain('没选原因')
    expect(html).toContain('数字不对')
    expect(html).toContain('张三')
    expect(html).toContain('统计合同')
    expect(html).not.toContain('>t1<')
  })
  it('没有评价时给说明', async () => {
    const html = await render({ days: 30, up: 0, down: 0, reasons: [], recent: [] })
    expect(html).toContain('近 30 天还没有员工评价过回答')
  })
  it('满意度计算', () => {
    expect(satisfaction(0, 0)).toBeUndefined()
    expect(satisfaction(1, 2)).toBe(33)
  })
})
