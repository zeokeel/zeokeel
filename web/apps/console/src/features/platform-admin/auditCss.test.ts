import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// /admin/audit 的筛选区在 375 宽下不撑出卡片（样式随页面按需加载）
const css = readFileSync(fileURLToPath(new URL('./audit.css', import.meta.url)), 'utf8').replace(/\s+/g, ' ')
const page = readFileSync(fileURLToPath(new URL('./AuditPage.tsx', import.meta.url)), 'utf8')

describe('/admin/audit 筛选区窄屏布局（375 宽）', () => {
  it('窄屏（< 768）：筛选项各占一行；下拉与日期范围宽度 100%，不撑出卡片', () => {
    expect(css).toMatch(/@media \(max-width: 767px\)/)
    const mobile = css.slice(css.indexOf('@media (max-width: 767px)'))
    expect(mobile).toMatch(/\.zk-audit-filters\.ant-form-inline \{[^}]*flex-direction: column/)
    expect(mobile).toMatch(/\.zk-audit-filters\.ant-form-inline \.ant-form-item \{[^}]*width: 100%/)
    expect(mobile).toMatch(/\.zk-audit-filters \.ant-form-item-row \{[^}]*flex-direction: column/)
    expect(mobile).toMatch(/\.zk-audit-filters \.ant-select[^{]*\{[^}]*width: 100% !important/)
    expect(mobile).toMatch(/\.zk-audit-filters \.ant-picker[^{]*\{[^}]*width: 100% !important/)
  })

  it('页面导入样式、筛选表单带类名，RangePicker 宽度 100% 且不超过 100%', () => {
    expect(page).toContain("import './audit.css'")
    expect(page).toContain('className="zk-audit-filters"')
    expect(page).toContain("style={{ width: '100%', maxWidth: '100%' }}")
  })

  it('筛选表单放在列表工具栏（Toolbar）里，不再自带下边距（第 12.10.4 节，ADR-480）', () => {
    expect(page).toMatch(/<Toolbar>\s*<Form\b/)
    expect(page).not.toMatch(/className="zk-audit-filters"[\s\S]{0,200}marginBottom/)
    expect(css).toMatch(/\[data-zk="toolbar-filters"\]:has\(> \.zk-audit-filters\) \{[^}]*flex: 1 1 100%/)
  })
})
