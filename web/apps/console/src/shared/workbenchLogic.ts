import {
  type AppItemV2,
  appPermission,
  type MePermissions,
  type RecentEntry,
  type TemplateItem,
} from '@zeokeel/api-client'
import { type StudioAccess, studioEntry } from '../shell/studioNav.ts'

/** 工作台显示的待办条数。 */
export const TASKS_SHOWN = 10
/** 个人偏好 recent 的条数上限。 */
export const RECENT_MAX = 20

function isRecent(v: unknown): v is RecentEntry {
  if (!v || typeof v !== 'object') return false
  const r = v as Record<string, unknown>
  return (
    typeof r.app === 'string' &&
    (r.env === 'prod' || r.env === 'test') &&
    typeof r.title === 'string' &&
    typeof r.at === 'string' &&
    !Number.isNaN(Date.parse(r.at)) &&
    (r.object === undefined || typeof r.object === 'string') &&
    (r.id === undefined || typeof r.id === 'string')
  )
}

/** 解析个人偏好 recent：丢弃非法项，按时间倒序，最多 20 条。 */
export function parseRecent(v: unknown): RecentEntry[] {
  if (!Array.isArray(v)) return []
  return v
    .filter(isRecent)
    .sort((a, b) => b.at.localeCompare(a.at))
    .slice(0, RECENT_MAX)
}

const same = (a: RecentEntry, b: RecentEntry) =>
  a.app === b.app && a.env === b.env && (a.object ?? '') === (b.object ?? '') && (a.id ?? '') === (b.id ?? '')

/** 记一次访问：去重后放在最前，最多 20 条。 */
export function pushRecent(list: readonly RecentEntry[], e: RecentEntry): RecentEntry[] {
  return [e, ...list.filter((x) => !same(x, e))].slice(0, RECENT_MAX)
}

/** 我的应用按最近使用排序：与移动端共用 @zeokeel/ui 的实现（第 12.11.2 节、ADR-038）。 */
export { byRecentActivity } from '@zeokeel/ui'

export type GreetingKey = 'morning' | 'noon' | 'afternoon' | 'evening'

export function greetingKey(hour: number): GreetingKey {
  if (hour >= 5 && hour < 11) return 'morning'
  if (hour >= 11 && hour < 13) return 'noon'
  if (hour >= 13 && hour < 18) return 'afternoon'
  return 'evening'
}

type SearchApp = Pick<AppItemV2, 'key' | 'name' | 'description' | 'branding'>

/**
 * 应用显示名：应用名称（用户起的名字）。品牌标题不可靠（空白应用为 key、模板应用为模板标题），
 * 只参与搜索匹配；工作台卡片、全局搜索下拉、最近访问的应用条目一致（走查 L1）。
 */
export function appDisplayName(a: Pick<AppItemV2, 'name'>): string {
  return a.name
}

/** 最近访问条目的标题：应用级条目（没有对象与记录）用当前应用名称，其余用访问时记下的标题。 */
export function recentLabel(
  e: { app: string; object?: string | undefined; id?: string | undefined; title: string },
  app: Pick<AppItemV2, 'name'> | undefined,
): string {
  return !e.id && !e.object && app ? appDisplayName(app) : e.title
}

/** 最近访问的第二行：记录 / 对象条目写所属应用名；应用条目本身不重复应用名，也不显示应用标识。 */
export function recentSubline(
  e: { app: string; object?: string | undefined; id?: string | undefined; title: string },
  app: Pick<AppItemV2, 'name'> | undefined,
): string | undefined {
  if (!e.id && !e.object) return undefined
  return app ? appDisplayName(app) : undefined
}
type SearchTemplate = Pick<TemplateItem, 'name' | 'title' | 'summary'>

/** 全局搜索：前端过滤应用显示名（品牌标题）/ 名称 / key / 描述与模板标题 / 摘要（第 12.11.1 节）。 */
export function searchConsole<A extends SearchApp, T extends SearchTemplate>(
  q: string,
  apps: readonly A[],
  templates: readonly T[],
): { apps: A[]; templates: T[] } {
  const s = q.trim().toLowerCase()
  if (!s) return { apps: [], templates: [] }
  const hit = (...xs: Array<string | null | undefined>) => xs.some((x) => x?.toLowerCase().includes(s))
  return {
    apps: apps.filter((a) => hit(a.branding?.title, a.name, a.key, a.description)),
    templates: templates.filter((t) => hit(t.title, t.name, t.summary)),
  }
}

/** 工作台副标语：AI 未配置时不承诺"交给内置 AI"，改为引导先用模板或空白应用。 */
export function subtitleKey(
  canCreate: boolean,
  ai: boolean | undefined,
): 'workbench.subtitle' | 'workbench.subtitleNoAi' | 'workbench.subtitlePortal' {
  if (!canCreate) return 'workbench.subtitlePortal'
  return ai === false ? 'workbench.subtitleNoAi' : 'workbench.subtitle'
}

/** 本人在某应用的入口权限：优先 platform.me.permissions.apps[]，未列出时回退到 platform.app.list 的 myAccess。 */
export function appAccessOf(a: Pick<AppItemV2, 'key' | 'myAccess'>, perms: MePermissions | undefined): StudioAccess {
  const p = appPermission(perms, a.key)
  if (p) return { develop: p.develop, manage: p.manage }
  const m = a.myAccess
  return { develop: !!(m?.develop ?? m?.admin), manage: !!(m?.manage ?? m?.admin) }
}

/** 卡片入口（第 12.11.2 节）：终端用户 "打开"；负责人 / 开发者另有 "构建"；只有业务管理员另有 "应用设置"。 */
export function cardLinks(
  a: AppItemV2,
  perms: MePermissions | undefined,
): { openHref?: string; buildHref?: string; settingsHref?: string } {
  const key = encodeURIComponent(a.key)
  const canOpen = a.myAccess ? a.myAccess.prod || a.myAccess.admin : true
  const entry = studioEntry(a.key, appAccessOf(a, perms))
  return {
    ...(canOpen ? { openHref: `/a/${key}` } : {}),
    ...(entry?.kind === 'studio' ? { buildHref: entry.to } : {}),
    ...(entry?.kind === 'settings' ? { settingsHref: entry.to } : {}),
  }
}
