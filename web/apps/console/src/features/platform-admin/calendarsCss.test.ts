import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// /admin/calendars 在 375 宽下的单列布局与卡片头部换行
const css = readFileSync(fileURLToPath(new URL('./calendars.css', import.meta.url)), 'utf8').replace(/\s+/g, ' ')
const page = readFileSync(fileURLToPath(new URL('./CalendarsPage.tsx', import.meta.url)), 'utf8')

describe('/admin/calendars 窄屏布局（375 宽）', () => {
  it('窄屏（< 768）：左右两张卡片单列堆叠；卡片头部按钮可换行；月份网格 1 列', () => {
    expect(css).toMatch(/@media \(max-width: 767px\)/)
    const mobile = css.slice(css.indexOf('@media (max-width: 767px)'))
    expect(mobile).toMatch(/\.zk-calendars > \.ant-card \{[^}]*flex: 1 1 100% !important/)
    expect(mobile).toMatch(/\.zk-calendars > \.ant-card \{[^}]*max-width: 100% !important/)
    expect(mobile).toMatch(/\.zk-calendars \.ant-card-head-wrapper \{[^}]*flex-wrap: wrap/)
    expect(mobile).toMatch(/\.zk-calendars \.ant-card-extra \{[^}]*width: 100%/)
    expect(mobile).toMatch(/\.zk-calendars-months \{[^}]*grid-template-columns: minmax\(0, 1fr\) !important/)
  })

  it('页面导入样式：外层带类名、月份网格用类名、详情卡片头部按钮可换行', () => {
    expect(page).toContain("import './calendars.css'")
    expect(page).toContain('className="zk-calendars"')
    expect(page).toContain('className="zk-calendars-months"')
    expect(page).toMatch(/<Card[^>]*extra=\{\s*cal && \(\s*<Space wrap>/)
  })
})
