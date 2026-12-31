import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { antdDarkPrimary, antdTheme } from './antdTheme.ts'
import { contrastRatio, parseHex } from './contrast.ts'
import { cssVariables, cssVarsText } from './cssVars.ts'
import { ZkBrandScope, ZkThemeProvider } from './ThemeProvider.tsx'
import { darkTokens, resolveScheme, themeTokens, tokens } from './tokens.ts'

// 暗色主题（ADR-129）：token 的暗色取值、antd darkAlgorithm、--zk-* 与状态色的暗色版本。
describe('暗色 token', () => {
  const c = darkTokens.color
  it('与浅色 token 的颜色键一一对应，非颜色 token 共用', () => {
    expect(Object.keys(c).sort()).toEqual(Object.keys(tokens.color).sort())
    expect(Object.keys(darkTokens.status).sort()).toEqual(Object.keys(tokens.status).sort())
    expect(darkTokens.font).toBe(tokens.font)
    expect(darkTokens.space).toBe(tokens.space)
    expect(darkTokens.scheme).toBe('dark')
    expect(tokens.scheme).toBe('light')
  })
  const backgrounds = { bgLayout: c.bgLayout, bgContainer: c.bgContainer, bgSider: c.bgSider, bgElevated: c.bgElevated }
  const texts = {
    text: c.text,
    textSecondary: c.textSecondary,
    textTertiary: c.textTertiary,
    primary: c.primary,
    primaryHover: c.primaryHover,
    primaryActive: c.primaryActive,
    success: c.success,
    warning: c.warning,
    error: c.error,
    errorHover: c.errorHover,
  }
  for (const [tn, tv] of Object.entries(texts)) {
    for (const [bn, bv] of Object.entries(backgrounds)) {
      it(`${tn} on ${bn} ≥ 4.5:1`, () => {
        expect(contrastRatio(tv, bv)).toBeGreaterThanOrEqual(4.5)
      })
    }
  }
  it('主色按钮文字 ≥ 4.5:1', () => {
    expect(contrastRatio(c.textOnPrimary, c.primary)).toBeGreaterThanOrEqual(4.5)
  })
  it('危险主按钮（如 "允许执行"）文字 ≥ 4.5:1：暗色的浅红底上不用白字（走查：白字约 2.6:1）', () => {
    for (const t of [tokens, darkTokens]) {
      const button = antdTheme(t).components?.Button as { dangerColor?: string } | undefined
      expect(contrastRatio(button?.dangerColor ?? '#FFFFFF', t.color.error)).toBeGreaterThanOrEqual(4.5)
    }
  })
  it('禁用文字与各背景 ≥ 3:1 且弱于辅助文字；焦点环 ≥ 3:1', () => {
    for (const bg of [c.fillHover, c.bgContainer, c.bgLayout, c.bgSider]) {
      expect(contrastRatio(c.textDisabled, bg)).toBeGreaterThanOrEqual(3)
      expect(contrastRatio(c.focusRing, bg)).toBeGreaterThanOrEqual(3)
    }
    expect(contrastRatio(c.textDisabled, c.bgContainer)).toBeLessThan(contrastRatio(c.textTertiary, c.bgContainer))
  })
  it('测试版徽标文字 on 底色 ≥ 4.5:1，色带 ≥ 3:1', () => {
    expect(contrastRatio(c.envTestText, c.envTestBg)).toBeGreaterThanOrEqual(4.5)
    expect(contrastRatio(c.envTest, c.bgContainer)).toBeGreaterThanOrEqual(3)
  })
  for (const [name, s] of Object.entries(darkTokens.status)) {
    it(`状态标签 ${name} 文字 on 底色 ≥ 4.5:1`, () => {
      expect(contrastRatio(s.fg, s.bg)).toBeGreaterThanOrEqual(4.5)
    })
  }
})

describe('暗色主题接线', () => {
  it('antdTheme 对暗色 token 使用 darkAlgorithm，浅色不用', () => {
    expect(antdTheme(darkTokens).algorithm).toBeDefined()
    expect(antdTheme(tokens).algorithm).toBeUndefined()
    expect(antdTheme(darkTokens).token?.colorBgContainer).toBe(darkTokens.color.bgContainer)
    expect(antdTheme(darkTokens).token?.colorPrimaryHover).toBe(darkTokens.color.primaryHover)
    expect(antdTheme(darkTokens).token?.colorPrimaryActive).toBe(darkTokens.color.primaryActive)
    expect(antdTheme(darkTokens).token?.colorErrorHover).toBe(darkTokens.color.errorHover)
  })
  it('CSS 变量含状态色；暗色时声明 color-scheme', () => {
    expect(cssVariables()['--zk-status-green-fg']).toBe(tokens.status.green.fg)
    expect(cssVariables(darkTokens)['--zk-status-green-fg']).toBe(darkTokens.status.green.fg)
    expect(cssVarsText(darkTokens)).toContain('color-scheme:dark;')
    expect(cssVarsText(tokens)).toContain('color-scheme:light;')
  })
  it('暗色下 branding 主色对比度不足时提亮到 ≥ 4.5:1（用于文字与链接）', () => {
    const p = cssVariables(darkTokens, { primaryColor: '#1E3A8A' })['--zk-color-primary'] as string
    expect(contrastRatio(p, darkTokens.color.bgContainer)).toBeGreaterThanOrEqual(4.5)
    expect(cssVariables(tokens, { primaryColor: '#1E3A8A' })['--zk-color-primary']).toBe('#1E3A8A')
  })
  it('暗色下 branding 交给 antd 的 seed 反推：antd 实际生成的 colorPrimary / colorLink 对卡片底色 ≥ 4.5:1（第八轮审计）', () => {
    const theme = antdTheme(darkTokens, { primaryColor: '#3358D4' })
    const seed = theme.token?.colorPrimary as string
    const actual = antdDarkPrimary(seed)
    expect(actual).not.toBe(seed)
    expect(contrastRatio(actual, darkTokens.color.bgContainer)).toBeGreaterThanOrEqual(4.5)
    expect(contrastRatio(theme.token?.colorLink as string, darkTokens.color.bgContainer)).toBeGreaterThanOrEqual(4.5)
    // 与 --zk-color-primary 的可见主色基本一致（85% 混合的量化误差 ≤ 6）
    const visible = cssVariables(darkTokens, { primaryColor: '#3358D4' })['--zk-color-primary'] as string
    for (const [a, b] of [[parseHex(actual), parseHex(visible)]] as const) {
      for (let i = 0; i < 3; i++) expect(Math.abs((a[i] as number) - (b[i] as number))).toBeLessThanOrEqual(6)
    }
    // 无 branding 的暗色主色经 antd 生成后同样达标
    expect(
      contrastRatio(antdDarkPrimary(antdTheme(darkTokens).token?.colorPrimary as string), darkTokens.color.bgContainer),
    ).toBeGreaterThanOrEqual(4.5)
  })
  it('ZkThemeProvider scheme="dark" 注入暗色变量；ZkBrandScope 沿用外层的明暗', () => {
    const html = renderToString(
      <ZkThemeProvider scheme="dark">
        <ZkBrandScope branding={{ primaryColor: '#0F766E' }}>
          <span>预览</span>
        </ZkBrandScope>
      </ZkThemeProvider>,
    )
    expect(html).toContain(`--zk-color-bg-container:${darkTokens.color.bgContainer};`)
    expect(html).toContain('data-zk-scheme="dark"')
  })
  it('resolveScheme：system 跟随系统，缺省浅色', () => {
    expect(resolveScheme('dark', false)).toBe('dark')
    expect(resolveScheme('light', true)).toBe('light')
    expect(resolveScheme('system', true)).toBe('dark')
    expect(resolveScheme('system', false)).toBe('light')
    expect(resolveScheme(undefined, true)).toBe('light')
    expect(themeTokens('dark')).toBe(darkTokens)
    expect(themeTokens('light')).toBe(tokens)
  })
  it('终端 / 命令输出块的语义色在两种主题下对终端底色 ≥ 4.5:1（第八轮审计：stepTimeline 硬编码色改为 token）', () => {
    for (const t of [tokens, darkTokens]) {
      for (const k of ['terminalFg', 'terminalInfo', 'terminalError', 'terminalMuted'] as const) {
        expect(contrastRatio(t.color[k], t.color.terminalBg), `${t.scheme} ${k}`).toBeGreaterThanOrEqual(4.5)
      }
    }
  })
  it('暗色步骤序号用深色字压在浅色主色圆底上（第八轮审计：/new 步骤序号白字只有 3.59:1）', () => {
    const th = antdTheme(darkTokens)
    const iconText = th.components?.Steps?.colorTextLightSolid as string
    expect(iconText).toBe(darkTokens.color.textOnPrimary)
    const actual = antdDarkPrimary(th.token?.colorPrimary as string)
    expect(contrastRatio(iconText, actual)).toBeGreaterThanOrEqual(4.5)
    expect(antdTheme(tokens).components?.Steps?.colorTextLightSolid).toBe('#FFFFFF')
  })
  it('数量徽标（通知、待处理）在明暗主题下都是白字 ≥ 4.5:1，暗色不用刺眼的浅红（ADR-352）', () => {
    for (const t of [tokens, darkTokens]) {
      const bg = antdTheme(t).components?.Badge?.colorError
      expect(bg).toBeDefined()
      expect(contrastRatio('#FFFFFF', bg as string)).toBeGreaterThanOrEqual(4.5)
    }
  })
})
