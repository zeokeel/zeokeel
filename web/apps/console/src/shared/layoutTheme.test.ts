import { readFileSync } from 'node:fs'
import { antdTheme, contrastRatio, tokens } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'

const read = (p: string) => readFileSync(new URL(p, import.meta.url), 'utf8')

describe('统一外壳样式（没有顶栏，侧栏用浅色 token，第 12.10.1 节、ADR-424）', () => {
  it('侧栏与内容区用浅色 token（--zk-color-bg-sider / bg-layout / bg-container）', () => {
    const css = read('../shell/chrome.css')
    expect(css).toMatch(/\.zk-shell-rail\s*\{[^}]*background:\s*var\(--zk-color-bg-sider\)/)
    expect(css).toMatch(/\.zk-shell\s*\{[^}]*background:\s*var\(--zk-color-bg-layout\)/)
    // 侧栏底色画在随内容拉伸的外层：长页面（整页截图）侧栏背景到底，不露白
    expect(css).toMatch(/\.zk-shell-rail\s*\{[^}]*align-self:\s*stretch/)
    const t = antdTheme(tokens)
    expect(t.components?.Layout?.headerBg).toBe(tokens.color.bgContainer)
    expect(t.components?.Layout?.siderBg).toBe(tokens.color.bgSider)
  })

  it('顶栏与侧边栏背景都是浅色（与正文文字对比度 ≥ 12:1）', () => {
    for (const bg of [tokens.color.bgContainer, tokens.color.bgSider]) {
      expect(contrastRatio(bg, tokens.color.text)).toBeGreaterThanOrEqual(12)
    }
  })

  it('外壳不写死颜色', () => {
    for (const f of ['../shell/ShellFrame.tsx', '../shell/Sidebar.tsx', '../shell/Logo.tsx', '../shell/chrome.css']) {
      expect(read(f)).not.toMatch(/#[0-9a-f]{3,6}\b|rgba?\(/i)
    }
  })

  it('全局样式清除 body 默认边距并由入口引入', () => {
    expect(read('../global.css')).toMatch(/body[^{]*\{[^}]*margin:\s*0/)
    expect(read('../main.tsx')).toContain("import './global.css'")
  })

  it('根部使用设计系统的 ZkThemeProvider', () => {
    expect(read('./ThemedRoot.tsx')).toContain('ZkThemeProvider')
  })
})

describe('侧栏两行小图标（ADR-424）', () => {
  it('图标格用 border-box：链接与按钮宽度一致，不互相重叠、不超出侧栏内边距', () => {
    const css = read('../features/assistant/aishell.css')
    expect(css).toMatch(/\.zk-ai-tile\s*\{[^}]*box-sizing:\s*border-box/)
  })
})
