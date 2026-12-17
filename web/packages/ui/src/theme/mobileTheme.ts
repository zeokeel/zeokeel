import { type BrandingTheme, effectivePrimary } from './antdTheme.ts'
import { tokens as defaultTokens, type Tokens } from './tokens.ts'

/**
 * antd-mobile 5 的主题变量（--adm-*），与桌面端同一份 token（第 12.10 节、ADR-127）：
 * 移动端全局注入一次，应用站点再以 branding 主色覆盖；不再出现 antd-mobile 默认蓝 #1677ff。
 */
export function mobileThemeVars(t: Tokens = defaultTokens, branding?: BrandingTheme | null): Record<string, string> {
  const c = t.color
  const primary = effectivePrimary(t, branding)
  return {
    '--adm-color-primary': primary,
    '--adm-color-success': c.success,
    '--adm-color-warning': c.warning,
    '--adm-color-danger': c.error,
    '--adm-color-text': c.text,
    '--adm-color-text-secondary': c.textSecondary,
    '--adm-color-weak': c.textTertiary,
    '--adm-color-light': c.textDisabled,
    '--adm-color-border': c.border,
    '--adm-border-color': c.border,
    '--adm-color-box': c.fillHover,
    '--adm-color-background': c.bgContainer,
    '--adm-color-background-body': c.bgLayout,
    '--adm-color-text-light-solid': c.textOnPrimary,
    // 主色的浅色底（选中态、标签底色）
    '--adm-color-wathet': `color-mix(in srgb, ${primary} 12%, ${c.bgContainer})`,
    '--adm-font-family': t.font.family,
  }
}

/** `:root:root{…}` 规则文本：选择器比 antd-mobile 自带的 `:root` 更具体，与样式注入顺序无关。 */
export function mobileThemeText(
  t: Tokens = defaultTokens,
  branding?: BrandingTheme | null,
  selector = ':root:root',
): string {
  const body = Object.entries(mobileThemeVars(t, branding))
    .map(([k, v]) => `${k}:${v};`)
    .join('')
  return `${selector}{${body}}`
}

/** NoticeBar 各颜色对应的状态色板（与 StatusTag 同源；fix8 X1）。 */
const NOTICE_BAR_STATUS = { info: 'blue', alert: 'orange', success: 'green', error: 'red' } as const

/**
 * antd-mobile 组件里写死颜色的部分改走设计令牌（fix8 X1）。NoticeBar 的 info / alert / success 底色是写死的浅色，
 * 深色模式下成了浅色块；error 是实心红配白字。统一用状态色板的 fg / bg / border（明暗两套，对比度 ≥ 4.5:1）。
 * 选择器前加 `:root ` 比 antd-mobile 自带的两类选择器更具体，与样式注入顺序无关。
 */
export function mobileComponentText(t: Tokens = defaultTokens): string {
  const rule = (sel: string, p: { fg: string; bg: string; border: string }) =>
    `:root ${sel}{--background-color:${p.bg};--border-color:${p.border};--text-color:${p.fg};}`
  let out = rule('.adm-notice-bar', t.status.default)
  for (const [color, status] of Object.entries(NOTICE_BAR_STATUS)) {
    out += rule(`.adm-notice-bar.adm-notice-bar-${color}`, t.status[status])
  }
  return out
}
