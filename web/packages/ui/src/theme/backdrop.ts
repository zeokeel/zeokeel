import type { EffectiveAppearance } from './appearance.ts'
import { backgroundImageUrl, builtinBounds } from './backgroundBounds.ts'
import type { GlassLevels } from './glass.ts'
import { type BackdropStats, backdropBounds, glassLevels } from './glassLevels.ts'
import type { Tokens } from './tokens.ts'

/** 自定义背景图（platform.ui.background.get 的输出中用到的部分）。 */
export interface BackdropImage {
  dataUri: string
  stats?: BackdropStats | undefined
}

export interface BackdropModel {
  /** CSS background-image 的值。 */
  url: string
  blur: number
  dim: number
  /** 各玻璃层的不透明度（保证文字对比度）。 */
  levels: GlassLevels
}

/** 自定义图片所在的范围：本人选的读本人的，沿用全站默认的读全站的。 */
export function imageScope(a: EffectiveAppearance): 'me' | 'site' | undefined {
  if (a.background !== 'custom') return undefined
  return a.source === 'site' ? 'site' : 'me'
}

/**
 * 背景层（ADR-436）：纯色没有；内置矢量背景为静态 SVG（按需加载，不模糊、不暗化，层级按该图的颜色界限）；
 * 自定义图片按本人的模糊、暗化绘制，层级按服务端给出的亮度统计计算（图片未到时不画）。
 */
export function backdropModel(
  a: EffectiveAppearance,
  t: Tokens,
  image: BackdropImage | undefined,
): BackdropModel | null {
  if (a.background === 'plain') return null
  if (a.background === 'custom') {
    if (!image) return null
    return {
      url: `url("${image.dataUri}")`,
      blur: a.blur,
      dim: a.dim,
      levels: glassLevels(t, backdropBounds(t, image.stats ?? null, a.blur, a.dim), 4.7),
    }
  }
  const url = backgroundImageUrl(a.background, t.scheme)
  if (!url) return null
  return { url: `url("${url}")`, blur: 0, dim: 0, levels: glassLevels(t, builtinBounds(a.background, t.scheme)) }
}
