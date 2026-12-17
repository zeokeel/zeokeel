import { describe, expect, it } from 'vitest'
import { CalendarView } from './CalendarView.tsx'
import { render } from './testing.tsx'

const events = [{ id: 'e1', title: '<b>拜访</b>', start: '2026-12-10' }]

describe('CalendarView', () => {
  it('月视图显示当天事件（纯文本）', async () => {
    const html = await render(
      <CalendarView mode="month" anchor="2026-12-10" events={events} onModeChange={() => {}} onNavigate={() => {}} />,
    )
    expect(html).toContain('data-day="2026-12-10"')
    expect(html).toContain('data-day="2026-11-30"')
    expect(html).toContain('&lt;b&gt;拜访&lt;/b&gt;')
  })

  it('周视图 7 天，日视图 1 天', async () => {
    const week = await render(
      <CalendarView mode="week" anchor="2026-12-10" events={events} onModeChange={() => {}} onNavigate={() => {}} />,
    )
    expect(week.match(/data-day="/g)).toHaveLength(7)
    const day = await render(
      <CalendarView mode="day" anchor="2026-12-10" events={events} onModeChange={() => {}} onNavigate={() => {}} />,
    )
    expect(day.match(/data-day="/g)).toHaveLength(1)
    expect(day).toContain('拜访')
  })
})

describe('CalendarView（审计修复）', () => {
  it('月视图有星期表头，日期显示为数字（不是 01），今天高亮，标题为年月', async () => {
    const html = await render(
      <CalendarView
        mode="month"
        anchor="2026-12-10"
        today="2026-12-10"
        events={[]}
        onModeChange={() => {}}
        onNavigate={() => {}}
      />,
    )
    expect(html).toContain('周一')
    expect(html).toContain('周日')
    expect(html).not.toMatch(/>01</)
    expect(html).toMatch(/data-day="2026-12-01"[^>]*>(<[^>]+>)*1</)
    expect(html).toMatch(/data-day="2026-12-10"[^>]*data-today="true"/)
    expect(html).toContain('2026年12月')
  })

  it('上一期 / 下一期是图标按钮（不用 ‹ › 字符），带可访问名称', async () => {
    const html = await render(
      <CalendarView mode="month" anchor="2026-12-10" events={[]} onModeChange={() => {}} onNavigate={() => {}} />,
    )
    expect(html).not.toContain('‹')
    expect(html).not.toContain('›')
    expect(html).toMatch(/aria-label="上一[^"]*"[^>]*>[\s\S]*?anticon-left/)
    expect(html).toMatch(/aria-label="下一[^"]*"[^>]*>[\s\S]*?anticon-right/)
  })
})
