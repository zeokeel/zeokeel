import { describe, expect, it } from 'vitest'
import { contrastRatio, relativeLuminance } from './contrast.ts'
import { AMBIENT_BOUNDS, FILTERED_LAYERS, GLASS, GLASS_SIZES, glassCss, tintAlpha } from './glass.ts'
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
    it(`${t.scheme}：内容层（卡片、表格、表单、对话正文）近实底；弹层与抽屉不低于下拉；侧栏是最通透的导航层`, () => {
      expect(floor.sheet).toBeGreaterThanOrEqual(92)
      expect(floor.panel).toBeGreaterThanOrEqual(floor.menu)
      expect(floor.menu).toBeGreaterThanOrEqual(80)
      expect(floor.shell).toBeLessThan(floor.menu)
      expect(FILTERED_LAYERS).not.toContain('sheet')
      expect(FILTERED_LAYERS).not.toContain('open')
    })
    it(`${t.scheme}：纯色背景的环境光上，设计下限仍让各层文字 ≥ 4.5:1（液态玻璃默认主题，ADR-442）`, () => {
      const amb = AMBIENT_BOUNDS[t.scheme]
      expect(amb[0]).not.toBe(amb[1])
      const blurred = amb.map((b) => saturateHex(b, GLASS[t.scheme].saturate))
      for (const surface of ['shell', 'sheet', 'menu', 'panel', 'open'] as const) {
        for (const tint of glassTints(t)[surface]) {
          for (const u of FILTERED_LAYERS.includes(surface) ? blurred : amb) {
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
              // 内容层与敞开区域没有模糊与饱和度滤镜，直接叠在背景上
              const under = FILTERED_LAYERS.includes(surface) ? saturateHex(edge, GLASS[t.scheme].saturate) : edge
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
      expect(GLASS[t.scheme].floor.shell).toBeLessThanOrEqual(56)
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

/** 取出某条规则（选择器后紧跟的声明块）；选择器按原样匹配。 */
function rule(css: string, selectorPart: string): string[] {
  const out: string[] = []
  const re = /([^{}]+)\{([^{}]*)\}/g
  for (let m = re.exec(css); m; m = re.exec(css)) {
    if ((m[1] as string).includes(selectorPart)) out.push(m[2] as string)
  }
  return out
}

describe('材质参数（ADR-478：透镜为主、模糊为辅，尺寸越大越厚）', () => {
  for (const t of [tokens, darkTokens]) {
    const g = GLASS[t.scheme]
    it(`${t.scheme}：模糊轻（4–10px），中间基本通透；控件 < 导航 < 浮层`, () => {
      for (const size of GLASS_SIZES) {
        expect(g.blur[size]).toBeGreaterThanOrEqual(4)
        expect(g.blur[size]).toBeLessThanOrEqual(10)
      }
      expect(g.blur.control).toBeLessThan(g.blur.nav)
      expect(g.blur.nav).toBeLessThanOrEqual(g.blur.overlay)
      expect(g.saturate).toBeLessThanOrEqual(1.3)
    })
    it(`${t.scheme}：透镜（边缘位移）随尺寸加强，位移带宽度有上限`, () => {
      expect(g.lens.control.scale).toBeLessThan(g.lens.nav.scale)
      expect(g.lens.nav.scale).toBeLessThan(g.lens.overlay.scale)
      for (const size of GLASS_SIZES) {
        expect(g.lens[size].bezel).toBeGreaterThanOrEqual(6)
        expect(g.lens[size].bezel).toBeLessThanOrEqual(28)
      }
    })
    it(`${t.scheme}：着色只给主操作；主色玻璃的不透明度让按钮文字在最亮 / 最暗背景上 ≥ 4.5:1`, () => {
      const a = tintAlpha(t)
      expect(a).toBeLessThan(100)
      for (const under of ['#FFFFFF', '#000000', t.color.bgLayout, t.color.bgContainer]) {
        const c = compositeHex(t.color.primary, under, a)
        expect(contrastRatio(t.color.textOnPrimary, c), `${under} → ${c}`).toBeGreaterThanOrEqual(4.5)
      }
    })
  }
  it('深浅色分开调参', () => {
    expect(GLASS.dark.edge).not.toBe(GLASS.light.edge)
    expect(GLASS.dark.shadow.overlay).not.toBe(GLASS.light.shadow.overlay)
  })
})

describe('glassCss', () => {
  const css = glassCss(tokens)
  const dark = glassCss(darkTokens)
  it('只在开启玻璃时生效；不支持 backdrop-filter、系统要求减少透明度、本人选择减少透明度时为实底', () => {
    expect(css).toContain('html[data-zk-glass="on"]')
    expect(css).toMatch(/@supports not \(\(backdrop-filter:blur\(1px\)\) or \(-webkit-backdrop-filter:blur\(1px\)\)\)/)
    expect(css).toContain('prefers-reduced-transparency:reduce')
    expect(css).toMatch(/html\[data-zk-glass="off"\]\{[^}]*--zk-glass-shell:100% !important/)
    expect(css).toMatch(/--zk-glass-ambient:none !important/)
  })
  it('导航 / 控件层是玻璃：侧栏、对话输入框、下拉、选择框、气泡、日期面板、对话框、抽屉、GlassSurface', () => {
    for (const sel of [
      '.zk-shell-sider',
      '.zk-ai-composer',
      '.ant-dropdown-menu',
      '.ant-select-dropdown',
      '.ant-popover-container',
      '.ant-picker-panel-container',
      '.ant-modal-container',
      '.ant-drawer-section',
      '.zk-glass',
    ]) {
      expect(rule(css, `${sel}::before`).join(';'), sel).toMatch(/backdrop-filter:/)
    }
  })
  it('内容层不是玻璃：卡片、区块、表格、输入框、默认按钮、首页卡片没有背景模糊', () => {
    for (const sel of [
      '.zk-card',
      '.zk-section',
      '.ant-card',
      '.ant-input',
      '.ant-btn-default',
      '.zk-home-tile',
      '.zk-ai-thread',
    ]) {
      for (const body of rule(css, sel)) expect(body, sel).not.toMatch(/backdrop-filter:(?!none)/)
    }
    expect(rule(css, ':is(.zk-card,.zk-section,.ant-card)').join(';')).toContain('var(--zk-color-bg-container)')
  })
  it('玻璃面（::before）只做背景滤镜，外投影在宿主上（Chromium 会把带 backdrop-filter 元素的外阴影裁出硬边）', () => {
    const lens = rule(css, '.zk-glass::before').join(';')
    expect(lens).toMatch(/z-index:-1/)
    expect(lens).not.toMatch(/box-shadow:[^;]*(?<!inset )0 \d+px \d+px -/)
    expect(css).toMatch(/isolation:isolate/)
  })
  it('透镜：位移滤镜由运行时按元素尺寸写入 --zk-glass-lens（只在 immersive 档位），缺省为空', () => {
    expect(css).toContain('var(--zk-glass-lens,)')
    // 非 immersive 档位：玻璃面上把继承来的位移滤镜清掉（宿主内联值也被覆盖）
    expect(css).toMatch(
      /html:not\(\[data-zk-glass-tier="immersive"\]\)[^{]*::before[^{]*\{[^}]*--zk-glass-lens:initial/,
    )
  })
  it('高光沿边缘：环形描边（遮罩只留 1px）顶部最亮、底部弱反光；指针光为跟随指针的径向渐变', () => {
    const rim = rule(css, '.zk-glass::after').join(';')
    expect(rim).toMatch(/conic-gradient\(from var\(--zk-glass-angle\)/)
    expect(rim).toMatch(/mask-composite:exclude/)
    expect(css).toMatch(/radial-gradient\(.{0,80}?at var\(--zk-glass-px[^)]*\) var\(--zk-glass-py/)
  })
  it('交互：按压弹性（spring 回弹）、光从触点扩散；静止时安静（指针光强度为 0）', () => {
    expect(css).toMatch(/--zk-glass-spring:cubic-bezier\(0\.3\d*,1\.[3-9]\d*,/)
    expect(css).toContain('@property --zk-glass-lit')
    expect(css).toContain('@property --zk-glass-press')
    expect(css).toMatch(/\[data-zk-press\][^{]*\{[^}]*transform:scale\(0\.9\d+\)/)
  })
  it('凝结进场：动画 --zk-glass-k（模糊、着色与透镜强度）与缩放，弹层的外层不做整体淡入', () => {
    expect(css).toContain('@property --zk-glass-k')
    expect(css).toMatch(/@keyframes zk-glass-condense\{[^@]*--zk-glass-k:0/)
    const frames = css.slice(css.indexOf('@keyframes zk-glass-condense{'))
    expect(frames.slice(0, frames.indexOf('}}') + 2)).not.toMatch(/opacity/)
    expect(css).toMatch(/blur\(calc\(var\(--zk-glass-blur-\w+\) \* var\(--zk-glass-k\)\)\)/)
    // 弹层外层不做缩放：定位按外层的实际尺寸计算，缩放会让弹层先停在别处、动画结束后再跳回（漂移）
    const enterRule = css.split('\n').find((l) => l.includes('-enter') && l.includes('zk-glass-condense')) ?? ''
    expect(enterRule).not.toContain('zk-glass-pop')
    expect(enterRule).toContain('transform:none !important')
    expect(css).toMatch(/-enter[^{]*ant-popover-container[^{]*\)\{animation:zk-glass-pop/)
  })
  it('焦点光感：窗口失焦时玻璃退后（边缘光变暗），元素聚焦时边缘光加亮并带主题色光晕', () => {
    expect(css).toMatch(/html\[data-zk-window="blur"\][^{]*\{[^}]*--zk-glass-rim:0\.\d+/)
    expect(css).toMatch(/:focus-within[^{]*\{[^}]*--zk-glass-rim:1\.\d+/)
    expect(css).toMatch(/:focus-within[^{]*\{[^}]*color-mix\(in srgb,var\(--zk-color-primary\)/)
  })
  it('自适应阴影：内容滚到工具条下方时阴影加深（阴影透明度随 --zk-glass-depth 变化）', () => {
    expect(css).toMatch(/html\[data-zk-scrolled="true"\][^{]*\{[^}]*--zk-glass-depth:1/)
    expect(GLASS.light.shadow.nav).toContain('var(--zk-glass-depth)')
  })
  it('滚动边缘：工具条下方用遮罩渐隐，不硬切', () => {
    expect(rule(css, '.zk-shell-pagebar::before').join(';')).toMatch(/mask-image:linear-gradient/)
  })
  it('着色主按钮：主色按不透明度混合（保留通透与高光），其余按钮不着色', () => {
    const p = rule(css, '.ant-btn-primary:not(:disabled)').join(';')
    expect(p).toContain('color-mix(in srgb,var(--zk-color-primary) var(--zk-glass-tint),transparent)')
    expect(p).toMatch(/inset 0 1px 0/)
    expect(css).not.toMatch(/\.ant-btn-default[^{]*\{[^}]*backdrop-filter/)
  })
  it('Regular 与 Clear 不混用：Clear 只在背景图模式用于外壳导航层，并叠暗化层', () => {
    expect(css).toMatch(/html\[data-zk-glass="on"\]\[data-zk-bg="image"\][^{]*\{[^}]*--zk-glass-clear-dim:/)
    expect(css).toContain('var(--zk-glass-clear-dim,none)')
  })
  it('环境光：只在纯色背景下铺在页面背后；immersive 档位缓慢呼吸，adaptive 档位静止', () => {
    expect(css).toMatch(/html\[data-zk-glass="on"\]:not\(\[data-zk-bg="image"\]\)/)
    expect(css).toContain('@keyframes zk-ambient-breathe')
    expect(css).toMatch(/\[data-zk-glass-tier="immersive"\][^{]*body::before\{[^}]*animation:zk-ambient-breathe/)
  })
  it('可访问性：增强对比为黑白描边与实底；减少动效去掉弹性、流光与呼吸', () => {
    expect(css).toContain('@media (prefers-contrast:more)')
    const reduce = css.slice(css.indexOf('@media (prefers-reduced-motion:reduce)'))
    expect(reduce).toMatch(/transform:none/)
    expect(reduce).toMatch(/animation:none/)
  })
  it('暗色与浅色输出不同的边缘与阴影', () => {
    expect(dark).not.toBe(css)
  })
  it('不写死 antd 以外的颜色：底色一律由 --zk-* 变量混合', () => {
    expect(css).toContain(
      'color-mix(in srgb,var(--zk-color-bg-elevated) calc(var(--zk-glass-menu) * var(--zk-glass-k)),transparent)',
    )
  })
  it('体积可控（进首屏）：材质样式 < 24KB（选择器重复多，gzip 后约 3KB）', () => {
    expect(css.length).toBeLessThan(24000)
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

describe('弹层消散（ADR-478 第 8 条）', () => {
  it('正在消散的弹层不接收指针事件，不挡住下面的点击', () => {
    const css = glassCss(tokens)
    expect(css).toMatch(/\[class\*="-leave"\]\{[^}]*pointer-events:none/)
  })
})

describe('v3：玻璃模式不强制按钮为胶囊（ADR-553）', () => {
  it('沉浸外观下按钮仍走 8px 控件圆角，不再被全局改成 999px', () => {
    const css = glassCss(tokens)
    expect(css).not.toContain('border-radius:999px')
    expect(css).not.toMatch(/\.ant-btn[^{]*\{[^}]*border-radius\s*:\s*999px/)
  })
})
