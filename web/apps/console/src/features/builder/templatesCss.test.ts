import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// /templates 窄屏布局（375 宽）：样式随页面按需加载，不进首屏预算文件
const css = readFileSync(fileURLToPath(new URL('./templates.css', import.meta.url)), 'utf8').replace(/\s+/g, ' ')
const page = readFileSync(fileURLToPath(new URL('./TemplatesPages.tsx', import.meta.url)), 'utf8')

describe('/templates 的响应式布局（375 宽）', () => {
  it('桌面：分类导航 200px + 内容区', () => {
    expect(css).toMatch(/\.zk-templates-layout \{[^}]*grid-template-columns: 200px minmax\(0, 1fr\)/)
    expect(page).toContain('className="zk-templates-layout"')
  })

  it('窄屏（< 768）：单列；分类导航为横向滚动的 chips；搜索与行业筛选占满宽度；模板卡片单列', () => {
    expect(css).toMatch(/@media \(max-width: 767px\)/)
    const mobile = css.slice(css.indexOf('@media (max-width: 767px)'))
    expect(mobile).toMatch(/\.zk-templates-layout \{[^}]*grid-template-columns: minmax\(0, 1fr\)/)
    expect(mobile).toMatch(/\.zk-templates-nav \{[^}]*overflow-x: auto/)
    expect(mobile).toMatch(/\.zk-templates-nav \.ant-menu \{[^}]*display: flex/)
    expect(mobile).toMatch(/\.zk-templates-nav \.ant-menu-item \{[^}]*flex: none/)
    expect(mobile).toMatch(/\.zk-templates-filters \{[^}]*flex-direction: column/)
    expect(mobile).toMatch(/\.zk-templates-search \{[^}]*flex: none;[^}]*width: 100%/)
    expect(mobile).toMatch(/\.zk-templates-industry \{[^}]*flex: none;[^}]*width: 100%/)
    expect(mobile).toMatch(/\.zk-templates-grid \{[^}]*grid-template-columns: minmax\(0, 1fr\)/)
  })

  it('页面改用类名：不再用内联的 200px 双列布局，并导入模板样式', () => {
    expect(page).toContain("import './templates.css'")
    expect(page).not.toMatch(/gridTemplateColumns: `\$\{px\(200\)\} minmax\(0, 1fr\)`/)
    expect(page).toContain('zk-templates-nav')
    expect(page).toContain('zk-templates-filters')
    expect(page).toContain('zk-templates-search')
    expect(page).toContain('zk-templates-industry')
    expect(page).toContain('zk-templates-grid')
  })
})
