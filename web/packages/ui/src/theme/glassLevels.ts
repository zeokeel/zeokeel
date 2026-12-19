import { contrastRatio, parseHex } from './contrast.ts'
import { FILTERED_LAYERS, GLASS, type GlassLayer, type GlassLevels } from './glass.ts'
import type { Tokens } from './tokens.ts'

/*
 * 玻璃各层不透明度的计算（ADR-435、ADR-436）：只在有背景图时（背景层、外观设置页、移动端背景）用到，
 * 与随首屏注入的 glassCss 分开，避免进入口包。
 */
const hex2 = (n: number) =>
  Math.round(Math.min(255, Math.max(0, n)))
    .toString(16)
    .padStart(2, '0')
const toHex = (c: readonly number[]) => `#${c.map(hex2).join('')}`.toUpperCase()

/** 前景色以 alpha（%）叠在背景色上（sRGB 混合，与 color-mix 一致）。 */
export function compositeHex(fg: string, bg: string, alpha: number): string {
  const f = parseHex(fg)
  const b = parseHex(bg)
  const a = alpha / 100
  return toHex(f.map((v, i) => v * a + (b[i] as number) * (1 - a)))
}

/** CSS saturate(s) 作用于一个颜色（滤镜矩阵，sRGB）。 */
export function saturateHex(color: string, s: number): string {
  const [r, g, b] = parseHex(color)
  return toHex([
    (0.213 + 0.787 * s) * r + (0.715 - 0.715 * s) * g + (0.072 - 0.072 * s) * b,
    (0.213 - 0.213 * s) * r + (0.715 + 0.285 * s) * g + (0.072 - 0.072 * s) * b,
    (0.213 - 0.213 * s) * r + (0.715 - 0.715 * s) * g + (0.072 + 0.928 * s) * b,
  ])
}

/** 相对亮度为 l 的灰色。 */
export function grayOfLuminance(l: number): string {
  const v = Math.min(1, Math.max(0, l))
  const s = v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055
  return toHex([s * 255, s * 255, s * 255])
}

/** 玻璃上出现的文字色：正文、次要、辅助说明、链接。 */
export function glassTexts(t: Tokens): string[] {
  const c = t.color
  return [c.text, c.textSecondary, c.textTertiary, c.primary]
}

/** 某层上出现的文字色：侧栏与敞开区域辅助说明改用次要文字色，只有正文、次要、链接。 */
export function surfaceTexts(t: Tokens, surface: GlassLayer): string[] {
  const c = t.color
  return surface === 'shell' || surface === 'open' ? [c.text, c.textSecondary, c.primary] : glassTexts(t)
}

/** 各层的底色（暗色的内容层在对话页为卡片色、其他页面为页面色，两者都要满足）。 */
export function glassTints(t: Tokens): Record<GlassLayer, string[]> {
  const c = t.color
  return {
    shell: [c.bgSider],
    sheet: t.scheme === 'dark' ? [c.bgContainer, c.bgLayout] : [c.bgContainer],
    menu: [c.bgElevated],
    panel: [c.bgElevated],
    open: [c.bgLayout],
  }
}

/**
 * 浮层下方可能出现的界面颜色（经模糊后取平均的估计；轻模糊下仍按正文与主色按钮的面积平均估计）：下拉压在主色按钮或一段正文上；
 * 对话框 / 抽屉压在 45% 黑色遮罩上。
 */
export function UNDER_OVERLAY(t: Tokens): string[] {
  const c = t.color
  return t.scheme === 'dark'
    ? [compositeHex(c.text, c.bgContainer, 40), compositeHex(c.primary, c.bgContainer, 50)]
    : [
        compositeHex(c.primary, c.bgContainer, 50),
        compositeHex(c.text, c.bgContainer, 35),
        compositeHex('#000000', c.bgContainer, 45),
      ]
}

/** 让 texts 在 tint 以 alpha 叠在 backdrop 上的合成色上全部 ≥ min 的最小 alpha（%，0–100）。 */
export function requiredAlpha(tint: string, backdrop: string, texts: readonly string[], min = 4.5): number {
  for (let a = 0; a <= 100; a++) {
    const c = compositeHex(tint, backdrop, a)
    if (texts.every((x) => contrastRatio(x, c) >= min)) return a
  }
  return 100
}

/**
 * 各层实际不透明度：bounds 为背景（经暗化后）最深与最浅的颜色，null 表示纯色背景（只用设计下限）。
 * 背景透过玻璃前先按 saturate 提升饱和度。浮层同时满足压在界面实色上的情况。
 */
export function glassLevels(t: Tokens, bounds: readonly [string, string] | null, min = 4.5): GlassLevels {
  const style = GLASS[t.scheme]
  if (!bounds) return { ...style.floor }
  const tints = glassTints(t)
  const blurred = bounds.map((b) => saturateHex(b, style.saturate))
  const level = (s: GlassLayer) =>
    Math.max(
      style.floor[s],
      // 内容层与敞开区域没有背景滤镜，直接叠在背景上
      ...tints[s].flatMap((tint) =>
        (FILTERED_LAYERS.includes(s) ? blurred : bounds).map((u) => requiredAlpha(tint, u, surfaceTexts(t, s), min)),
      ),
    )
  return {
    shell: level('shell'),
    sheet: level('sheet'),
    menu: level('menu'),
    panel: level('panel'),
    open: level('open'),
  }
}

/**
 * 移动端页面遮罩（ADR-439）：手机上没有侧栏与内容层，页面底色以这个不透明度（%）整屏叠在背景上，
 * 让直接写在页面上的文字（分组标题、说明）也 ≥ min。没有背景时为 0。
 */
export function pageScrim(t: Tokens, bounds: readonly [string, string] | null, min = 4.5): number {
  if (!bounds) return 0
  const s = GLASS[t.scheme].saturate
  return Math.max(...bounds.map((b) => requiredAlpha(t.color.bgLayout, saturateHex(b, s), glassTexts(t), min)))
}

/** 自定义背景图的亮度统计（服务端按 24×24 网格面积平均后的相对亮度）。 */
export interface BackdropStats {
  min: number
  max: number
}

/** 模糊半径低于此值时，细节（最深 / 最浅的像素）不会被抹平，按纯黑与纯白计算。 */
export const STATS_BLUR_MIN = 8

/**
 * 自定义背景经模糊与暗化后最深、最浅的颜色（ADR-436）：模糊 ≥ 8px 时取亮度统计对应的灰色，否则取纯黑与纯白；
 * 暗化 dim（%）= 页面底色以 dim 叠在图片上。
 */
export function backdropBounds(t: Tokens, stats: BackdropStats | null, blur: number, dim: number): [string, string] {
  const raw: [string, string] =
    stats && blur >= STATS_BLUR_MIN ? [grayOfLuminance(stats.min), grayOfLuminance(stats.max)] : ['#000000', '#FFFFFF']
  if (dim <= 0) return raw
  return [compositeHex(t.color.bgLayout, raw[0], dim), compositeHex(t.color.bgLayout, raw[1], dim)]
}

/** 玻璃层级的 CSS 变量（运行时按背景覆盖到 <html> 的 style 上）。 */
export function glassVars(levels: GlassLevels): Record<string, string> {
  return {
    '--zk-glass-shell': `${levels.shell}%`,
    '--zk-glass-sheet': `${levels.sheet}%`,
    '--zk-glass-menu': `${levels.menu}%`,
    '--zk-glass-panel': `${levels.panel}%`,
    '--zk-glass-open': `${levels.open}%`,
  }
}
