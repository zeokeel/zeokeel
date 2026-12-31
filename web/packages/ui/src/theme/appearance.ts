/**
 * 外观偏好（第 12.10.7 节，ADR-436、438、553）：默认清晰实底；"沉浸外观" 开启后才启用玻璃、环境光与背景图。
 * 按用户保存在个人偏好 `appearance`（跨设备同步）；管理员可设全站默认（本人没选过背景时使用）。
 * 本模块进首屏，只放纯函数与常量；背景层、设置页按需加载。
 */

/**
 * 内置矢量背景：浅色、深色各一张独立 SVG（public/backgrounds/<id>-<scheme>.svg，每张 ≤ 10 KB，按需加载）。
 * 颜色界限在 backgroundBounds.ts（只在选了背景时按需加载）。
 */
export const BUILTIN_BACKGROUNDS = [
  { id: 'aurora' },
  { id: 'ridge' },
  { id: 'ripple' },
  { id: 'mist' },
  { id: 'prism' },
  { id: 'paper' },
] as const

export type BuiltinBackgroundId = (typeof BUILTIN_BACKGROUNDS)[number]['id']
export type BackgroundChoice = 'plain' | 'custom' | `builtin:${BuiltinBackgroundId}`

export interface Appearance {
  background: BackgroundChoice
  /** 自定义背景的模糊半径（px，0–40）。 */
  blur: number
  /** 自定义背景的暗化程度（%，0–80）：页面底色叠在图片上。 */
  dim: number
  /** 减少透明度：玻璃改为实底（只属于本人，不随全站默认）。 */
  reduceTransparency: boolean
  /**
   * 沉浸外观（第 12.10.7 节，ADR-553）：开启侧栏 / 弹层的液态玻璃、纯色环境光与背景图。
   * 默认关闭，由用户在外观页显式开启；旧偏好里选了背景图的视为已开启（保持原有玻璃体验）。
   */
  immersive: boolean
  /** 自定义图片的版本（服务端内容哈希），用于本地缓存。 */
  customVersion?: string
}

export const DEFAULT_APPEARANCE: Appearance = {
  background: 'plain',
  blur: 24,
  dim: 20,
  reduceTransparency: false,
  immersive: false,
}

export const BLUR_MAX = 40
export const DIM_MAX = 80

const IDS = new Set<string>(BUILTIN_BACKGROUNDS.map((b) => b.id))

/** 背景选项是否合法。 */
export function isBackgroundChoice(v: unknown): v is BackgroundChoice {
  if (v === 'plain' || v === 'custom') return true
  return typeof v === 'string' && v.startsWith('builtin:') && IDS.has(v.slice(8))
}

const clamp = (v: unknown, max: number) =>
  typeof v === 'number' && Number.isFinite(v) ? Math.min(max, Math.max(0, Math.round(v))) : undefined

/** 偏好值的校验：只保留合法的键（非对象时为 null）。 */
export function normalizeAppearance(raw: unknown): Partial<Appearance> | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const r = raw as Record<string, unknown>
  const out: Partial<Appearance> = {}
  if (isBackgroundChoice(r.background)) out.background = r.background
  const blur = clamp(r.blur, BLUR_MAX)
  if (blur !== undefined) out.blur = blur
  const dim = clamp(r.dim, DIM_MAX)
  if (dim !== undefined) out.dim = dim
  if (typeof r.reduceTransparency === 'boolean') out.reduceTransparency = r.reduceTransparency
  if (typeof r.immersive === 'boolean') out.immersive = r.immersive
  if (typeof r.customVersion === 'string' && /^[0-9a-f]{6,64}$/.test(r.customVersion))
    out.customVersion = r.customVersion
  return out
}

export interface EffectiveAppearance extends Appearance {
  /** 背景来自本人选择、全站默认还是缺省（自定义图片从对应范围读取）。 */
  source: 'me' | 'site' | 'default'
}

/**
 * 本人选过背景时用本人的背景、模糊、暗化；否则用全站默认；"减少透明度" 与 "沉浸外观" 总是本人的。
 * 沉浸外观未显式设置时，选了非纯色背景（本人或全站默认）视为开启，兼容旧偏好；显式 false 时强制实底。
 */
export function effectiveAppearance(user: unknown, site: unknown): EffectiveAppearance {
  const u = normalizeAppearance(user) ?? {}
  const s = normalizeAppearance(site) ?? {}
  const reduce = { reduceTransparency: u.reduceTransparency ?? false }
  const pick = (from: Partial<Appearance>, source: 'me' | 'site'): EffectiveAppearance => {
    const out: EffectiveAppearance = {
      ...DEFAULT_APPEARANCE,
      background: from.background ?? 'plain',
      blur: from.blur ?? DEFAULT_APPEARANCE.blur,
      dim: from.dim ?? DEFAULT_APPEARANCE.dim,
      ...reduce,
      source,
    }
    if (from.customVersion) out.customVersion = from.customVersion
    return out
  }
  let out: EffectiveAppearance
  if (u.background) out = pick(u, 'me')
  else if (s.background) out = pick(s, 'site')
  else out = { ...DEFAULT_APPEARANCE, ...reduce, source: 'default' }
  const immersive = typeof u.immersive === 'boolean' ? u.immersive : out.background !== 'plain'
  out.immersive = immersive
  if (!immersive) {
    out.background = 'plain'
    delete out.customVersion
  }
  return out
}

/** 玻璃是否开启：已显式开启沉浸外观、本人未选择减少透明度、系统未要求、浏览器支持 backdrop-filter、不是低性能设备。 */
export function glassEnabled(env: {
  immersive: boolean
  reduce: boolean
  systemReduce: boolean
  supported: boolean
  lowEnd: boolean
}) {
  return env.immersive && !env.reduce && !env.systemReduce && env.supported && !env.lowEnd
}

/** 低性能设备：≤ 2 个逻辑核、≤ 2 GB 内存或开启了省流量。 */
export function lowEndDevice(nav: {
  hardwareConcurrency?: number
  deviceMemory?: number
  connection?: { saveData?: boolean }
}): boolean {
  return (
    (nav.hardwareConcurrency !== undefined && nav.hardwareConcurrency <= 2) ||
    (nav.deviceMemory !== undefined && nav.deviceMemory <= 2) ||
    nav.connection?.saveData === true
  )
}

/** 浏览器环境下的玻璃开关（读取系统设置与设备能力）。默认主题不开启玻璃，必须由调用方传入 immersive。 */
export function detectGlass(immersive: boolean, reduce = false): boolean {
  if (typeof window === 'undefined') return false
  const css = window.CSS
  const supported =
    !!css?.supports &&
    (css.supports('backdrop-filter', 'blur(1px)') || css.supports('-webkit-backdrop-filter', 'blur(1px)'))
  const systemReduce = !!window.matchMedia?.('(prefers-reduced-transparency: reduce)').matches
  return glassEnabled({ immersive, reduce, systemReduce, supported, lowEnd: lowEndDevice(navigator as never) })
}

export const APPEARANCE_CACHE_KEY = 'zeokeel.appearance'

/** 本地缓存的外观：明暗偏好、本人外观、全站默认（服务端偏好到达前先用它渲染，避免闪烁）。 */
export interface AppearanceCache {
  theme?: string
  appearance?: unknown
  site?: unknown
}

type Store = Pick<Storage, 'getItem' | 'setItem'>
const local = (): Store | undefined => (typeof localStorage === 'undefined' ? undefined : localStorage)

export function readAppearanceCache(store: Store | undefined = local()): AppearanceCache {
  try {
    const raw = store?.getItem(APPEARANCE_CACHE_KEY)
    const v = raw ? JSON.parse(raw) : undefined
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as AppearanceCache) : {}
  } catch {
    return {}
  }
}

export function writeAppearanceCache(v: AppearanceCache, store: Store | undefined = local()): void {
  try {
    store?.setItem(APPEARANCE_CACHE_KEY, JSON.stringify(v))
  } catch {}
}
