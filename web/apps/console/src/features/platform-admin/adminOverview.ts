// 管理概览（/admin 顶部，ADR-487）的纯逻辑：把就绪清单、应用列表与系统状态汇成 "需要处理" 与关键数字。
// 每份数据只在当前管理员有对应权限时才会读取；读不到（undefined）时不产生待办、不显示对应数字。
import type { AppItem, SystemStatusOutput } from '@zeokeel/api-client'
import { missingModels, type ReadinessOutput, readinessHref } from './readinessLogic.ts'

export interface AttentionItem {
  key: string
  tone: 'error' | 'warning'
  href: string
  /** 就绪项：文案键 readiness.item.<item>.title / .<status>。 */
  readiness?: { item: string; status: string }
  /** 缺价目的模型名（逗号分隔）。 */
  models?: string
  /** 就绪项的原因（facts.reason，如浏览器插件不可用的原因）。 */
  reason?: string
  count?: number
  /** 运维检查的名称与说明（后端原文）。 */
  title?: string
  text?: string
}

export interface OverviewInput {
  readiness?: ReadinessOutput | undefined
  status?: SystemStatusOutput | undefined
  apps?: readonly AppItem[] | undefined
}

const ALIVE = new Set(['active', 'disabled'])

export function adminAttention({ readiness, status, apps }: OverviewInput): AttentionItem[] {
  const out: AttentionItem[] = []
  for (const i of readiness?.items ?? []) {
    if (i.status !== 'todo' && i.status !== 'warn') continue
    const models = missingModels(i).join('、')
    const reason = typeof i.facts.reason === 'string' ? i.facts.reason : ''
    out.push({
      key: `readiness.${i.key}`,
      tone: i.blocking || i.status === 'todo' ? 'error' : 'warning',
      href: readinessHref(i),
      readiness: { item: i.key, status: i.status },
      ...(models ? { models } : {}),
      ...(reason ? { reason } : {}),
    })
  }
  const ownerless = (apps ?? []).filter((a) => ALIVE.has(a.status) && a.ownerCount === 0).length
  if (ownerless > 0)
    out.push({ key: 'apps.ownerless', tone: 'warning', href: '/admin/apps?view=list', count: ownerless })
  const ops = status?.health?.ops
  for (const c of ops?.checks ?? []) {
    if (c.status !== 'error' && c.status !== 'warning') continue
    out.push({
      key: `check.${c.id}`,
      tone: c.status === 'error' ? 'error' : 'warning',
      href: '/admin/system',
      title: c.name,
      ...(c.message ? { text: c.message } : {}),
    })
  }
  const failed = ops?.failedJobs.length ?? 0
  if (failed > 0) out.push({ key: 'jobs.failed', tone: 'warning', href: '/admin/jobs', count: failed })
  // 阻塞项在前（稳定排序，同级保持来源顺序）
  return out.sort((a, b) => (a.tone === b.tone ? 0 : a.tone === 'error' ? -1 : 1))
}

export interface OverviewNumbers {
  appsLive?: number
  appsTotal?: number
  tokensToday?: number
  running?: number
}

export function adminNumbers({ status, apps }: OverviewInput): OverviewNumbers {
  const out: OverviewNumbers = {}
  if (apps) {
    out.appsLive = apps.filter((a) => a.status === 'active').length
    out.appsTotal = apps.filter((a) => ALIVE.has(a.status)).length
  }
  const tokens = status?.assistant?.tokensToday
  if (typeof tokens === 'number') out.tokensToday = tokens
  const running = status?.health?.assistant.running
  if (typeof running === 'number') out.running = running
  return out
}
