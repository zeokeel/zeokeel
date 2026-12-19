// 系统状态页的三张健康卡（platform.system.status 的 health 段，第 15.8 节，ADR-248）：纯逻辑，便于单测。
import type {
  SystemCheck,
  SystemCheckStatus,
  SystemFailedJob,
  SystemHealth,
  SystemHealthStatus,
  SystemOps,
} from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

export type HealthCardKey = 'assistant' | 'billing' | 'runtime'

export interface HealthFact {
  /** 文案键 systemHealth.fact.<key>。 */
  key: string
  value: number | string
  /** 需要引起注意的数值（如 24 小时内卡住 > 0）用警告语义；0 保持中性。 */
  tone?: 'warning'
}

export interface HealthCard {
  key: HealthCardKey
  status: SystemHealthStatus
  tone: StatusTone
  facts: HealthFact[]
  /** 需要关注或未启用时的业务化原因（文案键 systemHealth.reason.<reason>）。 */
  reason?: string
  /** 后端给出的原文说明（计费问题、运行环境未启用原因）。 */
  detail?: string
  /** 去处理的页面。 */
  link: string
  /** 不影响状态的补充说明（文案键 systemHealth.note.<note>），如磁盘配额为软限制。 */
  note?: string
}

const TONE: Record<SystemHealthStatus, StatusTone> = { ok: 'success', degraded: 'warning', off: 'neutral' }

export function healthCards(h: SystemHealth | undefined): HealthCard[] {
  if (!h) return []
  const a = h.assistant
  const assistant: HealthCard = {
    key: 'assistant',
    status: a.status,
    tone: TONE[a.status] ?? 'neutral',
    facts: [
      { key: 'running', value: a.running ?? 0 },
      { key: 'waiting', value: a.waiting ?? 0 },
      {
        key: 'blocked24h',
        value: a.blocked24h ?? 0,
        ...((a.blocked24h ?? 0) > 0 ? { tone: 'warning' as const } : {}),
      },
      { key: 'failed24h', value: a.failed24h ?? 0 },
      { key: 'done24h', value: a.done24h ?? 0 },
    ],
    reason: a.status === 'off' ? 'assistantOff' : a.status === 'degraded' ? 'assistantBlocked' : undefined,
    link: a.status === 'off' ? '/admin/models' : '/admin/assistant',
  }
  const b = h.billing
  const billing: HealthCard = {
    key: 'billing',
    status: b.status,
    tone: TONE[b.status] ?? 'neutral',
    facts: [{ key: 'mode', value: b.enforced ? 'enforced' : 'metering' }],
    reason: b.status === 'degraded' ? 'billingProblem' : undefined,
    detail: b.problems?.[0],
    link: '/admin/models/billing',
  }
  const r = h.runtime
  const runtime: HealthCard = {
    key: 'runtime',
    status: r.status,
    tone: TONE[r.status] ?? 'neutral',
    facts: r.enabled
      ? [
          { key: 'active', value: r.active ?? 0 },
          { key: 'failed15m', value: r.failed15m ?? 0 },
          ...(r.diskMode ? [{ key: 'disk', value: r.diskMode === 'image' ? 'diskHard' : 'diskSoft' }] : []),
        ]
      : [],
    note: r.enabled && r.diskMode === 'measure' ? 'diskSoft' : undefined,
    reason: r.status === 'off' ? 'runtimeOff' : r.status === 'degraded' ? 'runtimeFailed' : undefined,
    detail: r.status === 'off' ? r.reason : undefined,
    link: '/admin/runtime',
  }
  return [assistant, billing, runtime]
}

// ---- 运维检查卡（health.ops，ADR-481）：doctor 的运维检查与近 24 小时最终失败的任务 ----

const CHECK_TONE: Record<SystemCheckStatus, StatusTone> = {
  ok: 'success',
  info: 'neutral',
  warning: 'warning',
  error: 'error',
}

export interface OpsView {
  /** 整体色调：有错误为 error，有警告或失败任务为 warning，否则 success。 */
  tone: StatusTone
  checks: (SystemCheck & { tone: StatusTone })[]
  failedJobs: SystemFailedJob[]
}

export function opsView(ops: SystemOps | undefined): OpsView | undefined {
  if (!ops) return undefined
  const checks = (ops.checks ?? []).map((c) => ({ ...c, tone: CHECK_TONE[c.status] ?? 'neutral' }))
  const failedJobs = ops.failedJobs ?? []
  let tone: StatusTone = 'success'
  if (checks.some((c) => c.status === 'error')) tone = 'error'
  else if (checks.some((c) => c.status === 'warning') || failedJobs.length > 0) tone = 'warning'
  return { tone, checks, failedJobs }
}
