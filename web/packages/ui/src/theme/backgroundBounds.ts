import type { BackgroundChoice, BuiltinBackgroundId } from './appearance.ts'
import type { ColorScheme } from './tokens.ts'

/**
 * 内置背景的颜色界限（ADR-436）：该图用到的颜色逐通道的最小值与最大值（最深、最浅的界限），
 * 玻璃层按它计算保证文字对比度所需的不透明度；backgrounds.test.ts 校验文件里的每种颜色都落在界限内。
 * 只在选了背景时用到（背景层、设置页），不进首屏。
 */
export const BUILTIN_BOUNDS: Record<BuiltinBackgroundId, Record<ColorScheme, readonly [string, string]>> = {
  aurora: { light: ['#D4DCD2', '#F6F5F4'], dark: ['#0E1116', '#262D3E'] },
  ridge: { light: ['#C9D1DC', '#FBF8F3'], dark: ['#0E1116', '#2A303C'] },
  ripple: { light: ['#D6DDE6', '#F5F6F8'], dark: ['#0E1116', '#232A35'] },
  mist: { light: ['#CFD7DD', '#FAFAF8'], dark: ['#0E1115', '#283038'] },
  prism: { light: ['#D5DCE6', '#F6F7F9'], dark: ['#0E1116', '#232A37'] },
  paper: { light: ['#E0D9CC', '#F6F4EF'], dark: ['#121315', '#2A2B30'] },
}

/** 内置背景的静态文件地址（按明暗）；纯色与自定义没有。 */
export function backgroundImageUrl(bg: BackgroundChoice, scheme: ColorScheme): string | undefined {
  return bg.startsWith('builtin:') ? `/backgrounds/${bg.slice(8)}-${scheme}.svg` : undefined
}

/** 内置背景在该明暗下的颜色界限。 */
export function builtinBounds(bg: BackgroundChoice, scheme: ColorScheme): readonly [string, string] | null {
  if (!bg.startsWith('builtin:')) return null
  return BUILTIN_BOUNDS[bg.slice(8) as BuiltinBackgroundId]?.[scheme] ?? null
}
