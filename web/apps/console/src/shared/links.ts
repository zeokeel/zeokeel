import { type NotificationLink, pageLinkPath } from '@zeokeel/api-client'
import { siteBase } from '@zeokeel/renderer'

const NAME = /^[a-z][a-z0-9_]*$/
const enc = encodeURIComponent

export type LinkEnv = 'prod' | 'test'

/** 审批中心路由（应用站点 /a/<key>/approvals，测试版 /t/<key>/approvals）；instance 给出时打开该实例的详情。 */
export function approvalsPath(app: string, instance?: string, env: LinkEnv = 'prod'): string {
  const base = `${siteBase(app, env)}/approvals`
  return instance ? `${base}?instance=${enc(instance)}` : base
}

/**
 * 通知链接（第 4.5.5 节）→ 应用站点路由；平台页面链接 `{page}` → 对应页面（ADR-245）（测试版通知指向 /t/<key>，第 12.12.3 节）。审批通知的 object 为 "approval"、
 * id 为实例 ID（后端 workflow.approvalLink），打开审批中心；其他链接打开记录详情、对象列表或应用首页。结构不合法时返回 undefined。
 */
export function notificationPath(link: NotificationLink | null | undefined, env: LinkEnv = 'prod'): string | undefined {
  // 平台页面链接（ADR-245）：助理对话、确认页、待我处理、用量、计费等
  if (link && typeof link.page === 'string') return pageLinkPath(link)
  if (!link || typeof link.app !== 'string' || !NAME.test(link.app)) return undefined
  const { app, object, id } = link
  const base = siteBase(app, env)
  if (typeof object !== 'string' || object === '') return base
  if (!NAME.test(object)) return undefined
  if (object === 'approval') return approvalsPath(app, typeof id === 'string' && id ? id : undefined, env)
  const list = `${base}/objects/${enc(object)}`
  return typeof id === 'string' && id ? `${list}/${enc(id)}` : list
}
