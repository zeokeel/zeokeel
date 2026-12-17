import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 构建工作室概览 / 使用情况页：4 张 KPI 卡按 4 列排（不再 3+1），窄屏 2×2
const css = readFileSync(fileURLToPath(new URL('./appUsage.css', import.meta.url)), 'utf8').replace(/\s+/g, ' ')
const src = readFileSync(fileURLToPath(new URL('./AppUsagePanel.tsx', import.meta.url)), 'utf8')

describe('使用情况 KPI 卡布局', () => {
  it('宽屏 4 列（repeat(4, minmax(0, 1fr))），窄屏（< 768）2 列 2×2', () => {
    expect(css).toMatch(/\.zk-usage-kpis \{[^}]*display: grid[^}]*grid-template-columns: repeat\(4, minmax\(0, 1fr\)\)/)
    expect(css).toMatch(/@media \(max-width: 767px\)/)
    const mobile = css.slice(css.indexOf('@media (max-width: 767px)'))
    expect(mobile).toMatch(/\.zk-usage-kpis \{[^}]*grid-template-columns: repeat\(2, minmax\(0, 1fr\)\)/)
  })

  it('组件导入样式并用类名，不再用 auto-fill 的 180px 最小宽（会排成 3+1）', () => {
    expect(src).toContain("import './appUsage.css'")
    expect(src).toContain('className="zk-usage-kpis"')
    expect(src).not.toContain('KPI_MIN')
    expect(src).not.toMatch(/repeat\(auto-fill, minmax/)
  })
})
