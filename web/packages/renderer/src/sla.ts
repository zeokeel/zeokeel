import type { SLAItem } from '@zeokeel/api-client'

/** 详情页服务时限区块的显示（ADR-091）：颜色、说明行与相关秒数。 */
export interface SLAViewModel {
  tone: 'processing' | 'warning' | 'error' | 'success' | 'default'
  /** remaining 剩余；overdue 已超出；finishedAt 完成时间；breachedAt 超时时间；none 不显示说明。 */
  line: 'remaining' | 'overdue' | 'finishedAt' | 'breachedAt' | 'none'
  seconds: number
}

/** 预警阈值：剩余不足目标的 20% 或不足 1 小时。 */
function nearDue(remaining: number, target: number | undefined): boolean {
  return remaining <= 3600 || (target !== undefined && target > 0 && remaining <= target * 0.2)
}

export function slaView(it: SLAItem): SLAViewModel {
  const rem = it.remainingSeconds
  switch (it.status) {
    case 'running':
      if (rem === undefined) return { tone: 'processing', line: 'none', seconds: 0 }
      if (rem < 0) return { tone: 'error', line: 'overdue', seconds: -rem }
      return { tone: nearDue(rem, it.targetSeconds) ? 'warning' : 'processing', line: 'remaining', seconds: rem }
    case 'paused':
      return rem !== undefined && rem < 0
        ? { tone: 'error', line: 'overdue', seconds: -rem }
        : { tone: 'default', line: rem === undefined ? 'none' : 'remaining', seconds: rem ?? 0 }
    case 'breached':
      if (it.stoppedAt) return { tone: 'error', line: 'breachedAt', seconds: 0 }
      return {
        tone: 'error',
        line: rem !== undefined ? 'overdue' : 'none',
        seconds: rem !== undefined ? Math.abs(rem) : 0,
      }
    case 'met':
      return { tone: 'success', line: it.stoppedAt ? 'finishedAt' : 'none', seconds: 0 }
    default:
      return { tone: 'default', line: 'none', seconds: 0 }
  }
}

/** 时长文案：秒数按分钟向上取整，拆成小时与分钟（文案键与参数）。 */
export function slaDuration(seconds: number): { key: string; values: Record<string, number> } {
  const s = Math.abs(seconds)
  if (s < 60) return { key: 'sla.lessThanMinute', values: {} }
  const total = Math.ceil(s / 60)
  const h = Math.floor(total / 60)
  const m = total % 60
  if (h === 0) return { key: 'sla.minutes', values: { m } }
  if (m === 0) return { key: 'sla.hours', values: { h } }
  return { key: 'sla.hoursMinutes', values: { h, m } }
}

/** 时限的时间点：按用户时区显示到分钟（YYYY-MM-DD HH:mm）。 */
export function slaTime(iso: string, timeZone: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  }).formatToParts(d)
  const p = (t: string) => parts.find((x) => x.type === t)?.value ?? ''
  return `${p('year')}-${p('month')}-${p('day')} ${p('hour')}:${p('minute')}`
}
