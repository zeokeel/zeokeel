import { describe, expect, it } from 'vitest'
import { componentCss } from './componentCss.ts'
import { contrastRatio } from './contrast.ts'
import { cssVariables } from './cssVars.ts'
import { STATUS_COLORS, tokens } from './tokens.ts'

describe('contrastRatio（WCAG 2.2 相对亮度）', () => {
  it('黑白为 21:1，同色为 1:1', () => {
    expect(contrastRatio('#000000', '#FFFFFF')).toBeCloseTo(21, 5)
    expect(contrastRatio('#3358D4', '#3358D4')).toBeCloseTo(1, 5)
  })
  it('支持 3 位简写且与顺序无关', () => {
    expect(contrastRatio('#fff', '#000')).toBeCloseTo(21, 5)
    expect(contrastRatio('#1D2129', '#FFFFFF')).toBeCloseTo(contrastRatio('#FFFFFF', '#1D2129'), 10)
  })
  it('非法颜色报错', () => {
    expect(() => contrastRatio('red', '#fff')).toThrow()
  })
})

describe('token 取值（第 12.10.1 节）', () => {
  const c = tokens.color
  it('主色、语义色与背景、文字色与规格一致', () => {
    expect(c.primary).toBe('#3358D4')
    expect(c.success).toBe('#1A7F4B')
    expect(c.error).toBe('#C8322F')
    expect(c.info).toBe('#3358D4')
    expect(c.envTest).toBe('#D97706')
    expect(c.envTestBg).toBe('#FFF7E6')
    expect(c.bgLayout).toBe('#F5F6F8')
    expect(c.bgContainer).toBe('#FFFFFF')
    expect(c.bgSider).toBe('#FAFBFC')
    expect(c.border).toBe('#E3E5EA')
    expect(c.split).toBe('#EDEFF2')
    expect(c.text).toBe('#1D2129')
    expect(c.textSecondary).toBe('#4E5669')
    // 规格原值 #C2C7D0 在禁用控件底色上只有 1.51:1，按 ADR 调深（第 12.10.6 节）
    expect(c.textDisabled).toBe('#828A99')
  })
  it('尺寸与第 12.10.3 节一致', () => {
    expect(tokens.layout.headerHeight).toBe(56)
    expect(tokens.layout.siderWidth).toBe(260)
    expect(tokens.layout.siderCollapsedWidth).toBe(64)
    expect(tokens.control.height).toBe(36)
    expect(tokens.control.heightSM).toBe(32)
    expect(tokens.control.heightLG).toBe(40)
    expect(tokens.radius).toEqual({ tag: 4, control: 6, card: 8, panel: 12 })
    expect(Object.values(tokens.space).every((v) => v % 4 === 0)).toBe(true)
    expect(tokens.motion.fast).toBe(150)
    expect(tokens.motion.slow).toBe(240)
  })
  it('字号与行高成对（第 12.10.2 节）', () => {
    expect(tokens.font.size).toEqual({ xs: 12, base: 14, md: 16, lg: 20, xl: 24, xxl: 30 })
    expect(tokens.font.lineHeight).toEqual({ xs: 20, base: 22, md: 24, lg: 28, xl: 32, xxl: 38 })
    expect(tokens.font.weight).toEqual({ regular: 400, medium: 500, semibold: 600 })
  })
})

describe('对比度（第 12.10.6 节：全部文字 / 背景组合 ≥ 4.5:1）', () => {
  const c = tokens.color
  const backgrounds = { bgLayout: c.bgLayout, bgContainer: c.bgContainer, bgSider: c.bgSider }
  const texts = {
    text: c.text,
    textSecondary: c.textSecondary,
    textTertiary: c.textTertiary,
    primary: c.primary,
    success: c.success,
    warning: c.warning,
    error: c.error,
  }
  for (const [tn, tv] of Object.entries(texts)) {
    for (const [bn, bv] of Object.entries(backgrounds)) {
      it(`${tn} on ${bn}`, () => {
        expect(contrastRatio(tv, bv)).toBeGreaterThanOrEqual(4.5)
      })
    }
  }
  it('测试版徽标文字 on 测试版底色', () => {
    expect(contrastRatio(c.envTestText, c.envTestBg)).toBeGreaterThanOrEqual(4.5)
  })
  it('测试版色带（非文字图形）与白底 ≥ 3:1', () => {
    expect(contrastRatio(c.envTest, c.bgContainer)).toBeGreaterThanOrEqual(3)
  })
  it('禁用文字 on 禁用控件底色（fillHover）与各背景 ≥ 3:1（看得清，仍明显弱于正文）', () => {
    for (const bg of [c.fillHover, c.bgContainer, c.bgLayout, c.bgSider]) {
      expect(contrastRatio(c.textDisabled, bg)).toBeGreaterThanOrEqual(3)
    }
    expect(contrastRatio(c.textDisabled, c.bgContainer)).toBeLessThan(contrastRatio(c.textTertiary, c.bgContainer))
  })
  it('焦点环与各背景 ≥ 3:1（WCAG 1.4.11 非文字对比度）', () => {
    for (const bg of [c.fillHover, c.bgContainer, c.bgLayout, c.bgSider]) {
      expect(contrastRatio(c.focusRing, bg)).toBeGreaterThanOrEqual(3)
    }
  })
  it('主色按钮白字 ≥ 4.5:1', () => {
    expect(contrastRatio('#FFFFFF', c.primary)).toBeGreaterThanOrEqual(4.5)
  })
  for (const [name, s] of Object.entries(STATUS_COLORS)) {
    it(`状态标签 ${name} 文字 on 底色`, () => {
      expect(contrastRatio(s.fg, s.bg)).toBeGreaterThanOrEqual(4.5)
    })
  }
})

describe('登录页品牌区 token（第 12.12.1 节）', () => {
  it('提供深色背景与插图配色，且不进入全局 CSS 变量', () => {
    expect(tokens.brandPanel.bgFrom).toMatch(/^#[0-9A-F]{6}$/i)
    expect(tokens.brandPanel.pills).toHaveLength(5)
    expect(Object.keys(cssVariables()).some((k) => k.includes('brand-panel'))).toBe(false)
  })

  it('登录页布局类与窄屏规则在组件样式中', () => {
    const css = componentCss(tokens)
    expect(css).toContain('.zk-login{')
    expect(css).toContain('.zk-login-hero{')
    expect(css).toMatch(/@media \(max-width:\d+px\)\{\.zk-login\{grid-template-columns:1fr/)
  })

  it('芯片选中态有明显的着色底与加粗（不只是改边框色），文字链接类弱化显示', () => {
    const css = componentCss(tokens)
    const sel = css.match(/\.zk-chip\[aria-pressed="true"\][^{]*\{([^}]*)\}/)?.[1] ?? ''
    expect(sel).toMatch(/background:color-mix\(in srgb, var\(--zk-color-primary\) \d+%/)
    expect(sel).toContain('font-weight:500')
    expect(sel).toContain('box-shadow:inset 0 0 0 1px')
    expect(css).toContain('.zk-text-link{')
  })

  it('焦点环一律用 color.focusRing（不用 antd 的浅色 colorPrimaryBorder）', () => {
    const css = componentCss(tokens)
    for (const m of css.matchAll(/:focus-visible[^{]*\{([^}]*)\}/g)) {
      expect(m[1]).toContain('var(--zk-color-focus-ring)')
    }
  })

  it('可点击目标至少 32×32；粗指针（触屏）至少 44×44', () => {
    const css = componentCss(tokens)
    for (const cls of ['.zk-chip', '.zk-text-link', '.zk-wb-more', '.zk-nav-back', '.zk-tap']) {
      const rule = css.match(new RegExp(`${cls.replace('.', '\\.')}\\{([^}]*)\\}`))?.[1] ?? ''
      expect(rule, cls).toMatch(/min-height:32px/)
    }
    const coarse = css.match(/@media \(pointer:coarse\)\{(.*)\}\s*$/m)?.[1] ?? ''
    expect(coarse).toContain('min-height:44px')
    expect(coarse).toContain('.zk-chip')
    expect(coarse).toContain('.ant-btn-icon-only')
  })

  it('主列 + 右侧栏布局的两列都能收缩到轨道宽度（长文本不撑出视口）', () => {
    const css = componentCss(tokens)
    expect(css).toContain('.zk-wb-columns>*{min-width:0;grid-template-columns:minmax(0,1fr);}')
  })
})
