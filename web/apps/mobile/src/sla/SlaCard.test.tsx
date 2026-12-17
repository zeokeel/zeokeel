import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { SlaCard } from './SlaCard.tsx'

describe('移动端详情的服务时限卡片（ADR-091）', () => {
  it('每个时限一行：标题、状态、剩余或超出时间、截止时间与按工作时间计算的说明', async () => {
    const html = await renderHtml(
      <SlaCard
        timeZone="Asia/Shanghai"
        items={[
          {
            name: 'resolve',
            title: '解决时限',
            status: 'running',
            remainingSeconds: 5400,
            targetSeconds: 28800,
            dueAt: '2026-12-14T06:00:00Z',
          },
          { name: 'response', title: '首次响应', status: 'breached', remainingSeconds: -3600 },
        ]}
      />,
    )
    expect(html).toContain('服务时限')
    expect(html).toContain('解决时限')
    expect(html).toContain('2026-12-14 14:00')
    expect(html).toContain('data-sla="response"')
    expect(html).toContain('data-sla-status="breached"')
    expect(html).toContain('按工作时间')
  })
  it('没有时限时不显示', async () => {
    expect(await renderHtml(<SlaCard timeZone="UTC" items={[]} />)).toBe('')
  })
})
