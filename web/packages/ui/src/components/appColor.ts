// 应用图标的缺省配色（ADR-289）：没有设置主色与 Logo 的应用按显示名稳定取色，同一应用处处同色。
import { APP_COLOR_PALETTE } from '../theme/appPalette.ts'

export { APP_COLOR_PALETTE }

/** 名称的 FNV-1a 哈希（按 Unicode 码点）对调色板取模。 */
export function appColor(name: string): string {
  let h = 0x811c9dc5
  for (const ch of name.trim()) {
    h ^= ch.codePointAt(0) ?? 0
    h = Math.imul(h, 0x01000193) >>> 0
  }
  return APP_COLOR_PALETTE[h % APP_COLOR_PALETTE.length] as string
}
