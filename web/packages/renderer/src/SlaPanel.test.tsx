import { describe, expect, it } from 'vitest'
import { SlaList } from './SlaPanel.tsx'
import { render } from './testing.tsx'

const fmt = { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' }

describe('SlaList', () => {
  it('显示各时限的状态、剩余工作时间与截止时间', async () => {
    const html = await render(
      <SlaList
        fmt={fmt}
        items={[
          { name: 'response', title: '首次响应', status: 'met', stoppedAt: '2026-12-14T02:10:00Z' },
          {
            name: 'resolve',
            title: '解决时限',
            status: 'running',
            remainingSeconds: 5400,
            targetSeconds: 57600,
            dueAt: '2026-12-15T06:00:00Z',
          },
        ]}
      />,
    )
    expect(html).toContain('data-sla="response"')
    expect(html).toContain('按时完成')
    expect(html).toContain('完成于 2026-12-14 10:10')
    expect(html).toContain('计时中')
    expect(html).toContain('剩余 1 小时 30 分')
    expect(html).toContain('截止 2026-12-15 14:00')
    expect(html).toContain('按工作时间计算')
  })
  it('暂停与超时', async () => {
    const html = await render(
      <SlaList
        fmt={fmt}
        items={[
          { name: 'a', title: '解决时限', status: 'paused', remainingSeconds: 600 },
          { name: 'b', title: '首次响应', status: 'breached', remainingSeconds: -3600 },
        ]}
      />,
    )
    expect(html).toContain('已暂停')
    expect(html).toContain('暂停期间不计时')
    expect(html).toContain('已超时 1 小时')
  })
})
