// AI 工作台左侧栏 "应用" 弹层与首屏应用卡片的纯逻辑（第 21.3.3 节，ADR-288、424）。

/** 个人偏好中固定应用的键（应用 key 数组，跨设备一致）。 */
export const PINNED_KEY = 'assistant.pinnedApps'
export const PINNED_MAX = 20

/** 偏好值 → 固定列表：只保留非空字符串、去重、最多 20 个。 */
export function parsePinned(v: unknown): string[] {
  if (!Array.isArray(v)) return []
  const out: string[] = []
  for (const x of v) {
    if (typeof x === 'string' && x !== '' && !out.includes(x)) out.push(x)
    if (out.length >= PINNED_MAX) break
  }
  return out
}

/** 固定 / 取消固定：未固定的追加到末尾，已固定的移除。 */
export function togglePinned(list: readonly string[], key: string): string[] {
  return list.includes(key) ? list.filter((k) => k !== key) : [...list, key].slice(-PINNED_MAX)
}

/** 固定的在前（按固定顺序），其余保持传入顺序（最近使用）；已不可用的固定项忽略。 */
export function orderApps<T extends { key: string }>(apps: readonly T[], pinned: readonly string[]): T[] {
  const byKey = new Map(apps.map((a) => [a.key, a]))
  const head = pinned.map((k) => byKey.get(k)).filter((a): a is T => a !== undefined)
  const set = new Set(head.map((a) => a.key))
  return [...head, ...apps.filter((a) => !set.has(a.key))]
}

/** 应用弹层的搜索（ADR-424）：名称或 key 包含关键词（不区分大小写）；空白不过滤，保持原顺序。 */
export function filterApps<T extends { key: string; name: string }>(apps: readonly T[], q: string): T[] {
  const k = q.trim().toLowerCase()
  if (k === '') return [...apps]
  return apps.filter((a) => a.name.toLowerCase().includes(k) || a.key.toLowerCase().includes(k))
}

/** 首屏卡片数：宽屏 6 张（两行三列），窄屏 4 张。 */
export function homeAppLimit(wide: boolean): number {
  return wide ? 6 : 4
}

/** 个人偏好 recent → 每个应用最近一次访问时间（ISO 字符串）。 */
export function lastVisits(recent: ReadonlyArray<{ app: string; at: string }>): Map<string, string> {
  const out = new Map<string, string>()
  for (const r of recent) {
    const t = Date.parse(r.at)
    if (Number.isNaN(t)) continue
    const prev = out.get(r.app)
    if (prev === undefined || Date.parse(prev) < t) out.set(r.app, r.at)
  }
  return out
}

export type AppAskPrompt =
  | { key: 'todo'; params: { name: string } }
  | { key: 'object'; params: { name: string; object: string } }
  | { key: 'generic'; params: { name: string } }

/** 应用卡片 "让助理帮我…" 预填的指令（文案键在 assistantWorkbench.aiwork.apps.ask.*）：有待办问待办，否则按第一个对象。 */
export function appAskPrompt(i: { name: string; todo: number; objects: readonly string[] }): AppAskPrompt {
  if (i.todo > 0) return { key: 'todo', params: { name: i.name } }
  const object = i.objects[0]
  if (object) return { key: 'object', params: { name: i.name, object } }
  return { key: 'generic', params: { name: i.name } }
}
