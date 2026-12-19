import {
  type ColorScheme,
  compositeHex,
  darkTokens,
  GLASS,
  type LensParams,
  mixHex,
  relativeLuminance,
  tokens,
} from '@zeokeel/ui'

/*
 * 认证页（登录 / 确认 / 授权）的液态玻璃场景参数（第 12.10.7 节的材质用在认证页上）。
 *
 * 场景分两层光：
 * - 环境光斑（ambient）：铺满整页、低饱和，品牌区的标语与要点直接压在上面，文字按它的颜色界限保证 ≥ 4.5:1；
 * - 品牌色块（accent）：只在玻璃卡片背后（锚定在卡片两角，向外溢出一点），柔和的主色 / 紫色，透过玻璃中部
 *   清晰可见、只轻微发柔，经过卡片边缘时被透镜弯折（ADR-478：透镜为主、模糊为辅）；
 *   卡片里的文字按 "卡片底色叠在色块 / 环境光上" 的合成色保证 ≥ 4.5:1。
 * 颜色以 CSS 变量交给 auth.css（sceneVars），样式表本身不写死颜色；对比度由 authScene.test.ts 证明。
 */

/** 一个光斑：颜色与中心不透明度（%，径向渐变向外淡出到 0）。 */
export interface SceneBlob {
  readonly color: string
  readonly alpha: number
}

export interface SceneParams {
  /** 背景微渐变的三个色标。 */
  readonly base: readonly [string, string, string]
  /** 环境光斑（铺满整页）。 */
  readonly ambient: readonly [SceneBlob, SceneBlob]
  /** 品牌色块（只在卡片背后）。 */
  readonly accent: readonly [SceneBlob, SceneBlob]
  /** 卡片文字区的底色（bgContainer）不透明度 %（玻璃面 + 内层填充叠加后的结果，对比度按它检查）。 */
  readonly cardAlpha: number
  /** 卡片外沿一圈（无文字）的底色不透明度 %：更透，背后的光经边缘折射后看得出来。 */
  readonly edgeAlpha: number
  /** 背景模糊 px（轻模糊，中部通透）。 */
  readonly blur: number
  /** 背景饱和度提升（CSS saturate，与全站玻璃一致）。 */
  readonly saturate: number
  /** 指针光 / 顶部镜面高光的最大白色不透明度 %（对比度按两层都叠在文字下方的最坏情况检查）。 */
  readonly highlight: number
  /** 卡片边缘透镜（位移强度与位移带宽度，px），比普通浮层更强。 */
  readonly lens: LensParams
}

// 场景颜色全部由设计 token 混合得到（主色、状态色板的紫、浅 / 深底色），不另写死颜色
const c = tokens.color
const d = darkTokens.color
const violet = tokens.status.purple.fg
const blue = tokens.status.blue.fg
const green = tokens.status.green.fg

export const AUTH_SCENE: Readonly<Record<ColorScheme, SceneParams>> = {
  light: {
    base: [
      mixHex(c.bgContainer, c.primary, 0.08),
      mixHex(c.bgContainer, violet, 0.07),
      mixHex(c.bgContainer, green, 0.05),
    ],
    ambient: [
      { color: mixHex(c.bgContainer, c.primary, 0.4), alpha: 62 },
      { color: mixHex(c.bgContainer, violet, 0.3), alpha: 58 },
    ],
    accent: [
      { color: mixHex(c.primary, c.bgContainer, 0.4), alpha: 80 },
      { color: mixHex(violet, c.bgContainer, 0.45), alpha: 70 },
    ],
    cardAlpha: 60,
    edgeAlpha: 16,
    blur: 8,
    saturate: GLASS.light.saturate,
    highlight: 55,
    lens: { scale: 44, bezel: 26 },
  },
  dark: {
    base: [mixHex(d.bgLayout, blue, 0.04), d.bgLayout, mixHex(d.bgLayout, blue, 0.1)],
    ambient: [
      { color: mixHex(d.bgLayout, c.primary, 0.45), alpha: 55 },
      { color: mixHex(d.bgLayout, violet, 0.5), alpha: 50 },
    ],
    accent: [
      { color: c.primary, alpha: 40 },
      { color: violet, alpha: 35 },
    ],
    cardAlpha: 67,
    edgeAlpha: 30,
    blur: 9,
    saturate: GLASS.dark.saturate,
    highlight: 4,
    lens: { scale: 44, bezel: 26 },
  },
}

const textOf = (scheme: ColorScheme) => (scheme === 'dark' ? darkTokens : tokens).color

/** 场景里最深与最浅的颜色（光斑中心叠在各色标上），用于对比度检查。 */
export function sceneBounds(scheme: ColorScheme, layer: 'card' | 'scene' = 'card'): [string, string] {
  const p = AUTH_SCENE[scheme]
  const blobs = layer === 'card' ? [...p.ambient, ...p.accent] : p.ambient
  const all = [...p.base, ...p.base.flatMap((b) => blobs.map((x) => compositeHex(x.color, b, x.alpha)))]
  const sorted = [...all].sort((a, b) => relativeLuminance(a) - relativeLuminance(b))
  return [sorted[0] as string, sorted[sorted.length - 1] as string]
}

/** 品牌区文字颜色（压在环境光上）：正文与次要。 */
export function sceneTexts(scheme: ColorScheme): [string, string] {
  const t = textOf(scheme)
  return [t.text, t.textSecondary]
}

/** 错误色混入正文色的比例：错误色本身与白底只有约 5.3:1，叠在玻璃上不足 4.5:1，玻璃卡片里的校验提示改用它（auth.css 同比例 color-mix）。 */
export const GLASS_ERROR_MIX = 30

/** 玻璃卡片里的错误文字色（与 auth.css 的 color-mix 一致）。 */
export function glassErrorText(scheme: ColorScheme): string {
  const t = textOf(scheme)
  return mixHex(t.error, t.text, GLASS_ERROR_MIX / 100)
}

const rgba = (hex: string, alpha: number) => {
  const n = Number.parseInt(hex.slice(1), 16)
  return `rgba(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255}, ${alpha / 100})`
}

/** 交给样式表的 CSS 变量（内联在场景根元素上）。 */
export function sceneVars(scheme: ColorScheme): Record<`--zk-auth-${string}`, string> {
  const p = AUTH_SCENE[scheme]
  return {
    '--zk-auth-base-from': p.base[0],
    '--zk-auth-base-0': p.base[0],
    '--zk-auth-base-1': p.base[1],
    '--zk-auth-base-2': p.base[2],
    '--zk-auth-blob-1': rgba(p.ambient[0].color, p.ambient[0].alpha),
    '--zk-auth-blob-2': rgba(p.ambient[1].color, p.ambient[1].alpha),
    '--zk-auth-blob-3': rgba(p.accent[0].color, p.accent[0].alpha),
    '--zk-auth-blob-4': rgba(p.accent[1].color, p.accent[1].alpha),
    '--zk-auth-card-alpha': `${p.cardAlpha}%`,
    '--zk-auth-edge-alpha': `${p.edgeAlpha}%`,
    '--zk-auth-fill-alpha': `${fillAlpha(p)}%`,
    '--zk-auth-blur': `${p.blur}px`,
  }
}

/** 内层填充的不透明度 %：叠在外沿玻璃面上之后，文字区的合成不透明度正好是 cardAlpha。 */
export function fillAlpha(p: SceneParams): number {
  return Math.round((1 - (1 - p.cardAlpha / 100) / (1 - p.edgeAlpha / 100)) * 1000) / 10
}

/** 登录成功后等离场动画播完再跳转（毫秒）；减少动效时立即跳转。 */
export function successDelay(reducedMotion: boolean): number {
  return reducedMotion ? 0 : 360
}
