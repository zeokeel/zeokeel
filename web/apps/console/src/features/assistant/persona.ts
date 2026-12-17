// 助理设置与记忆页的纯逻辑（第 21.14 节，ADR-256～258）。
import type { AgentMemoryItem, AgentProfile, AgentProfileUpdate } from '@zeokeel/api-client'

/** 「助理记得什么」页（第 21.14.3 节）。 */
export const MEMORY_PAGE_PATH = '/assistant/memory'

export interface PersonaDraft {
  name: string
  avatar: string
  guidelines: string
  memoryEnabled: boolean
}

/** 设置抽屉的初始草稿：员工没写过守则时显示组织默认模板。 */
export function draftOf(p: AgentProfile): PersonaDraft {
  return {
    name: p.name,
    avatar: p.avatar,
    guidelines: p.guidelinesSet ? p.guidelines : p.defaults.guidelines,
    memoryEnabled: p.memoryEnabled,
  }
}

/** 只提交改过的项；默认模板未改动时不提交守则（保持 "跟随组织默认"）。 */
export function profilePatch(p: AgentProfile, d: PersonaDraft): AgentProfileUpdate {
  const out: AgentProfileUpdate = {}
  const name = d.name.trim()
  if (name !== p.name) out.name = name
  if (d.avatar !== p.avatar) out.avatar = d.avatar
  const g = d.guidelines.trim()
  const shown = (p.guidelinesSet ? p.guidelines : p.defaults.guidelines).trim()
  if (g !== shown) out.guidelines = g
  if (d.memoryEnabled !== p.memoryEnabled) out.memoryEnabled = d.memoryEnabled
  return out
}

const AVATAR_TYPES = ['image/png', 'image/jpeg', 'image/webp']
/** 上传前的原图上限（会在浏览器裁成 128×128 再上传）。 */
export const AVATAR_SOURCE_MAX = 10 * 1024 * 1024

export function avatarFileError(f: { type: string; size: number }): 'invalid' | 'tooLarge' | undefined {
  if (!AVATAR_TYPES.includes(f.type)) return 'invalid'
  if (f.size > AVATAR_SOURCE_MAX) return 'tooLarge'
  return undefined
}

/** 把图片居中裁成正方形并缩放到 size×size，输出 data URL（优先 WebP，不支持时 PNG）。 */
export async function resizeAvatar(file: Blob, size = 128): Promise<string> {
  const bitmap = await createImageBitmap(file)
  const side = Math.min(bitmap.width, bitmap.height)
  const canvas = document.createElement('canvas')
  canvas.width = size
  canvas.height = size
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('canvas')
  ctx.drawImage(bitmap, (bitmap.width - side) / 2, (bitmap.height - side) / 2, side, side, 0, 0, size, size)
  const webp = canvas.toDataURL('image/webp', 0.85)
  return webp.startsWith('data:image/webp') ? webp : canvas.toDataURL('image/png')
}

/** 工作日志的日期显示：今天 / 昨天 / 日期（按浏览器本地日期）。 */
export function memoryDayLabel(day: string, now: Date = new Date()): 'today' | 'yesterday' | string {
  const fmt = (d: Date) =>
    `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
  if (day === fmt(now)) return 'today'
  const y = new Date(now)
  y.setDate(now.getDate() - 1)
  if (day === fmt(y)) return 'yesterday'
  return day
}

export type MemoryTimeKey = 'today' | 'week' | 'earlier'

/** 记忆页按更新时间分组（今天 / 最近 7 天 / 更早，浏览器本地日期；空组省略，组内保持原顺序，ADR-345）。 */
export function memoryTimeGroups(
  items: readonly AgentMemoryItem[],
  now: Date = new Date(),
): { key: MemoryTimeKey; items: AgentMemoryItem[] }[] {
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const weekAgo = today - 6 * 24 * 3600 * 1000
  const buckets: Record<MemoryTimeKey, AgentMemoryItem[]> = { today: [], week: [], earlier: [] }
  for (const m of items) {
    const t = new Date(m.updatedAt).getTime()
    buckets[t >= today ? 'today' : t >= weekAgo ? 'week' : 'earlier'].push(m)
  }
  return (['today', 'week', 'earlier'] as const)
    .filter((k) => buckets[k].length > 0)
    .map((k) => ({ key: k, items: buckets[k] }))
}

/** 是否提供 "全部清除"：没有任何记忆时不显示（r6 前端走查 B10）。 */
export function canClearMemory(counts: { longTerm: number; daily: number } | undefined): boolean {
  return !!counts && counts.longTerm + counts.daily > 0
}
