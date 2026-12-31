import { describe, expect, it } from 'vitest'
import { antdTheme, effectivePrimary, focusRingColor } from './antdTheme.ts'
import { cssVar, cssVariables, cssVarsText } from './cssVars.ts'
import { statusColor } from './status.ts'
import { tokens } from './tokens.ts'

describe('antdTheme', () => {
  it('把 token 下发为 antd 主题：主色、背景、文字、控件高度、圆角', () => {
    const t = antdTheme(tokens)
    expect(t.token?.colorPrimary).toBe('#3358D4')
    expect(t.token?.colorBgLayout).toBe('#F5F6F8')
    expect(t.token?.colorText).toBe('#1D2129')
    expect(t.token?.colorTextTertiary).toBe(tokens.color.textTertiary)
    expect(t.token?.controlHeight).toBe(36)
    expect(t.token?.borderRadius).toBe(8)
    expect(t.token?.borderRadiusLG).toBe(12)
    expect(t.token?.fontSize).toBe(14)
    expect(t.token?.fontFamily).toBe(tokens.font.family)
    expect(t.token?.colorPrimaryHover).toBe(tokens.color.primaryHover)
    expect(t.token?.colorPrimaryActive).toBe(tokens.color.primaryActive)
    expect(t.token?.colorLinkHover).toBe(tokens.color.primaryHover)
    expect(t.token?.colorLinkActive).toBe(tokens.color.primaryActive)
    expect(t.token?.colorErrorHover).toBe(tokens.color.errorHover)
  })
  it('顶栏与侧边栏为浅色（禁止深色大色块）', () => {
    const t = antdTheme(tokens)
    expect(t.components?.Layout?.headerBg).toBe('#FFFFFF')
    expect(t.components?.Layout?.headerHeight).toBe(56)
    expect(t.components?.Layout?.siderBg).toBe('#FAFBFC')
    expect(t.components?.Menu?.itemBg).not.toMatch(/^#0/)
  })
  it('导航选中态为中性灰底 + 正文色（ADR-352：克制，不用主色大块）', () => {
    const t = antdTheme(tokens)
    expect(t.components?.Menu?.itemSelectedBg).toBe(tokens.color.fillActive)
    expect(t.components?.Menu?.itemSelectedColor).toBe(tokens.color.text)
    expect(t.components?.Menu?.itemHeight).toBe(tokens.control.heightSM + 2)
    expect(tokens.color.fillActive).not.toBe(tokens.color.fillHover)
  })
  it('对话框、抽屉圆角 16', () => {
    const t = antdTheme(tokens)
    expect(t.components?.Modal?.borderRadiusLG).toBe(16)
    expect(t.components?.Drawer?.borderRadiusLG).toBe(16)
  })
  it('branding.primaryColor 只替换主色', () => {
    const base = antdTheme(tokens)
    const t = antdTheme(tokens, { primaryColor: '#0F766E' })
    expect(t.token?.colorPrimary).toBe('#0F766E')
    expect(t.token?.colorLink).toBe('#0F766E')
    expect({
      ...t.token,
      colorPrimary: 0,
      colorLink: 0,
      colorInfo: 0,
      colorPrimaryBorder: 0,
      controlOutline: 0,
      colorPrimaryHover: 0,
      colorPrimaryActive: 0,
      colorLinkHover: 0,
      colorLinkActive: 0,
    }).toEqual({
      ...base.token,
      colorPrimary: 0,
      colorLink: 0,
      colorInfo: 0,
      colorPrimaryBorder: 0,
      controlOutline: 0,
      colorPrimaryHover: 0,
      colorPrimaryActive: 0,
      colorLinkHover: 0,
      colorLinkActive: 0,
    })
  })
  it('主色与白色对比度 < 3:1 时主色按钮文字改为 colorText', () => {
    expect(antdTheme(tokens, { primaryColor: '#FFD666' }).components?.Button?.primaryColor).toBe(tokens.color.text)
    expect(antdTheme(tokens, { primaryColor: '#0F766E' }).components?.Button?.primaryColor).toBe('#FFFFFF')
  })
  it('焦点环（antd 用 colorPrimaryBorder 画 outline）为主色；主色与背景对比度 < 3:1 时改为 colorText', () => {
    expect(antdTheme(tokens).token?.colorPrimaryBorder).toBe('#3358D4')
    expect(antdTheme(tokens, { primaryColor: '#0F766E' }).token?.colorPrimaryBorder).toBe('#0F766E')
    expect(antdTheme(tokens, { primaryColor: '#FFD666' }).token?.colorPrimaryBorder).toBe(tokens.color.text)
    expect(focusRingColor(tokens, '#FFD666')).toBe(tokens.color.text)
  })
  it('输入框 / 选择框聚焦：主色边框外再加 1px 焦点环色描边（合计 2px，≥ 3:1）', () => {
    const t = antdTheme(tokens)
    expect(t.token?.controlOutline).toBe('#3358D4')
    expect(t.token?.controlOutlineWidth).toBe(1)
    expect(t.components?.Input?.activeShadow).toBeUndefined()
  })
  it('非法的 primaryColor 被忽略', () => {
    expect(antdTheme(tokens, { primaryColor: 'red' }).token?.colorPrimary).toBe('#3358D4')
    expect(effectivePrimary(tokens, { primaryColor: '#12' })).toBe('#3358D4')
  })
})

describe('CSS 变量（--zk-*）', () => {
  const v = cssVariables(tokens)
  it('颜色、尺寸带单位，字重无单位', () => {
    expect(v['--zk-color-primary']).toBe('#3358D4')
    expect(v['--zk-color-text-tertiary']).toBe(tokens.color.textTertiary)
    expect(v['--zk-space-4']).toBe('16px')
    expect(v['--zk-layout-header-height']).toBe('56px')
    expect(v['--zk-font-size-base']).toBe('14px')
    expect(v['--zk-font-weight-semibold']).toBe('600')
    expect(v['--zk-motion-fast']).toBe('150ms')
    expect(v['--zk-radius-card']).toBe('12px')
    expect(v['--zk-radius-full']).toBe('9999px')
    expect(v['--zk-font-size-compact']).toBe('13px')
  })
  it('branding 覆盖主色变量与焦点环', () => {
    expect(cssVariables(tokens, { primaryColor: '#0F766E' })['--zk-color-primary']).toBe('#0F766E')
    expect(cssVariables(tokens, { primaryColor: '#0F766E' })['--zk-color-focus-ring']).toBe('#0F766E')
    expect(cssVariables(tokens, { primaryColor: '#FFD666' })['--zk-color-focus-ring']).toBe(tokens.color.text)
  })
  it('cssVar 返回 var() 引用；未知键报错', () => {
    expect(cssVar('color.text')).toBe('var(--zk-color-text)')
    expect(cssVar('layout.headerHeight')).toBe('var(--zk-layout-header-height)')
    expect(() => cssVar('color.nope' as never)).toThrow()
  })
  it('cssVarsText 生成 :root 规则', () => {
    const s = cssVarsText(tokens)
    expect(s.startsWith(':root{')).toBe(true)
    expect(s).toContain('--zk-color-bg-layout:#F5F6F8;')
  })
})

describe('StatusTag 自动配色（第 12.10.1 节）', () => {
  const sm = {
    initial: 'lead',
    transitions: [
      { from: ['lead'], to: 'requirement' },
      { from: ['requirement'], to: 'quoting' },
      { from: ['quoting'], to: 'won' },
      { from: ['*'], to: 'lost' },
    ],
  }
  it('x-zeokeel-ui.colors 指定时优先', () => {
    expect(statusColor('won', { colors: { won: 'purple' }, stateMachine: sm })).toBe('purple')
  })
  it('指定了不允许的颜色时按自动规则', () => {
    expect(statusColor('won', { colors: { won: '#ff0000' as never }, stateMachine: sm })).toBe('green')
  })
  it('initial 为 default', () => {
    expect(statusColor('lead', { stateMachine: sm })).toBe('default')
  })
  it('终态按名称：won/done/approved/closed/completed → green，lost/rejected/cancelled → red', () => {
    expect(statusColor('won', { stateMachine: sm })).toBe('green')
    expect(statusColor('lost', { stateMachine: sm })).toBe('red')
    const sm2 = {
      initial: 'draft',
      transitions: [
        { from: ['draft'], to: 'request_approved' },
        { from: ['draft'], to: 'is_cancelled' },
        { from: ['draft'], to: 'archived' },
      ],
    }
    expect(statusColor('request_approved', { stateMachine: sm2 })).toBe('green')
    expect(statusColor('is_cancelled', { stateMachine: sm2 })).toBe('red')
    expect(statusColor('archived', { stateMachine: sm2 })).toBe('blue')
  })
  it('中间状态为 blue；"*" 通配起点不使终态变为中间状态', () => {
    expect(statusColor('quoting', { stateMachine: sm })).toBe('blue')
    expect(statusColor('requirement', { stateMachine: sm })).toBe('blue')
  })
  it('名称像终态但仍有出边时为 blue', () => {
    const sm3 = {
      initial: 'a',
      transitions: [
        { from: ['a'], to: 'done' },
        { from: ['done'], to: 'a' },
      ],
    }
    expect(statusColor('done', { stateMachine: sm3 })).toBe('blue')
  })
  it('没有状态机也没有指定颜色时为 default', () => {
    expect(statusColor('x')).toBe('default')
  })
})

describe('密度（branding.density / 个人偏好）', () => {
  it('compact：控件高度 32、表格行高 36', () => {
    const t = antdTheme(tokens, null, { density: 'compact' })
    expect(t.token?.controlHeight).toBe(32)
    expect(t.components?.Table?.cellPaddingBlock).toBe((36 - 22) / 2)
  })
})

describe('全局样式', () => {
  it('包含字体栈、选中色、焦点环与减少动效', async () => {
    const { globalCss } = await import('./globalCss.ts')
    const s = globalCss(tokens)
    expect(s).toContain(tokens.font.family)
    expect(s).toContain('::selection')
    expect(s).toContain(':focus-visible{outline:2px solid var(--zk-color-focus-ring)')
    expect(s).toContain('prefers-reduced-motion')
    expect(s).toContain('tabular-nums')
  })
  it('页面背景跟随主题：html 与 body 都用布局底色（暗色下滚动过度或整页截图不露白）', async () => {
    const { globalCss } = await import('./globalCss.ts')
    const s = globalCss(tokens)
    expect(s).toMatch(/html\{[^}]*background:var\(--zk-color-bg-layout\)/)
  })
  it('搜索命中高亮 <mark> 用主色半透明底，不用浏览器默认的纯黄', async () => {
    const { globalCss } = await import('./globalCss.ts')
    const s = globalCss(tokens)
    expect(s).toMatch(/mark\{[^}]*background:color-mix\(in srgb, var\(--zk-color-primary\) \d+%, transparent\)/)
    expect(s).toMatch(/mark\{[^}]*color:inherit/)
  })
  it('表格固定操作列（.zk-col-actions）左侧始终有分隔阴影，表头不换行，不会看起来压住前一列（ADR-140）', async () => {
    const { globalCss } = await import('./globalCss.ts')
    const s = globalCss(tokens)
    expect(s).toMatch(/\.zk-col-actions\{[^}]*box-shadow:[^}]*var\(--zk-color-split\)/)
    expect(s).toMatch(/\.ant-table-thead>tr>th\.ant-table-cell\{[^}]*white-space:nowrap/)
  })
})

describe('样式辅助函数', async () => {
  const { hairline, ring, tint, px } = await import('./helpers.ts')
  it('hairline / ring / tint / px', () => {
    expect(hairline('red')).toBe('1px solid red')
    expect(hairline()).toBe('1px solid var(--zk-color-border)')
    expect(ring('blue', 2)).toBe('inset 0 0 0 2px blue')
    expect(tint('var(--x)', 12)).toBe('color-mix(in srgb, var(--x) 12%, transparent)')
    expect(px(56)).toBe('56px')
  })
})

describe('第八轮审计的全局交互样式（componentCss）', () => {
  it('品牌标志链接有焦点环；图标按钮与小文字按钮的点击目标至少 32px', async () => {
    const { componentCss } = await import('./componentCss.ts')
    const css = componentCss(tokens)
    expect(css).toMatch(/\.zk-brand:focus-visible\{[^}]*outline:2px solid/)
    expect(css).toMatch(/\.ant-btn\.ant-btn-icon-only\{[^}]*min-width:32px;min-height:32px/)
    expect(css).toMatch(/\.ant-btn\.ant-btn-sm:not\(\.ant-btn-icon-only\)\{[^}]*min-width:32px/)
  })
  it('触屏（粗指针）下图标按钮仍是 44px（选择器要盖过 32px 的桌面规则）', async () => {
    const { componentCss } = await import('./componentCss.ts')
    const css = componentCss(tokens)
    expect(css).toMatch(
      /@media \(pointer:coarse\)\{.*\.ant-btn\.ant-btn-icon-only,\.zk-icon-button\{min-width:44px;min-height:44px;\}/,
    )
  })
})
