import { describe, expect, it } from 'vitest'
import { contrastRatio, relativeLuminance } from './contrast.ts'
import { AMBIENT_BOUNDS, GLASS, glassCss } from './glass.ts'
import {
  backdropBounds,
  compositeHex,
  glassLevels,
  glassTexts,
  glassTints,
  glassVars,
  grayOfLuminance,
  pageScrim,
  requiredAlpha,
  saturateHex,
  surfaceTexts,
  UNDER_OVERLAY,
} from './glassLevels.ts'
import { darkTokens, tokens } from './tokens.ts'

describe('玻璃材质的颜色计算', () => {
  it('compositeHex：前景按不透明度（%）叠在背景上', () => {
    expect(compositeHex('#FFFFFF', '#000000', 100)).toBe('#FFFFFF')
    expect(compositeHex('#FFFFFF', '#000000', 0)).toBe('#000000')
    expect(compositeHex('#FFFFFF', '#000000', 50)).toBe('#808080')
  })
  it('saturateHex：1 不变；灰色不受影响；>1 时彩色更鲜艳', () => {
    expect(saturateHex('#3358D4', 1)).toBe('#3358D4')
    expect(saturateHex('#808080', 1.4)).toBe('#808080')
    const [r, , b] = [1, 3, 5].map((i) => Number.parseInt(saturateHex('#6080C0', 1.5).slice(i, i + 2), 16))
    expect(b).toBeGreaterThan(0xc0)
    expect(r).toBeLessThan(0x60)
  })
  it('grayOfLuminance：得到给定相对亮度的灰色', () => {
    for (const l of [0, 0.05, 0.2, 0.5, 0.9, 1]) {
      expect(relativeLuminance(grayOfLuminance(l))).toBeCloseTo(l, 2)
    }
  })
  it('requiredAlpha：文字在 "玻璃色叠在背景上" 的合成色上全部 ≥ 目标对比度的最小不透明度', () => {
    const texts = glassTexts(tokens)
    const a = requiredAlpha('#FFFFFF', '#000000', texts)
    expect(a).toBeGreaterThan(90)
    const c = compositeHex('#FFFFFF', '#000000', a)
    for (const t of texts) expect(contrastRatio(t, c)).toBeGreaterThanOrEqual(4.5)
    // 少 1% 就不够
    const below = compositeHex('#FFFFFF', '#000000', a - 1)
    expect(texts.some((t) => contrastRatio(t, below) < 4.5)).toBe(true)
    // 背景本身就够亮时为 0
    expect(requiredAlpha('#FFFFFF', '#FFFFFF', texts)).toBe(0)
  })
})

describe('各层不透明度（ADR-435）', () => {
  for (const t of [tokens, darkTokens]) {
    const floor = GLASS[t.scheme].floor
    it(`${t.scheme}：纯色背景时为设计下限；浮层压在界面实色上（模糊后）也 ≥ 4.5:1`, () => {
      expect(glassLevels(t, null)).toEqual(floor)
      for (const surface of ['menu', 'panel'] as const) {
        for (const tint of glassTints(t)[surface]) {
          for (const under of UNDER_OVERLAY(t)) {
            const c = compositeHex(tint, under, floor[surface])
            for (const text of glassTexts(t)) expect(contrastRatio(text, c)).toBeGreaterThanOrEqual(4.5)
          }
        }
      }
    })
    it(`${t.scheme}：内容层（表格、表单、对话正文）接近实底，弹层与抽屉不低于下拉`, () => {
      expect(floor.panel).toBeGreaterThanOrEqual(floor.menu)
      expect(floor.menu).toBeGreaterThanOrEqual(80)
      expect(floor.shell).toBeGreaterThanOrEqual(50)
    })
    it(`${t.scheme}：纯色背景的环境光上，设计下限仍让各层文字 ≥ 4.5:1（液态玻璃默认主题，ADR-442）`, () => {
      const amb = AMBIENT_BOUNDS[t.scheme]
      expect(amb[0]).not.toBe(amb[1])
      const blurred = amb.map((b) => saturateHex(b, GLASS[t.scheme].saturate))
      for (const surface of ['shell', 'sheet', 'menu', 'panel', 'open'] as const) {
        for (const tint of glassTints(t)[surface]) {
          for (const u of surface === 'open' ? amb : blurred) {
            const c = compositeHex(tint, u, floor[surface])
            for (const text of surfaceTexts(t, surface)) {
              expect(contrastRatio(text, c), `${surface} ${text} on ${c}`).toBeGreaterThanOrEqual(4.5)
            }
          }
        }
      }
    })
    it(`${t.scheme}：任意背景（黑到白）都能把各层提高到满足 4.5:1`, () => {
      for (const bounds of [
        ['#000000', '#000000'],
        ['#FFFFFF', '#FFFFFF'],
        ['#000000', '#FFFFFF'],
      ] as const) {
        const lv = glassLevels(t, bounds)
        for (const surface of ['shell', 'sheet', 'menu', 'panel', 'open'] as const) {
          expect(lv[surface]).toBeGreaterThanOrEqual(floor[surface])
          for (const tint of glassTints(t)[surface]) {
            for (const edge of bounds) {
              // 敞开区域没有模糊与饱和度滤镜，直接叠在背景上
              const under = surface === 'open' ? edge : saturateHex(edge, GLASS[t.scheme].saturate)
              const c = compositeHex(tint, under, lv[surface])
              for (const text of surfaceTexts(t, surface)) expect(contrastRatio(text, c)).toBeGreaterThanOrEqual(4.5)
            }
          }
        }
      }
    })
  }
})

describe('敞开区域与侧栏（ADR-435 第 5 条）', () => {
  for (const t of [tokens, darkTokens]) {
    it(`${t.scheme}：敞开区域（AI 首页、对话页）底色为页面色、设计下限 0；侧栏下限低于内容层以外的浮层`, () => {
      expect(GLASS[t.scheme].floor.open).toBe(0)
      expect(glassTints(t).open).toEqual([t.color.bgLayout])
      expect(GLASS[t.scheme].floor.shell).toBeLessThanOrEqual(60)
      expect(glassVars(glassLevels(t, null))['--zk-glass-open']).toBe('0%')
    })
    it(`${t.scheme}：侧栏与敞开区域只出现正文、次要文字与链接（辅助说明改用次要文字色）；其余层四种文字`, () => {
      const c = t.color
      expect(surfaceTexts(t, 'open')).toEqual([c.text, c.textSecondary, c.primary])
      expect(surfaceTexts(t, 'shell')).toEqual([c.text, c.textSecondary, c.primary])
      for (const s of ['sheet', 'menu', 'panel'] as const) expect(surfaceTexts(t, s)).toEqual(glassTexts(t))
    })
    it(`${t.scheme}：减少透明度时敞开区域也为实底`, () => {
      expect(glassCss(t)).toMatch(/html\[data-zk-glass="off"\]\{[^}]*--zk-glass-open:100% !important/)
    })
  }
})

describe('自定义背景的亮度范围（ADR-436）', () => {
  it('模糊不足 8px 时按最坏情况（纯黑与纯白）计算', () => {
    expect(backdropBounds(tokens, { min: 0.3, max: 0.6 }, 0, 0)).toEqual(['#000000', '#FFFFFF'])
  })
  it('模糊后按亮度统计；暗化把两端都向页面底色拉近', () => {
    const [lo, hi] = backdropBounds(tokens, { min: 0.2, max: 0.6 }, 16, 0)
    expect(relativeLuminance(lo)).toBeCloseTo(0.2, 2)
    expect(relativeLuminance(hi)).toBeCloseTo(0.6, 2)
    const [lo2] = backdropBounds(tokens, { min: 0.2, max: 0.6 }, 16, 50)
    expect(relativeLuminance(lo2)).toBeGreaterThan(0.2)
    const lvPlain = glassLevels(tokens, backdropBounds(tokens, { min: 0.2, max: 0.6 }, 16, 0))
    const lvDim = glassLevels(tokens, backdropBounds(tokens, { min: 0.2, max: 0.6 }, 16, 60))
    expect(lvDim.sheet).toBeLessThanOrEqual(lvPlain.sheet)
  })
})

describe('glassCss', () => {
  const css = glassCss(tokens)
  it('只在开启玻璃时给浮层加模糊；不支持 backdrop-filter、系统要求减少透明度、本人选择减少透明度时为实底', () => {
    expect(css).toContain('html[data-zk-glass="on"]')
    expect(css).toContain('backdrop-filter')
    expect(css).toMatch(/@supports not \(\(backdrop-filter:blur\(1px\)\) or \(-webkit-backdrop-filter:blur\(1px\)\)\)/)
    expect(css).toContain('prefers-reduced-transparency:reduce')
    expect(css).toMatch(/html\[data-zk-glass="off"\]\{[^}]*--zk-glass-shell:100% !important/)
  })
  it('窄屏模糊半径更小', () => {
    expect(css).toContain(`--zk-glass-blur:${GLASS.light.blurNarrow}px`)
    expect(GLASS.light.blurNarrow).toBeLessThan(GLASS.light.blur)
  })
  it('默认即液态玻璃（ADR-442）：外壳、首页玻璃卡、卡片/区块、浮层与输入框都在首屏样式里，且不依赖背景图', () => {
    expect(css).toMatch(/\.zk-shell-sider\{[^}]*--zk-glass-shell/)
    expect(css).toMatch(/\.zk-shell\[data-full="true"\] \.zk-shell-col\{[^}]*--zk-glass-open/)
    expect(css).toContain('.zk-home-tile')
    expect(css).toContain('.zk-ai-composer')
    expect(css).toContain(':is(.zk-card,.zk-section,.ant-card)')
    expect(css).toContain('.ant-btn-primary:not(:disabled)')
    expect(css).toMatch(/@media \(min-width:900px\)/)
  })
  it('纯色背景的环境光只在不使用背景图时铺在页面背后，并可漂移（尊重减少动效由全局样式关闭）', () => {
    expect(css).toMatch(/html\[data-zk-glass="on"\]:not\(\[data-zk-bg="image"\]\)/)
    expect(css).toContain('--zk-glass-ambient')
    expect(css).toContain('@keyframes zk-ambient-drift')
  })
  it('对话页的玻璃正文卡与底部输入框之间留出间距（第九轮复走查：两张玻璃卡黏在一起）', () => {
    expect(css).toMatch(/\.zk-shell\[data-full="true"\] \.zk-ai-thread\{[^}]*margin-bottom:var\(--zk-space-3\)/)
  })
  it('减少透明度 / 不支持 backdrop-filter 时：各层 100% 实底、关掉环境光与高光', () => {
    expect(css).toMatch(/--zk-glass-card:100% !important/)
    expect(css).toMatch(/--zk-glass-ambient:none !important/)
    expect(css).toMatch(/--zk-glass-sheen:none !important/)
  })
  it('不写死 antd 以外的颜色：底色一律由 --zk-* 变量混合', () => {
    expect(css).toContain('color-mix(in srgb,var(--zk-color-bg-elevated) var(--zk-glass-menu),transparent)')
  })
  it('体积可控（进首屏，ADR-435、442）：液态玻璃默认主题的样式约 11KB（gzip 约 2–3KB），首屏余量充足', () => {
    expect(css.length).toBeLessThan(12000)
  })
})

describe('移动端页面遮罩（ADR-439）', () => {
  it('没有背景时为 0；有背景时页面底色叠到让文字 ≥ 4.5:1', () => {
    expect(pageScrim(tokens, null)).toBe(0)
    for (const t of [tokens, darkTokens]) {
      const bounds = ['#000000', '#FFFFFF'] as const
      const a = pageScrim(t, bounds)
      for (const b of bounds) {
        const c = compositeHex(t.color.bgLayout, saturateHex(b, GLASS[t.scheme].saturate), a)
        for (const text of glassTexts(t)) expect(contrastRatio(text, c)).toBeGreaterThanOrEqual(4.5)
      }
    }
  })
})
