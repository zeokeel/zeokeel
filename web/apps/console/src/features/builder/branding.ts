// 应用外观（Application.spec.branding，第 5.4、12.12 节）：校验规则与后端 internal/schema/dsl/branding.go 一致。
import { editResource, getAt, listResources, setAt } from '@zeokeel/designer'
import { contrastRatio, tokens } from '@zeokeel/ui'

export interface BrandingValue {
  title?: string
  logo?: string
  primaryColor?: string
  navLayout?: string
  home?: string
  density?: string
  footer?: string
}

export const BRANDING_KEYS = ['title', 'logo', 'primaryColor', 'navLayout', 'home', 'density', 'footer'] as const

// 与 dsl.BrandingLogoPattern / BrandingLogoMaxLength / BrandingLogoMaxBytes 相同
const LOGO_RE = /^data:image\/(png|webp|svg\+xml);base64,[A-Za-z0-9+/]+={0,2}$/
export const LOGO_MAX_LENGTH = 70000
export const LOGO_MAX_BYTES = 48 * 1024
export const LOGO_TYPES = ['image/png', 'image/webp', 'image/svg+xml'] as const
const COLOR_RE = /^#[0-9A-Fa-f]{6}$/
const HOME_RE = /^(auto|todo|[a-z][a-z0-9]*(_[a-z0-9]+)*)$/
/** 主色与白色的最低对比度（dsl.BrandingMinContrast）；低于时只警告。 */
export const MIN_CONTRAST = 3

/** base64 解码后的字节数（不实际解码）。 */
function decodedBytes(b64: string): number {
  const pad = b64.endsWith('==') ? 2 : b64.endsWith('=') ? 1 : 0
  return (b64.length / 4) * 3 - pad
}

/** Logo data URI 的问题：type（类型或编码不合法）、size（超过 70000 字符或解码后 > 48 KB）。 */
export function logoUriProblem(uri: string): 'type' | 'size' | undefined {
  if (!LOGO_RE.test(uri)) return 'type'
  const b64 = uri.slice(uri.indexOf(',') + 1)
  if (b64.length % 4 !== 0) return 'type'
  if (uri.length > LOGO_MAX_LENGTH || decodedBytes(b64) > LOGO_MAX_BYTES) return 'size'
  return undefined
}

/** 选择文件后、读取前的检查。 */
export function logoFileProblem(f: { type: string; size: number }): 'type' | 'size' | undefined {
  if (!(LOGO_TYPES as readonly string[]).includes(f.type)) return 'type'
  if (f.size > LOGO_MAX_BYTES) return 'size'
  return undefined
}

/** 读取 Logo 文件为 data URI 并按后端规则校验；不合格时抛出带问题码的错误。 */
export async function readLogo(file: File): Promise<string> {
  const p = logoFileProblem(file)
  if (p) throw new LogoError(p)
  const uri = await new Promise<string>((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(String(r.result))
    r.onerror = () => reject(r.error ?? new Error('读取文件失败'))
    r.readAsDataURL(file)
  })
  const q = logoUriProblem(uri)
  if (q) throw new LogoError(q)
  return uri
}

export class LogoError extends Error {
  constructor(readonly problem: 'type' | 'size') {
    super(problem)
  }
}

export type BrandingProblem = 'title' | 'color' | 'home' | 'footer' | 'enum' | 'logo'

/** 字段 → 问题（空对象表示通过）。未设置的键不校验（使用默认值）。 */
export function brandingErrors(b: BrandingValue): Partial<Record<keyof BrandingValue, BrandingProblem>> {
  const out: Partial<Record<keyof BrandingValue, BrandingProblem>> = {}
  if (b.title !== undefined && ([...b.title].length < 1 || [...b.title].length > 40)) out.title = 'title'
  if (b.logo && logoUriProblem(b.logo)) out.logo = 'logo'
  if (b.primaryColor !== undefined && !COLOR_RE.test(b.primaryColor)) out.primaryColor = 'color'
  if (b.navLayout !== undefined && !['sidebar', 'top'].includes(b.navLayout)) out.navLayout = 'enum'
  if (b.home !== undefined && !HOME_RE.test(b.home)) out.home = 'home'
  if (b.density !== undefined && !['comfortable', 'compact'].includes(b.density)) out.density = 'enum'
  if (b.footer !== undefined && [...b.footer].length > 200) out.footer = 'footer'
  return out
}

/** 主色与白色对比度 < 3:1（校验给出警告，站点主色按钮改用深色文字）。 */
export function lowContrast(color: string | undefined): boolean {
  return !!color && COLOR_RE.test(color) && contrastRatio(color, tokens.color.textOnPrimary) < MIN_CONTRAST
}

const PATH = ['spec', 'branding'] as const

/** 源文本中 Application 的 spec.branding。 */
export function brandingOf(source: string): BrandingValue {
  const app = listResources(source).find((r) => r.kind === 'Application')
  const spec = (app?.value.spec ?? {}) as { branding?: Record<string, unknown> }
  const out: BrandingValue = {}
  for (const k of BRANDING_KEYS) {
    const v = spec.branding?.[k]
    if (typeof v === 'string') out[k] = v
  }
  return out
}

/** 把 branding 写回 Application 文档（空串与未设置的键删除；全空时删除 branding），其他文档原样保留。 */
export function applyBranding(source: string, b: BrandingValue): string {
  const app = listResources(source).find((r) => r.kind === 'Application')
  if (!app) throw new Error('草稿中没有 Application 资源')
  return editResource(source, app.index, (doc) => {
    for (const k of BRANDING_KEYS) {
      const v = b[k]
      setAt(doc, [...PATH, k], v === undefined || v === '' ? undefined : v)
    }
    const rest = getAt(doc, [...PATH]) as Record<string, unknown> | undefined
    if (rest && Object.keys(rest).length === 0) setAt(doc, [...PATH], undefined)
  })
}
