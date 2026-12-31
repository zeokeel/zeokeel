import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// v3 清晰（ADR-553）：默认主题的页面级样式不能只靠 token 数值变更，组件选用的圆角 / 字号 / 阴影也要回到设计规范。
const read = (path: string) => readFileSync(fileURLToPath(new URL(path, import.meta.url)), 'utf8').replace(/\s+/g, ' ')

const css = {
  home: read('./features/workbench/home.css'),
  aiwork: read('./features/assistant/aiwork.css'),
  aishell: read('./features/assistant/aishell.css'),
  workDock: read('./features/assistant/workDock.css'),
  appearance: read('./features/appearance/appearance.css'),
  templates: read('./features/builder/templates.css'),
  aiHome: read('./features/assistant/AiHome.tsx'),
  thread: read('./features/assistant/ThreadView.tsx'),
  quickCreate: read('./features/workbench/QuickCreate.tsx'),
}

describe('v3 首页与助手', () => {
  it('首页分区标题 16/24；待办、忙碌占位与下一步卡片用 12px 卡片圆角', () => {
    expect(css.home).toMatch(
      /\.zk-home-title \{[^}]*font-size: var\(--zk-font-size-md\);[^}]*line-height: var\(--zk-font-line-height-md\);/,
    )
    for (const sel of ['.zk-home-tile', '.zk-home-busy', '.zk-home-step']) {
      const rule = css.home.match(new RegExp(`\\${sel} \\{([^}]*)\\}`))?.[1] ?? ''
      expect(rule, sel).toContain('border-radius: var(--zk-radius-card)')
    }
  })
  it('AI 问候 30/38；输入框与下一步建议 12px 卡片圆角，默认无阴影，聚焦为 3px 轻主色外圈', () => {
    expect(css.aiHome).toMatch(
      /data-zk="ai-greeting"[\s\S]*?fontSize: tokens\.font\.size\.xxl,[\s\S]*?lineHeight: px\(tokens\.font\.lineHeight\.xxl\)/,
    )
    const composer = css.aiwork.match(/\.zk-ai-composer \{([^}]*)\}/)?.[1] ?? ''
    expect(composer).toContain('border-radius: var(--zk-radius-card)')
    expect(composer).toContain('box-shadow: none')
    const focus = css.aiwork.match(/\.zk-ai-composer:focus-within \{([^}]*)\}/)?.[1] ?? ''
    expect(focus).toContain('border-color: var(--zk-color-primary)')
    expect(focus).toContain('box-shadow: 0 0 0 3px color-mix(in srgb, var(--zk-color-primary) 16%, transparent)')
    const suggest = css.aiwork.match(/\.zk-ai-suggest \{([^}]*)\}/)?.[1] ?? ''
    expect(suggest).toContain('border-radius: var(--zk-radius-card)')
  })
  it('AI 应用卡与芯片用 12px / 8px；计数与标签用 4px，不再用 999px 胶囊', () => {
    expect(css.aishell).toMatch(/\.zk-ai-appcard \{[^}]*border-radius: var\(--zk-radius-card\)/)
    expect(css.aishell).toMatch(/\.zk-ai-count-pill \{[^}]*border-radius: var\(--zk-radius-tag\)/)
    expect(css.aiwork).toMatch(/\.zk-ai-pill \{[^}]*border-radius: var\(--zk-radius-control\)/)
    expect(css.workDock).toMatch(/\.zk-work-chip \{[^}]*border-radius: var\(--zk-radius-control\)/)
    expect(css.appearance).toMatch(/\.zk-ap-tile-tag \{[^}]*border-radius: var\(--zk-radius-tag\)/)
    expect(css.templates).toMatch(/\.zk-templates-nav \.ant-menu-item \{[^}]*border-radius: var\(--zk-radius-control\)/)
  })
  it('对话用户气泡为 12px 主色浅底；工作台构建输入区为 12px 无阴影', () => {
    expect(css.thread).toContain(
      "borderRadius: tokens.radius.card, background: mine ? cssVar('color.primaryBgSubtle') : 'transparent'",
    )
    expect(css.quickCreate).toContain('borderRadius: tokens.radius.card,')
    expect(css.quickCreate).toContain("boxShadow: ring(cssVar('color.border')),")
  })
})
