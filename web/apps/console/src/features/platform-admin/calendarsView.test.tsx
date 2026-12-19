import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { CalendarSummary, YearView } from './CalendarsPage.tsx'

describe('工作日历视图', () => {
  it('年视图按月显示，标记放假与调休上班', async () => {
    const html = await renderHtml(
      <YearView
        year={2026}
        weekdays={[1, 2, 3, 4, 5]}
        days={[
          { date: '2026-10-01', kind: 'holiday', note: '国庆节' },
          { date: '2026-10-10', kind: 'workday', note: '调休' },
        ]}
        onPick={() => {}}
      />,
    )
    expect(html).toContain('10 月')
    expect(html).toContain('data-date="2026-10-01"')
    expect(html).toMatch(
      /data-date="2026-10-01"[^>]*data-kind="holiday"|data-kind="holiday"[^>]*data-date="2026-10-01"/,
    )
    expect(html).toMatch(
      /data-date="2026-10-10"[^>]*data-kind="adjusted"|data-kind="adjusted"[^>]*data-date="2026-10-10"/,
    )
    expect(html).toContain('国庆节')
    expect(html).toContain('调休上班')
  })
  it('图例色块与日期格同色且有描边，放假 / 调休上班的格子带边框（浅色、暗色下都看得见）', async () => {
    const html = await renderHtml(<YearView year={2026} weekdays={[1, 2, 3, 4, 5]} days={[]} onPick={() => {}} />)
    for (const k of ['workday', 'rest', 'holiday', 'adjusted']) expect(html).toContain(`data-legend="${k}"`)
    expect(html).toMatch(/data-legend="holiday"[^>]*style="[^"]*width:16px;height:16px/)
    expect(html).toMatch(/data-legend="holiday"[^>]*style="[^"]*border:1px solid var\(--zk-status-red-fg\)/)
    expect(html).toMatch(/data-legend="adjusted"[^>]*style="[^"]*border:1px solid var\(--zk-status-blue-fg\)/)
  })
  it('日历摘要：工作日与时间', async () => {
    const html = await renderHtml(
      <CalendarSummary
        cal={{
          id: '1',
          name: 'default',
          title: '默认工作日历',
          timezone: '',
          weekdays: [1, 2, 3, 4, 5],
          hours: [
            ['09:00', '12:00'],
            ['13:00', '18:00'],
          ],
          builtin: true,
          dayCount: 3,
          updatedAt: '',
        }}
      />,
    )
    expect(html).toContain('一、二、三、四、五')
    expect(html).toContain('09:00-12:00, 13:00-18:00')
    expect(html).toContain('跟随服务器')
    expect(html).toContain('3 个特殊日期')
  })
})

describe('导入节假日的示例 CSV 走 i18n（ADR-480）', () => {
  it('中英文各有示例，页面源码不写中文示例', async () => {
    const { readFileSync } = await import('node:fs')
    const { fileURLToPath } = await import('node:url')
    const src = readFileSync(fileURLToPath(new URL('./CalendarsPage.tsx', import.meta.url)), 'utf8')
    expect(src).not.toContain('2027-01-01,放假')
    expect(src).toContain("t('workCalendar.importSample')")
    const { createConsoleI18n } = await import('../../shared/i18n.ts')
    const zh = await createConsoleI18n('zh-CN')
    const en = await createConsoleI18n('en-US')
    expect(zh.t('workCalendar.importSample')).toContain('2027-01-01,放假')
    expect(en.t('workCalendar.importSample')).toContain('2027-01-01,holiday')
  })
})
