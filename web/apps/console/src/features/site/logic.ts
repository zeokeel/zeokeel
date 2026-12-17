// 应用站点外壳的纯逻辑（第 12.12 节），便于单元测试。
import type { AppItem } from '@zeokeel/api-client'
import type { SiteBranding } from '@zeokeel/renderer'

export type SiteEnv = 'prod' | 'test'

export { isAppDeveloper, type SiteStatus, type SiteStatusInput, siteStatus } from '@zeokeel/renderer'

/** 登录后只回到站内路径（以单个 / 开头），防止开放重定向（第 12.12.1 节）。 */
export function safeReturnTo(v: string | null | undefined): string {
  return v?.startsWith('/') && !v.startsWith('//') && !v.startsWith('/\\') ? v : '/'
}

/** 登录页地址：returnTo 为当前站点路径。 */
export function loginHref(pathname: string, search = ''): string {
  return `/login?returnTo=${encodeURIComponent(pathname + search)}`
}

/** 手机版中的同一页面：/m 前缀 + 当前路径与查询参数（第 12.6 节）。 */
export function mobileHref(pathname: string, search = ''): string {
  return `/m${pathname}${search}`
}

/** 顶部菜单最多 7 项；超出时前 6 项显示，其余收入 "更多"（第 5.4 节 navLayout: top）。 */
export function splitTopMenu<T>(items: readonly T[], max = 7): { visible: T[]; more: T[] } {
  if (items.length <= max) return { visible: [...items], more: [] }
  return { visible: items.slice(0, max - 1), more: items.slice(max - 1) }
}

/** 站点密度：用户个人偏好（platform.ui.preferences.density）优先，否则 branding.density（第 5.4 节）。 */
export function siteDensity(
  branding: SiteBranding['density'] | undefined,
  preference: string | undefined,
): 'default' | 'compact' {
  const d = preference === 'compact' || preference === 'comfortable' ? preference : branding
  return d === 'compact' ? 'compact' : 'default'
}

/** v2 的 platform.app.list 项（myAccess 由后端 v2 提供，旧后端省略）。 */
export type SiteAppListItem = AppItem & {
  myAccess?: { prod: boolean; test: boolean; admin: boolean }
  branding?: { title?: string; icon?: string; logo?: string; primaryColor?: string }
}

/** "切换应用" 的候选：用户可访问的其他已启用应用；可访问的应用 < 2 时为空（第 12.12.2 节）。 */
export function switchableApps(apps: readonly SiteAppListItem[], current: string): SiteAppListItem[] {
  const usable = apps.filter((a) => a.status === 'active' && (a.myAccess ? a.myAccess.prod : true))
  if (usable.length < 2) return []
  return usable.filter((a) => a.key !== current)
}

/** 工作台"最近访问"的一条（不含时间，第 12.11.2 节）。 */
export interface SiteRecent {
  app: string
  env: SiteEnv
  object?: string
  id?: string
  title: string
}

/**
 * 站点内路由变化时记入"最近访问"的条目：记录详情记为记录（标题为 "对象名 · 记录标题"；记录尚未加载时只有对象名，
 * 不显示记录 ID），其余站内页面记为应用；编辑页与站外路径不记。
 */
export function siteRecentEntry(
  pathname: string,
  app: string,
  env: SiteEnv,
  appTitle: string,
  objectTitles: Readonly<Record<string, string>> = {},
  recordTitle?: string,
): SiteRecent | undefined {
  const m = /^\/[at]\/([^/]+)(\/.*)?$/.exec(pathname)
  if (!m || decodeURIComponent(m[1] ?? '') !== app) return undefined
  const rest = (m[2] ?? '').split('/').filter(Boolean).map(decodeURIComponent)
  if (rest[0] === 'objects' && rest.length >= 4) return undefined
  if (rest[0] === 'objects' && rest.length === 3 && rest[2] !== 'new') {
    const [, object = '', id = ''] = rest
    const objectTitle = objectTitles[object] ?? object
    return { app, env, object, id, title: recordTitle ? `${objectTitle} · ${recordTitle}` : objectTitle }
  }
  return { app, env, title: appTitle }
}

/** 记录的显示标题：对象标题字段（titleField）的值；没有标题字段或值为空时为 undefined。 */
export function recordTitle(rec: Readonly<Record<string, unknown>> | undefined, titleField: string | undefined) {
  const v = rec && titleField ? rec[titleField] : undefined
  if (typeof v === 'string') return v.trim() || undefined
  if (typeof v === 'number') return String(v)
  return undefined
}

/** 站点侧栏随视口宽度的布局（第 12.12.2 节、ADR-136）。 */
export interface SiteSiderLayout {
  /** expanded：展开；collapsed：默认折叠为图标栏（悬停显示名称）；drawer：不显示侧栏，菜单收进抽屉。 */
  mode: 'expanded' | 'collapsed' | 'drawer'
  /** 展开时的宽度（drawer 为 0）。 */
  width: number
}

const SIDER_WIDE = 232
const SIDER_COMPACT = 200

/**
 * ≥ 1200 展开（232）；992–1199（笔记本缩放后的 1024、1100 等）仍展开，宽 200，菜单项不被截成单字；
 * 768–991 默认折叠为图标栏；< 768 用抽屉。
 */
export function siteSider(viewportWidth: number): SiteSiderLayout {
  if (viewportWidth < 768) return { mode: 'drawer', width: 0 }
  if (viewportWidth >= 1200) return { mode: 'expanded', width: SIDER_WIDE }
  return { mode: viewportWidth >= 992 ? 'expanded' : 'collapsed', width: SIDER_COMPACT }
}
