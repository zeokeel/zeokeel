import { describe, expect, it } from 'vitest'
import { componentCss } from './componentCss.ts'
import { layoutCss } from './layoutCss.ts'
import { tokens } from './tokens.ts'

describe('layoutCss（布局与窄屏，ADR-139）', () => {
  const css = layoutCss(tokens)

  it('工作室页头是尺寸容器：变窄时次要入口收进溢出菜单，溢出按钮默认隐藏', () => {
    expect(css).toMatch(/\[data-zk="studio-header"\]\{[^}]*container:zk-studio-header\/inline-size/)
    expect(css).toMatch(/\.zk-studio-overflow\{display:none !important;\}/)
    expect(css).toMatch(
      /@container zk-studio-header \(max-width:\d+px\)\{\.zk-studio-secondary\{display:none;\}\.zk-studio-overflow\{display:inline-flex !important;\}\}/,
    )
  })

  it('工作室页头在手机宽度：状态标签与 AI 助手入口隐藏，应用名可截断（ADR-140）', () => {
    expect(css).toMatch(/@container zk-studio-header \(max-width:\d+px\)\{[^}]*\.zk-studio-tag\{display:none;\}/)
    expect(css).toMatch(/@container zk-studio-header \(max-width:\d+px\)\{[^@]*\.zk-studio-assistant\{display:none;\}/)
  })

  it('窄屏（< 768）：表格单元格不折行、表格横向滚动，不出现每列一个字竖排', () => {
    expect(css).toContain(`@media (max-width:${tokens.breakpoint.narrow - 1}px)`)
    expect(css).toMatch(/\.ant-table-thead>tr>th,[^{]*\.ant-table-tbody>tr>td\{white-space:nowrap;\}/)
    expect(css).toMatch(/\.ant-table-content[^{]*\{overflow-x:auto;\}/)
  })

  it('窄屏：首页描述框底部改为纵向堆叠，"开始构建" 占满宽度', () => {
    expect(css).toMatch(
      /\.zk-composer-foot\{flex-direction:column;flex-wrap:nowrap !important;align-items:stretch !important;\}/,
    )
    expect(css).toMatch(/\.zk-composer-start \.ant-btn\{width:100%;\}/)
    expect(css).toMatch(/\.zk-composer \.zk-chip\{max-width:100% !important;\}/)
  })

  it('向导窄屏（< 1024）：步骤条与 "稍后继续 / 放弃" 上下排列，操作在上方右对齐；< 768 时面板内边距收窄（ADR-480）', () => {
    expect(css).toMatch(/\.zk-wizard-head\{display:flex;align-items:center;[^}]*\}/)
    expect(css).toMatch(
      new RegExp(
        `@media \\(max-width:${tokens.breakpoint.wizard - 1}px\\)\\{\\.zk-wizard-head\\{flex-direction:column;align-items:stretch;[^}]*\\}\\.zk-wizard-tools\\{order:-1;justify-content:flex-end;flex-wrap:wrap;\\}`,
      ),
    )
    expect(css).toMatch(/\.zk-wizard-panel\{padding:\d+px;\}/)
    expect(css).toMatch(/\.zk-wizard-foot\{[^}]*flex-wrap:wrap;/)
  })

  it('分区小标题 zk-subtitle：16/600、正文色，下边距 8；inline 时无外边距（ADR-480）', () => {
    const all = componentCss(tokens)
    expect(all).toContain(
      `.zk-subtitle{margin:0 0 ${tokens.space[2]}px;font-size:${tokens.font.size.md}px;line-height:${tokens.font.lineHeight.md}px;font-weight:${tokens.font.weight.semibold};`,
    )
    expect(all).toContain('.zk-subtitle[data-inline="true"]{margin:0;}')
  })

  it('窄屏（< 768）站点列表工具栏里文字被隐藏的按钮收成方形图标按钮，与视图选择留在同一行（ADR-480）', () => {
    expect(css).toMatch(
      new RegExp(
        `@media \\(max-width:${tokens.breakpoint.narrow - 1}px\\)\\{[^@]*\\[data-zk="table-toolbar"\\] \\.ant-btn:has\\(> \\.zk-hide-narrow\\)\\{padding-inline:0;width:${tokens.control.height}px;\\}`,
      ),
    )
  })

  it('随组件样式一起注入', () => {
    expect(componentCss(tokens)).toContain(css.trim())
  })
})
