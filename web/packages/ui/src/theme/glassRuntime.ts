import { GLASS, GLASS_HOST_SELECTOR, GLASS_HOSTS, type GlassSize, type LensParams } from './glass.ts'

/*
 * 液态玻璃运行时（第 12.10.7 节，ADR-478）：样式表做不到、需要按元素计算的部分。
 * - 性能分档 <html data-zk-glass-tier="immersive|adaptive|off">（参照鸿蒙 systemMaterialEffect 的 IMMERSIVE / ADAPTIVE / NONE）；
 * - 边缘透镜：按宿主尺寸与圆角生成位移图（feImage + feDisplacementMap），写入宿主的 --zk-glass-lens（只在 immersive）；
 * - 指针 / 触点光与边缘流光：--zk-glass-px / py / angle / lit（rAF 节流，只写 CSS 变量）；
 * - 按压弹性：pointerdown 时给按钮与可按压玻璃加 data-zk-press；
 * - 焦点光感：窗口失焦 / 页面隐藏时 <html data-zk-window="blur">（玻璃边缘光变暗，"退后"）；
 * - 自适应阴影：页面滚动后 <html data-zk-scrolled="true">（工具条下方有内容，阴影加深）。
 * 只用浏览器原生 API；服务端渲染与测试环境下 installGlassRuntime 什么都不做。
 */

export type GlassTier = 'immersive' | 'adaptive' | 'off'

/** 按尺寸与圆角生成的边缘位移图（RGBA）：R / G 为 x / y 位移（128 为 0），越靠近边缘位移越大，方向朝内取样。 */
export function lensMapPixels(w: number, h: number, radius: number, bezel: number): Uint8ClampedArray {
  const d = new Uint8ClampedArray(w * h * 4)
  const r = Math.max(0, Math.min(radius, w / 2, h / 2))
  const hx = w / 2
  const hy = h / 2
  for (let j = 0; j < h; j++) {
    for (let i = 0; i < w; i++) {
      const px = i + 0.5 - hx
      const py = j + 0.5 - hy
      // 圆角矩形的有符号距离（内部为负）
      const qx = Math.abs(px) - (hx - r)
      const qy = Math.abs(py) - (hy - r)
      const ox = Math.max(qx, 0)
      const oy = Math.max(qy, 0)
      const sd = Math.hypot(ox, oy) + Math.min(Math.max(qx, qy), 0) - r
      const dist = -sd
      let dx = 0
      let dy = 0
      if (dist >= 0 && dist < bezel) {
        let nx: number
        let ny: number
        if (qx > 0 && qy > 0) {
          const l = Math.hypot(ox, oy) || 1
          nx = ox / l
          ny = oy / l
        } else if (qx > qy) {
          nx = 1
          ny = 0
        } else {
          nx = 0
          ny = 1
        }
        const t = 1 - dist / bezel
        const m = t * t
        // 外法线方向的反方向（朝内）取样：左边缘 R > 128，上边缘 G > 128
        dx = -nx * Math.sign(px || 1) * m
        dy = -ny * Math.sign(py || 1) * m
      }
      const k = (j * w + i) * 4
      d[k] = Math.round(128 + dx * 127)
      d[k + 1] = Math.round(128 + dy * 127)
      d[k + 2] = 128
      d[k + 3] = 255
    }
  }
  return d
}

export function lensKey(w: number, h: number, radius: number, bezel: number, scale: number): string {
  return `${Math.round(w)}x${Math.round(h)}r${Math.round(radius)}b${bezel}s${scale}`
}

/** 透镜滤镜缓存：同尺寸同参数共用一个 <filter>；引用计数归零的条目在超出容量时按最近最少使用淘汰。 */
export class LensCache {
  private readonly refs = new Map<string, number>()
  constructor(
    private readonly capacity: number,
    private readonly make: (key: string) => void,
    private readonly drop: (key: string) => void,
  ) {}
  acquire(key: string): string {
    const n = this.refs.get(key)
    if (n === undefined) this.make(key)
    // 重新插入，Map 的顺序即最近使用顺序
    this.refs.delete(key)
    this.refs.set(key, (n ?? 0) + 1)
    this.evict()
    return `zk-lens-${key}`
  }
  release(key: string): void {
    const n = this.refs.get(key)
    if (n === undefined) return
    this.refs.set(key, Math.max(0, n - 1))
    this.evict()
  }
  clear(): void {
    for (const k of this.refs.keys()) this.drop(k)
    this.refs.clear()
  }
  private evict(): void {
    for (const [k, n] of this.refs) {
      if (this.refs.size <= this.capacity) return
      if (n === 0) {
        this.refs.delete(k)
        this.drop(k)
      }
    }
  }
}

export interface TierEnv {
  /** 玻璃是否开启（<html data-zk-glass="on">）。 */
  glass: boolean
  cores?: number | undefined
  memory?: number | undefined
  /** 浏览器能否渲染透镜（Chromium 的 backdrop-filter: url()）。 */
  lens: boolean
  /** 帧率探测偏慢。 */
  slow: boolean
}

/** 性能分档：off = 实底；adaptive = 轻模糊 + 高光，无透镜与环境光呼吸；immersive = 全部效果。 */
export function glassTier(env: TierEnv): GlassTier {
  if (!env.glass) return 'off'
  const weak = (env.cores !== undefined && env.cores <= 4) || (env.memory !== undefined && env.memory <= 4) || env.slow
  return env.lens && !weak ? 'immersive' : 'adaptive'
}

/** 帧率探测：平均帧间隔 > 22ms（约 45fps 以下）为偏慢。 */
export function slowFrames(intervals: readonly number[]): boolean {
  if (!intervals.length) return false
  return intervals.reduce((a, b) => a + b, 0) / intervals.length > 22
}

/**
 * 透镜（backdrop-filter 引用 SVG feDisplacementMap）是否可用：只有 Chromium 真正渲染 url() 背景滤镜，
 * Safari / Firefox 即使解析通过也不生效或闪烁，统一降级为轻模糊。
 */
export function lensSupported(
  supports: (property: string, value: string) => boolean,
  brands: readonly { brand: string }[] | undefined,
): boolean {
  if (!brands?.some((b) => b.brand === 'Chromium')) return false
  return supports('backdrop-filter', 'url(#zk-lens)')
}

interface Box {
  left: number
  top: number
  width: number
  height: number
}

/** 指针在元素内的位置（百分比）与边缘高光朝向（从中心指向指针，0° 向上、顺时针）。 */
export function pointerVars(
  x: number,
  y: number,
  r: Box,
): Record<'--zk-glass-px' | '--zk-glass-py' | '--zk-glass-angle', string> {
  const fx = r.width ? (x - r.left) / r.width : 0.5
  const fy = r.height ? (y - r.top) / r.height : 0.5
  const deg = (Math.atan2(x - (r.left + r.width / 2), -(y - (r.top + r.height / 2))) * 180) / Math.PI
  return {
    '--zk-glass-px': `${(fx * 100).toFixed(1)}%`,
    '--zk-glass-py': `${(fy * 100).toFixed(1)}%`,
    '--zk-glass-angle': `${deg.toFixed(1)}deg`,
  }
}

// ---------------- 浏览器部分 ----------------

const SVG_NS = 'http://www.w3.org/2000/svg'
const LIT_SELECTOR = `${GLASS_HOST_SELECTOR},.ant-btn-primary`
const PRESS_SELECTOR = '.ant-btn:not(.ant-btn-link),.zk-glass[data-pressable]'
/** 面积超过此值（px²）的宿主不做透镜（整屏抽屉等，位移图太大）。 */
const LENS_MAX_AREA = 1_600_000
const SLOW_KEY = 'zeokeel.glass.slow'

interface NavigatorUAData {
  brands?: readonly { brand: string }[]
}

function sizeOf(el: Element): GlassSize {
  if (el.matches(GLASS_HOSTS.overlay.join(','))) return 'overlay'
  if (el.matches(GLASS_HOSTS.control.join(','))) return 'control'
  return 'nav'
}

/** 宿主的透镜参数：data-glass-lens="scale,bezel" 覆盖按尺寸的缺省值。 */
function lensOf(el: Element, scheme: 'light' | 'dark'): LensParams {
  const own = el.getAttribute('data-glass-lens')
  if (own) {
    const [scale, bezel] = own.split(',').map(Number)
    if (scale && bezel) return { scale, bezel }
  }
  return GLASS[scheme].lens[sizeOf(el)]
}

function mapDataUrl(w: number, h: number, radius: number, bezel: number): string {
  // 半分辨率生成，由 feImage 拉伸（位移是平滑渐变，插值无损观感）
  const sw = Math.max(1, Math.round(w / 2))
  const sh = Math.max(1, Math.round(h / 2))
  const canvas = document.createElement('canvas')
  canvas.width = sw
  canvas.height = sh
  const ctx = canvas.getContext('2d')
  if (!ctx) return ''
  const img = ctx.createImageData(sw, sh)
  img.data.set(lensMapPixels(sw, sh, radius / 2, bezel / 2))
  ctx.putImageData(img, 0, 0)
  return canvas.toDataURL()
}

let installed: (() => void) | undefined

/** 安装运行时（幂等）；返回卸载函数。 */
export function installGlassRuntime(): () => void {
  if (installed) return installed
  if (typeof window === 'undefined' || typeof document === 'undefined') return () => {}
  const html = document.documentElement
  const cleanups: (() => void)[] = []
  const listen = <K extends keyof WindowEventMap | 'visibilitychange'>(
    target: Window | Document,
    type: K,
    fn: (e: K extends keyof WindowEventMap ? WindowEventMap[K] : Event) => void,
    opts: AddEventListenerOptions = { passive: true, capture: true },
  ) => {
    target.addEventListener(type, fn as EventListener, opts)
    cleanups.push(() => target.removeEventListener(type, fn as EventListener, opts))
  }
  const reducedMotion = () => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches === true
  const scheme = () => (html.dataset.zkScheme === 'dark' ? 'dark' : 'light')

  // ---- 透镜 ----
  let svg: SVGSVGElement | undefined
  const filters = new Map<string, SVGFilterElement>()
  const params = new Map<string, { w: number; h: number; r: number; bezel: number; scale: number }>()
  const cache = new LensCache(
    32,
    (key) => {
      const p = params.get(key)
      if (!p) return
      if (!svg) {
        svg = document.createElementNS(SVG_NS, 'svg')
        svg.setAttribute('aria-hidden', 'true')
        svg.setAttribute('width', '0')
        svg.setAttribute('height', '0')
        svg.style.cssText = 'position:absolute;width:0;height:0;overflow:hidden;pointer-events:none'
        document.body.appendChild(svg)
      }
      const f = document.createElementNS(SVG_NS, 'filter')
      f.id = `zk-lens-${key}`
      for (const [a, v] of Object.entries({
        x: '0',
        y: '0',
        width: String(p.w),
        height: String(p.h),
        filterUnits: 'userSpaceOnUse',
        primitiveUnits: 'userSpaceOnUse',
        'color-interpolation-filters': 'sRGB',
      }))
        f.setAttribute(a, v)
      const img = document.createElementNS(SVG_NS, 'feImage')
      img.setAttribute('href', mapDataUrl(p.w, p.h, p.r, p.bezel))
      for (const [a, v] of Object.entries({
        x: '0',
        y: '0',
        width: String(p.w),
        height: String(p.h),
        preserveAspectRatio: 'none',
        result: 'm',
      }))
        img.setAttribute(a, v)
      const disp = document.createElementNS(SVG_NS, 'feDisplacementMap')
      for (const [a, v] of Object.entries({
        in: 'SourceGraphic',
        in2: 'm',
        scale: String(p.scale),
        xChannelSelector: 'R',
        yChannelSelector: 'G',
      }))
        disp.setAttribute(a, v)
      f.append(img, disp)
      svg.appendChild(f)
      filters.set(key, f)
    },
    (key) => {
      filters.get(key)?.remove()
      filters.delete(key)
      params.delete(key)
    },
  )
  const hostKey = new Map<HTMLElement, string>()
  let lensOn = false
  const updateLens = (el: HTMLElement, w: number, h: number) => {
    const prev = hostKey.get(el)
    if (!lensOn || !el.isConnected || w < 8 || h < 8 || w * h > LENS_MAX_AREA) {
      if (prev) cache.release(prev)
      hostKey.delete(el)
      el.style.removeProperty('--zk-glass-lens')
      return
    }
    const r = Number.parseFloat(getComputedStyle(el).borderTopLeftRadius) || 0
    const { scale, bezel } = lensOf(el, scheme())
    const key = lensKey(w, h, r, bezel, scale)
    if (key === prev) return
    params.set(key, { w: Math.round(w), h: Math.round(h), r, bezel, scale })
    const id = cache.acquire(key)
    if (prev) cache.release(prev)
    hostKey.set(el, key)
    el.style.setProperty('--zk-glass-lens', `url(#${id})`)
  }
  const ro =
    typeof ResizeObserver === 'undefined'
      ? undefined
      : new ResizeObserver((entries) => {
          for (const e of entries) {
            const b = e.borderBoxSize?.[0]
            updateLens(
              e.target as HTMLElement,
              b?.inlineSize ?? e.contentRect.width,
              b?.blockSize ?? e.contentRect.height,
            )
          }
        })
  const track = (el: Element) => {
    if (!(el instanceof HTMLElement) || hostKey.has(el)) return
    ro?.observe(el)
  }
  const scan = (root: ParentNode) => {
    if (root instanceof Element && root.matches(GLASS_HOST_SELECTOR)) track(root)
    for (const el of root.querySelectorAll(GLASS_HOST_SELECTOR)) track(el)
  }
  const sweep = () => {
    for (const el of [...hostKey.keys()]) {
      if (!el.isConnected) {
        ro?.unobserve(el)
        updateLens(el, 0, 0)
      }
    }
  }
  let pending: Node[] = []
  let scanFrame = 0
  const mo = new MutationObserver((records) => {
    if (!lensOn) return
    for (const r of records) for (const n of r.addedNodes) if (n.nodeType === 1) pending.push(n)
    if (scanFrame) return
    scanFrame = requestAnimationFrame(() => {
      scanFrame = 0
      const nodes = pending
      pending = []
      for (const n of nodes) if ((n as Element).isConnected) scan(n as Element)
      sweep()
    })
  })
  const setLens = (onNow: boolean) => {
    if (onNow === lensOn) return
    lensOn = onNow
    if (onNow) {
      mo.observe(document.body, { childList: true, subtree: true })
      scan(document.body)
    } else {
      mo.disconnect()
      for (const el of [...hostKey.keys()]) updateLens(el, 0, 0)
      ro?.disconnect()
      cache.clear()
    }
  }

  // ---- 分档 ----
  const ua = (navigator as Navigator & { userAgentData?: NavigatorUAData }).userAgentData
  const lensOk = typeof CSS !== 'undefined' && !!CSS.supports && lensSupported((p, v) => CSS.supports(p, v), ua?.brands)
  let slow = (() => {
    try {
      return sessionStorage.getItem(SLOW_KEY) === '1'
    } catch {
      return false
    }
  })()
  const nav = navigator as Navigator & { deviceMemory?: number }
  const applyTier = () => {
    const tier = glassTier({
      glass: html.dataset.zkGlass === 'on',
      cores: nav.hardwareConcurrency || undefined,
      memory: nav.deviceMemory,
      lens: lensOk,
      slow,
    })
    if (html.dataset.zkGlassTier !== tier) html.dataset.zkGlassTier = tier
    setLens(tier === 'immersive')
  }
  const attrs = new MutationObserver(applyTier)
  attrs.observe(html, { attributes: true, attributeFilter: ['data-zk-glass', 'data-zk-scheme'] })
  cleanups.push(() => attrs.disconnect())
  applyTier()
  // 帧率探测：首屏稳定后量 40 帧；偏慢则降为 adaptive（本次会话内记住）
  if (!slow && lensOk) {
    const probe = window.setTimeout(() => {
      const gaps: number[] = []
      let last = 0
      const step = (now: number) => {
        if (last) gaps.push(now - last)
        last = now
        if (gaps.length < 40) requestAnimationFrame(step)
        else if (document.visibilityState === 'visible' && slowFrames(gaps)) {
          slow = true
          try {
            sessionStorage.setItem(SLOW_KEY, '1')
          } catch {}
          applyTier()
        }
      }
      requestAnimationFrame(step)
    }, 2500)
    cleanups.push(() => window.clearTimeout(probe))
  }

  // ---- 焦点光感（整窗）----
  const focusState = () => {
    html.dataset.zkWindow = document.visibilityState === 'visible' && document.hasFocus() ? 'focus' : 'blur'
  }
  listen(window, 'focus', focusState)
  listen(window, 'blur', focusState)
  listen(document, 'visibilitychange', focusState)
  focusState()

  // ---- 滚动（自适应阴影）----
  let scrollFrame = 0
  listen(window, 'scroll', () => {
    if (scrollFrame) return
    scrollFrame = requestAnimationFrame(() => {
      scrollFrame = 0
      const v = window.scrollY > 4 ? 'true' : 'false'
      if (html.dataset.zkScrolled !== v) html.dataset.zkScrolled = v
    })
  })

  // ---- 指针光 / 边缘流光 ----
  let lit: HTMLElement | undefined
  let move: { x: number; y: number; el: HTMLElement } | undefined
  let moveFrame = 0
  const setLit = (el: HTMLElement | undefined) => {
    if (lit === el) return
    if (lit) {
      lit.style.removeProperty('--zk-glass-lit')
      lit.style.removeProperty('--zk-glass-angle')
    }
    lit = el
    el?.style.setProperty('--zk-glass-lit', '1')
  }
  const paint = () => {
    moveFrame = 0
    if (!move) return
    const { x, y, el } = move
    const vars = pointerVars(x, y, el.getBoundingClientRect())
    el.style.setProperty('--zk-glass-px', vars['--zk-glass-px'])
    el.style.setProperty('--zk-glass-py', vars['--zk-glass-py'])
    if (!reducedMotion()) el.style.setProperty('--zk-glass-angle', vars['--zk-glass-angle'])
  }
  const point = (e: PointerEvent) => {
    if (html.dataset.zkGlass !== 'on') return
    const el = (e.target as Element | null)?.closest?.(LIT_SELECTOR) as HTMLElement | null
    setLit(el ?? undefined)
    if (!el) return
    move = { x: e.clientX, y: e.clientY, el }
    if (!moveFrame) moveFrame = requestAnimationFrame(paint)
  }
  listen(document, 'pointermove', (e) => {
    if (e.pointerType !== 'touch') point(e)
  })
  listen(document, 'pointerleave', () => setLit(undefined))
  listen(window, 'blur', () => setLit(undefined))

  // ---- 按压弹性：光从触点亮起 ----
  let pressed: { el: HTMLElement; at: number } | undefined
  const release = () => {
    const p = pressed
    if (!p) return
    pressed = undefined
    const wait = Math.max(0, 120 - (performance.now() - p.at))
    window.setTimeout(() => {
      p.el.removeAttribute('data-zk-press')
    }, wait)
  }
  listen(document, 'pointerdown', (e) => {
    point(e)
    const el = (e.target as Element | null)?.closest?.(PRESS_SELECTOR) as HTMLElement | null
    if (!el || (el as HTMLButtonElement).disabled) return
    release()
    el.setAttribute('data-zk-press', '')
    pressed = { el, at: performance.now() }
  })
  listen(document, 'pointerup', () => {
    release()
    // 触摸：松手后光慢慢退去
    if (lit && !window.matchMedia?.('(hover: hover)').matches) setLit(undefined)
  })
  listen(document, 'pointercancel', release)

  installed = () => {
    for (const c of cleanups) c()
    setLens(false)
    svg?.remove()
    installed = undefined
  }
  return installed
}
