import { cssVar } from './cssVars.ts'

/** 1px 细线边框（border 简写）；默认 colorBorder。 */
export function hairline(color: string = cssVar('color.border')): string {
  return `1px solid ${color}`
}

/** 1px 内描边（box-shadow），不占布局尺寸。 */
export function ring(color: string = cssVar('color.border'), width = 1): string {
  return `inset 0 0 0 ${width}px ${color}`
}

/** 颜色按百分比与透明混合（浅色底、描边）。 */
export function tint(color: string, percent: number): string {
  return `color-mix(in srgb, ${color} ${percent}%, transparent)`
}

/** 像素值（供 lineHeight 等需要字符串的属性）。 */
export function px(n: number): string {
  return `${n}px`
}
