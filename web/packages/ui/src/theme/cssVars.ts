import { type BrandingTheme, effectivePrimary, focusRingColor } from './antdTheme.ts'
import { tokens as defaultTokens, type Tokens } from './tokens.ts'

const kebab = (s: string) => s.replace(/[A-Z]/g, (m) => `-${m.toLowerCase()}`)

function unit(path: string[], v: number): string {
  if (path[0] === 'motion') return `${v}ms`
  if (path[0] === 'font' && path[1] === 'weight') return String(v)
  return `${v}px`
}

/** token → CSS 变量（--zk-<分类>-<名>），供非 antd 元素使用；branding 只覆盖主色。 */
export function cssVariables(t: Tokens = defaultTokens, branding?: BrandingTheme | null): Record<string, string> {
  const out: Record<string, string> = {}
  const walk = (o: object, path: string[]) => {
    for (const [k, v] of Object.entries(o)) {
      const p = [...path, k]
      if (typeof v === 'object' && v !== null) walk(v, p)
      else out[`--zk-${p.map(kebab).join('-')}`] = typeof v === 'number' ? unit(p, v) : String(v)
    }
  }
  walk(
    {
      color: t.color,
      status: t.status,
      font: t.font,
      space: t.space,
      layout: t.layout,
      control: t.control,
      radius: t.radius,
      shadow: t.shadow,
      motion: t.motion,
    },
    [],
  )
  const primary = effectivePrimary(t, branding)
  out['--zk-color-primary'] = primary
  out['--zk-color-focus-ring'] = focusRingColor(t, primary)
  return out
}

/** `:root{…}` 规则文本（注入 <style>）。 */
export function cssVarsText(t: Tokens = defaultTokens, branding?: BrandingTheme | null, selector = ':root'): string {
  const body = Object.entries(cssVariables(t, branding))
    .map(([k, v]) => `${k}:${v};`)
    .join('')
  // 原生控件（滚动条、日期选择、自动填充）随明暗切换
  return `${selector}{color-scheme:${t.scheme};${body}}`
}

type Leaves<T, P extends string = ''> = {
  [K in keyof T & (string | number)]: T[K] extends object ? Leaves<T[K], `${P}${K}.`> : `${P}${K}`
}[keyof T & (string | number)]

/** 可用作 cssVar 参数的 token 路径，如 `color.text`、`space.4`、`layout.headerHeight`。 */
export type TokenPath = Leaves<
  Pick<Tokens, 'color' | 'status' | 'font' | 'space' | 'layout' | 'control' | 'radius' | 'shadow' | 'motion'>
>

const KNOWN = new Set(Object.keys(cssVariables()))

/** token 路径 → `var(--zk-…)`；未知路径报错（防止拼写错误静默失效）。 */
export function cssVar(path: TokenPath): string {
  const name = `--zk-${path.split('.').map(kebab).join('-')}`
  if (!KNOWN.has(name)) throw new Error(`未知的设计 token：${path}`)
  return `var(${name})`
}
