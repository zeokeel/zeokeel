// 移动端路由与站点路径（规格第 12.2 节、第 12.6 节）。移动端挂在站点路径 /m/ 下，路由表与桌面端同构。
import { MOBILE_PAGES, type NotificationLink, pageLinkPath, safeNext } from '@zeokeel/api-client'
import { type SiteEnvName, siteBase } from '@zeokeel/renderer'

/** react-router 的 basename。 */
export const BASENAME = '/m'

const CONFIRM = /^\/confirm\/([A-Za-z0-9_-]{1,128})$/
const LEGACY_APP = /^\/m\/apps\/([^/]+)(\/.*)?$/
const NAME = /^[a-z][a-z0-9_]*$/
const enc = encodeURIComponent

/**
 * entryRedirect：页面加载时需要改写的地址（返回 undefined 表示不需要）。
 * - 后端把站点根的 /confirm/{id} 交给移动端时（确认链接 confirmUrl 是站点根路径，第 10.6.3 节），转到 /m/confirm/{id}；
 * - 直接打开 /m/index.html 或 /m 时转到 /m/；
 * - 旧地址 /m/apps/:app/* 转到应用站点 /m/a/:app/*（第 12.6 节）。
 */
export function entryRedirect(pathname: string, search: string): string | undefined {
  const m = CONFIRM.exec(pathname)
  if (m) return `${BASENAME}/confirm/${m[1]}${search}`
  const legacy = LEGACY_APP.exec(pathname)
  if (legacy) return `${BASENAME}/a/${legacy[1]}${legacy[2] ?? ''}${search}`
  if (pathname === `${BASENAME}/index.html` || pathname === BASENAME) return `${BASENAME}/${search}`
  return undefined
}

/** 登录页地址；带回跳地址（路由内路径）。 */
export function loginPath(from: string): string {
  if (from === '/' || from === '/login' || from.startsWith('/login?')) return '/login'
  return `/login?next=${enc(from)}`
}

/**
 * 会话过期（401）时要去的登录页；已经在登录页时返回 undefined。路由位置可能带 /m 前缀，先去掉再判断，
 * 否则登录页自己的 401 请求会再跳一次登录页、next 一层层嵌套，登录后落到 /m/m/login。
 */
export function expiredLoginPath(pathname: string, search: string): string | undefined {
  const inner =
    pathname === BASENAME ? '/' : pathname.startsWith(`${BASENAME}/`) ? pathname.slice(BASENAME.length) : pathname
  if (inner === '/login') return undefined
  return loginPath(inner + search)
}

/** 应用站点（路由内路径）：正式版 /a/<key>，测试版 /t/<key>（第 12.6 节、第 12.12 节）。 */
export const appPath = (app: string, env: SiteEnvName = 'prod') => siteBase(app, env)
export const objectPath = (app: string, object: string, env: SiteEnvName = 'prod') =>
  `${appPath(app, env)}/objects/${enc(object)}`
export const recordPath = (app: string, object: string, id: string, env: SiteEnvName = 'prod') =>
  `${objectPath(app, object, env)}/${enc(id)}`
export const approvalPath = (app: string, instance: string, env: SiteEnvName = 'prod') =>
  `${appPath(app, env)}/approvals/${enc(instance)}`

/**
 * 通知链接（第 4.5.5 节）→ 移动端路由。审批通知（object = "approval"，id 为实例 ID）打开审批详情，
 * 其他链接打开记录详情、对象列表或应用首页。结构不合法时返回 undefined。
 */
export function notificationPath(
  link: NotificationLink | null | undefined,
  env: SiteEnvName = 'prod',
): string | undefined {
  // 平台页面链接（ADR-245）：只跳转移动端有的页面（对话、确认、待我处理、工作区文件）；
  // 移动端没有任务详情页，只给了任务的助理链接打开助理首页（ADR-428）
  if (link && typeof link.page === 'string') {
    if (link.page === 'assistant') {
      const to = pageLinkPath(link)
      return to?.startsWith('/assistant/c/') ? to : '/assistant'
    }
    if (link.page === 'assistant_files') return '/assistant/files'
    return MOBILE_PAGES.has(link.page) ? pageLinkPath(link) : undefined
  }
  if (!link || typeof link.app !== 'string' || !NAME.test(link.app)) return undefined
  const { app, object, id } = link
  if (typeof object !== 'string' || object === '') return appPath(app, env)
  if (!NAME.test(object)) return undefined
  const hasId = typeof id === 'string' && id !== ''
  if (object === 'approval') return hasId ? approvalPath(app, id, env) : '/todo'
  return hasId ? recordPath(app, object, id, env) : objectPath(app, object, env)
}

/** siteReturnTo：登录后回到的站点路径（路由内路径加 /m 前缀），用作 OIDC 登录入口的 returnTo。 */
export function siteReturnTo(next: string | null | undefined): string {
  const p = safeNext(next)
  return p === '/' ? `${BASENAME}/` : `${BASENAME}${p}`
}
