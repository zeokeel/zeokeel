import { describe, expect, it } from 'vitest'
import { contrastRatio } from './contrast.ts'
import { mobileComponentText, mobileThemeText, mobileThemeVars } from './mobileTheme.ts'
import { darkTokens, tokens } from './tokens.ts'

describe('antd-mobile 主题变量与桌面 token 同源（ADR-127）', () => {
  it('主色、语义色、文字、边框、背景都取自 token，不再是 antd-mobile 默认蓝', () => {
    const v = mobileThemeVars()
    const c = tokens.color
    expect(v['--adm-color-primary']).toBe(c.primary)
    expect(v['--adm-color-primary']).not.toBe('#1677ff')
    expect(v['--adm-color-success']).toBe(c.success)
    expect(v['--adm-color-warning']).toBe(c.warning)
    expect(v['--adm-color-danger']).toBe(c.error)
    expect(v['--adm-color-text']).toBe(c.text)
    expect(v['--adm-color-text-secondary']).toBe(c.textSecondary)
    expect(v['--adm-color-weak']).toBe(c.textTertiary)
    expect(v['--adm-color-border']).toBe(c.border)
    expect(v['--adm-color-background']).toBe(c.bgContainer)
    expect(v['--adm-font-family']).toBe(tokens.font.family)
  })
  it('应用 branding 主色覆盖 primary 与浅色底', () => {
    const v = mobileThemeVars(tokens, { primaryColor: '#0E7C66' })
    expect(v['--adm-color-primary']).toBe('#0E7C66')
    expect(v['--adm-color-wathet']).toContain('#0E7C66')
  })
  it('规则文本的选择器比 antd-mobile 自带的 :root 更具体（注入顺序无关）', () => {
    const s = mobileThemeText()
    expect(s.startsWith(':root:root{')).toBe(true)
    expect(s).toContain(`--adm-color-primary:${tokens.color.primary};`)
  })
})

// fix8 X1：antd-mobile 的 NoticeBar（info / alert / success / error / 默认）底色写死成浅色，深色模式下是刺眼的浅色块。
// 用设计令牌的状态色板（与 StatusTag 同源）覆盖，明暗两套都由令牌决定，文字与底色对比度 ≥ 4.5:1。
describe('NoticeBar 跟随设计令牌（fix8 X1）', () => {
  const pairs = { info: 'blue', alert: 'orange', success: 'green', error: 'red' } as const
  it('深色下 info / alert / success / error 的底色、边框、文字取深色状态色板', () => {
    const css = mobileComponentText(darkTokens)
    for (const [color, status] of Object.entries(pairs)) {
      const p = darkTokens.status[status]
      const rule = css.match(new RegExp(`\\.adm-notice-bar\\.adm-notice-bar-${color}\\{([^}]*)\\}`))?.[1] ?? ''
      expect(rule, color).toContain(`--background-color:${p.bg};`)
      expect(rule, color).toContain(`--border-color:${p.border};`)
      expect(rule, color).toContain(`--text-color:${p.fg};`)
      expect(contrastRatio(p.fg, p.bg), color).toBeGreaterThanOrEqual(4.5)
    }
    expect(css).not.toMatch(/#d0e4ff|#fff9ed|#d1fff0/i)
  })
  it('浅色下同样走令牌；默认（无 color）的提示条用中性色板', () => {
    const css = mobileComponentText(tokens)
    expect(css).toContain(`--background-color:${tokens.status.blue.bg};`)
    const def = css.match(/:root \.adm-notice-bar\{([^}]*)\}/)?.[1] ?? ''
    expect(def).toContain(`--background-color:${tokens.status.default.bg};`)
    expect(def).toContain(`--text-color:${tokens.status.default.fg};`)
  })
  it('选择器比 antd-mobile 自带的（两个类）更具体，与注入顺序无关', () => {
    expect(mobileComponentText(darkTokens)).toContain(':root .adm-notice-bar.adm-notice-bar-info{')
  })
})
