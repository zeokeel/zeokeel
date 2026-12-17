import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { TimeText } from './TimeText.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})
const html = (n: ReactNode) => renderToString(<I18nextProvider i18n={i18n}>{n}</I18nextProvider>)

describe('TimeText', () => {
  it('绝对时间：<time> 带机器可读的 dateTime', () => {
    const s = html(<TimeText value="2026-12-01T08:05:00Z" timeZone="Asia/Shanghai" />)
    expect(s).toContain('<time')
    expect(s).toContain('dateTime="2026-12-01T08:05:00.000Z"')
    expect(s).toContain('2026/12/01 16:05')
  })
  it('相对时间：悬停 title 为绝对时间', () => {
    const now = Date.parse('2026-12-01T09:05:00Z')
    const s = html(<TimeText value="2026-12-01T08:05:00Z" relative now={now} timeZone="Asia/Shanghai" />)
    expect(s).toContain('1小时前')
    expect(s).toContain('title="2026/12/01 16:05"')
  })
  it('空值显示 "—"，不渲染 <time>', () => {
    const s = html(<TimeText value={null} />)
    expect(s).not.toContain('<time')
    expect(s).toContain('—')
  })
})
