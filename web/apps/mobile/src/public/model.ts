// 公开表单页的纯函数（规格第 12.13 节）。
import { ApiError } from '@zeokeel/api-client'

/** 公开页面的路由前缀：/p/<app>/<form>、/p/s/<token>（第 10.12 节）。 */
export const PUBLIC_BASENAME = '/p'

/** 地址是否属于公开页面（main.tsx 据此创建独立的路由，不加载会话）。 */
export function publicRouteOf(pathname: string): boolean {
  return pathname === PUBLIC_BASENAME || pathname.startsWith(`${PUBLIC_BASENAME}/`)
}

const COLOR = /^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/

/** 品牌主色写入 CSS 变量；不是合法颜色时不使用（来自 DSL，仍做白名单检查）。 */
export function brandVars(primary: string | undefined): Record<string, string> {
  return primary && COLOR.test(primary) ? { '--pf-primary': primary } : {}
}

export type FailureKind = 'notFound' | 'expired' | 'closed' | 'other'

/** 加载或提交失败的类别：决定显示说明页还是提示。 */
export function failureKind(e: unknown): FailureKind {
  if (!(e instanceof ApiError)) return 'other'
  if (e.code === 'not_found') return 'notFound'
  if (e.code === 'invalid_input') return 'expired'
  if (e.code === 'forbidden') return 'closed'
  return 'other'
}

/** 验证码字段的错误消息（后端 fieldErrors 中 field = code）。 */
export function codeError(e: unknown): string | undefined {
  if (!(e instanceof ApiError)) return undefined
  return e.fieldErrors.find((f) => f.field === 'code')?.message
}

/** 提交的值：去掉空字符串、undefined 与空数组。 */
export function formValues(data: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(data)) {
    if (v === undefined || v === null || v === '' || (Array.isArray(v) && v.length === 0)) continue
    out[k] = v
  }
  return out
}

/** 进度链接 → 路由内路径（/s/<token>）。 */
export function statusPath(url: string): string | undefined {
  const i = url.indexOf(`${PUBLIC_BASENAME}/s/`)
  return i < 0 ? undefined : url.slice(i + PUBLIC_BASENAME.length)
}

/** 邮箱格式的粗略检查（以后端为准）。 */
export function looksLikeEmail(s: string): boolean {
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(s.trim())
}
