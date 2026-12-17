// 移动端应用内检索（ADR-117，第 13.2.3 节）：检索页地址与能力不存在判定；摘要切分用 api-client 的 snippetParts。
import { isApiErrorCode } from '@zeokeel/api-client'
import { type SiteEnvName, siteBase } from '@zeokeel/renderer'

/** searchPath：站点检索页（路由内路径），带关键词时附 ?q=。 */
export function searchPath(app: string, q: string, env: SiteEnvName = 'prod'): string {
  const k = q.trim()
  return `${siteBase(app, env)}/search${k ? `?q=${encodeURIComponent(k)}` : ''}`
}

/** searchDisabled：应用没有可检索的对象时能力不存在（not_found），显示固定提示而不是错误。 */
export function searchDisabled(e: unknown): boolean {
  return isApiErrorCode(e, 'not_found')
}
