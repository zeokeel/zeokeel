/** 一次应用访问：个人偏好 recent 中的 {app, at}（第 12.11.2 节）。 */
export interface RecentVisit {
  app: string
  at: string
}

/** 参与排序的应用字段（platform.app.list 的项；updatedAt 为 v2 新增，旧后端缺失）。 */
export interface ActivityApp {
  key: string
  createdAt?: string | null
  launchedAt?: string | null
  updatedAt?: string | null
}

const ms = (v: string | null | undefined) => {
  const t = v ? Date.parse(v) : Number.NaN
  return Number.isNaN(t) ? 0 : t
}

/** 从个人偏好 recent 的原始值取访问记录（丢弃结构不符的项）。 */
export function recentVisits(v: unknown): RecentVisit[] {
  if (!Array.isArray(v)) return []
  return v.flatMap((x): RecentVisit[] => {
    if (!x || typeof x !== 'object') return []
    const r = x as Record<string, unknown>
    return typeof r.app === 'string' && typeof r.at === 'string' ? [{ app: r.app, at: r.at }] : []
  })
}

/**
 * 我的应用按最近使用排序（第 12.11.2 节、ADR-038；控制台工作台、/apps 与移动端 /m 共用）：每个应用的活动时间取本人最近访问
 * （recent 中该应用最晚的一条，正式版或测试版）与应用最近更新（updatedAt；旧后端没有时取 launchedAt、createdAt）中较晚者，
 * 倒序；相同时按 key。返回新数组。
 */
export function byRecentActivity<T extends ActivityApp>(apps: readonly T[], recent: readonly RecentVisit[]): T[] {
  const visited = new Map<string, number>()
  for (const r of recent) visited.set(r.app, Math.max(visited.get(r.app) ?? 0, ms(r.at)))
  const at = (a: T) => Math.max(visited.get(a.key) ?? 0, ms(a.updatedAt), ms(a.launchedAt), ms(a.createdAt))
  return apps
    .map((a) => ({ a, t: at(a) }))
    .sort((x, y) => y.t - x.t || x.a.key.localeCompare(y.a.key))
    .map((x) => x.a)
}
