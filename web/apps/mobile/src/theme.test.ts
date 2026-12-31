import { readdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { contrastRatio, darkTokens, mobileThemeVars, tokens } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import { mobileThemeCss } from './theme.tsx'

// 移动端注入平台主色（ADR-127）：antd-mobile 的 --adm-* 变量取自设计 token，登录按钮、Tab 栏不再是默认蓝。
const read = (p: string) => readFileSync(fileURLToPath(new URL(p, import.meta.url)), 'utf8')

describe('移动端主题', () => {
  it('全局根组件注入 MobileTheme（与桌面 token 同源）', () => {
    expect(read('./main.tsx')).toMatch(/<MobileTheme\b/)
  })
  it('样式表不再写死 antd-mobile 默认蓝作回退', () => {
    expect(read('./styles.css').toLowerCase()).not.toContain('#1677ff')
    expect(read('./styles.css').toLowerCase()).toContain(tokens.color.primary.toLowerCase())
  })
  it('公开表单标签用 4px 标签圆角，不再用 999px 胶囊（v3，ADR-553）', () => {
    expect(read('./public/public.css')).toMatch(/\.pf-tag \{[^}]*border-radius: var\(--zk-radius-tag\)/)
  })
})

// 暗色主题（ADR-147）：跟随个人偏好 theme（light / dark / system），antd-mobile 变量与 --zk-* 换为暗色 token。
describe('移动端暗色主题', () => {
  it('暗色规则文本：--zk-* 与 --adm-* 都取 darkTokens，并声明 color-scheme', () => {
    const css = mobileThemeCss('dark')
    expect(css).toContain(`--adm-color-background:${darkTokens.color.bgContainer};`)
    expect(css).toContain(`--adm-color-background-body:${darkTokens.color.bgLayout};`)
    expect(css).toContain(`--zk-color-text:${darkTokens.color.text};`)
    expect(css).toContain('color-scheme:dark')
    expect(mobileThemeCss('light')).toContain(`--adm-color-background:${tokens.color.bgContainer};`)
    expect(mobileThemeCss('light')).toContain('color-scheme:light')
  })
  it('应用站点的品牌主色在暗色下向白色提亮，与卡片底色对比度 ≥ 4.5:1', () => {
    const css = mobileThemeCss('dark', { primaryColor: '#1F3A93' })
    const primary = css.match(/--adm-color-primary:([^;]+);/)?.[1] ?? ''
    expect(primary).not.toBe('#1F3A93')
    expect(contrastRatio(primary, darkTokens.color.bgContainer)).toBeGreaterThanOrEqual(4.5)
  })
  it('对比度：正文、次要文字、弱文字、主色在卡片与页面底色上 ≥ 4.5:1；主按钮文字 ≥ 4.5:1', () => {
    const v = mobileThemeVars(darkTokens)
    const bgs = [v['--adm-color-background'], v['--adm-color-background-body']]
    for (const fg of ['--adm-color-text', '--adm-color-text-secondary', '--adm-color-weak', '--adm-color-primary']) {
      for (const bg of bgs) expect(contrastRatio(v[fg] ?? '', bg ?? ''), `${fg} / ${bg}`).toBeGreaterThanOrEqual(4.5)
    }
    expect(
      contrastRatio(v['--adm-color-text-light-solid'] ?? '', v['--adm-color-primary'] ?? ''),
    ).toBeGreaterThanOrEqual(4.5)
    // 危险色（退出登录、删除）在暗色卡片上同样可读
    expect(contrastRatio(v['--adm-color-danger'] ?? '', v['--adm-color-background'] ?? '')).toBeGreaterThanOrEqual(4.5)
  })
  it('样式表的底色都走变量，不写死白底（暗色下不露白）', () => {
    const css = read('./styles.css').toLowerCase()
    expect(css).not.toMatch(/background:\s*#fff(fff)?\s*;/)
    expect(css).toMatch(/body\s*\{[^}]*background:\s*var\(--adm-color-background-body/)
  })
  it('只引用主题里定义了的 --adm-* 变量（未定义时会退回写死的浅色，暗色下看不清）', () => {
    const builtin = read('../node_modules/antd-mobile/es/global/theme-default.css')
    const defined = new Set([...`${mobileThemeCss('dark')}${builtin}`.matchAll(/(--adm-[\w-]+)\s*:/g)].map((m) => m[1]))
    const used = [...read('./styles.css').matchAll(/var\((--adm-[\w-]+)/g)].map((m) => m[1])
    expect(used.filter((v) => !defined.has(v))).toEqual([])
  })
})

// fix8 X1：NoticeBar 的底色在深色下不再是写死的浅色——主题规则里覆盖了源码用到的每一种颜色，
// 也覆盖了 antd-mobile 自带样式里所有写死颜色的 NoticeBar 变体（以后新用一种颜色也不会漏）。
describe('NoticeBar 深色底色（fix8 X1）', () => {
  const css = mobileThemeCss('dark')
  it('主题规则注入了令牌化的 NoticeBar 颜色', () => {
    expect(css).toContain(`.adm-notice-bar.adm-notice-bar-info{--background-color:${darkTokens.status.blue.bg};`)
    expect(css).not.toMatch(/#d0e4ff/i)
  })
  it('守卫：antd-mobile 里写死颜色的每个 NoticeBar 变体都被主题覆盖', () => {
    const builtin = read('../node_modules/antd-mobile/es/components/notice-bar/notice-bar.css')
    const variants = [...builtin.matchAll(/\.adm-notice-bar\.adm-notice-bar-(\w+)\s*\{/g)].map((m) => m[1])
    expect(variants.length).toBeGreaterThan(0)
    for (const v of variants) expect(css, v).toContain(`:root .adm-notice-bar.adm-notice-bar-${v}{`)
  })
  it('守卫：源码里用到的 NoticeBar color 都有令牌化规则', () => {
    const files = readdirSync(fileURLToPath(new URL('.', import.meta.url)), {
      recursive: true,
      encoding: 'utf8',
    }).filter((f) => f.endsWith('.tsx') && !f.includes('.test.'))
    const colors = new Set<string>()
    for (const f of files) {
      const src = read(`./${f}`)
      for (const m of src.matchAll(/<NoticeBar\b[^>]*?\bcolor="(\w+)"/gs)) colors.add(m[1] ?? '')
    }
    expect(colors.size).toBeGreaterThan(0)
    for (const c of colors) expect(css, c).toContain(`:root .adm-notice-bar.adm-notice-bar-${c}{`)
  })
})

// 液态玻璃（ADR-439）：手机上同一套玻璃变量，顶栏、标签栏与弹层半透明（模糊比桌面小），减少透明度时为实底。
describe('移动端玻璃', () => {
  it('主题规则带玻璃变量与 "减少透明度" 的实底回退', () => {
    const css = mobileThemeCss('light')
    expect(css).toContain('--zk-glass-menu:')
    expect(css).toContain('html[data-zk-glass="off"]')
  })
  it('样式表：顶栏、标签栏、弹层只在开启玻璃时半透明；模糊用全站玻璃的轻模糊变量（ADR-478），标签栏带顶部细高光', () => {
    const css = read('./styles.css')
    expect(css).toMatch(/html\[data-zk-glass="on"\] \.m-navbar/)
    expect(css).toMatch(/backdrop-filter: blur\(var\(--zk-glass-blur-nav\)\)/)
    expect(css).toMatch(/backdrop-filter: blur\(var\(--zk-glass-blur-overlay\)\)/)
    expect(css).not.toMatch(/blur\(12px\)/)
    expect(css).toMatch(/\.m-tabbar \{[^}]*inset 0 1px 0 var\(--zk-glass-rim-hi\)/)
    expect(css).toMatch(/html\[data-zk-bg="image"\] body/)
  })
})
