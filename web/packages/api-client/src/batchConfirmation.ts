// 批量确认（第 23.5.4.1 节、第 23.5.7.4 节，ADR-387、388）：platform.confirmation.view 在 kind = batch 时返回 batch 详情。
// 桌面与手机的确认卡共用这里的展示逻辑（名单、正文、差异、进度）。
import type { ConfirmationStatus } from './confirmation.ts'
import { asNumber, asString } from './json.ts'

export type BatchItemStatus = 'pending' | 'done' | 'failed'

export interface BatchConfirmItem {
  index: number
  /** 对象名称（人名、群名等）。 */
  target: string
  content: string
  /** 执行器给出的差异说明（可选）。 */
  diff?: string
  /** 内容是否与正文（出现最多的一份）不同。 */
  differs: boolean
  status: BatchItemStatus
  error?: string
}

export interface BatchConfirmData {
  /** 动作词："发送"；按钮为 "全部发送 / 不发送"、进度为 "已发送 7 / 12"。 */
  action: string
  total: number
  mainContent: string
  differCount: number
  items: BatchConfirmItem[]
  succeeded: number
  failed: number
  identity?: string
  note?: string
  /** 是否提供 "这次对话里，再发给这些人不用问我"。 */
  ruleAvailable: boolean
  ruleLabel?: string
}

const str = (v: unknown): string => asString(v, '')
const num = (v: unknown, d: number): number => asNumber(v, d)

function toItem(v: unknown, i: number): BatchConfirmItem {
  const o = v && typeof v === 'object' ? (v as Record<string, unknown>) : {}
  const status = o.status === 'done' || o.status === 'failed' ? o.status : 'pending'
  const it: BatchConfirmItem = {
    index: num(o.index, i),
    target: str(o.target),
    content: str(o.content),
    differs: o.differs === true,
    status,
  }
  if (str(o.diff)) it.diff = str(o.diff)
  if (str(o.error)) it.error = str(o.error)
  return it
}

/** toBatchData 把后端的 batch 详情转换为确认卡结构；不是对象时返回 undefined。 */
export function toBatchData(raw: unknown): BatchConfirmData | undefined {
  if (!raw || typeof raw !== 'object') return undefined
  const o = raw as Record<string, unknown>
  const items = Array.isArray(o.items) ? o.items.map(toItem) : []
  const b: BatchConfirmData = {
    action: str(o.action) || '执行',
    total: num(o.total, items.length),
    mainContent: str(o.mainContent),
    differCount: num(o.differCount, items.filter((it) => it.differs).length),
    items,
    succeeded: num(o.succeeded, 0),
    failed: num(o.failed, 0),
    ruleAvailable: o.ruleAvailable === true,
  }
  if (str(o.identity)) b.identity = str(o.identity)
  if (str(o.note)) b.note = str(o.note)
  if (str(o.ruleLabel)) b.ruleLabel = str(o.ruleLabel)
  return b
}

/** previewNames 返回名单里先显示的几项与其余人数。 */
export function previewNames(names: readonly string[], n: number): { shown: string[]; rest: number } {
  return { shown: names.slice(0, n), rest: Math.max(0, names.length - n) }
}

export interface DiffSegment {
  text: string
  changed: boolean
}

/**
 * diffSegments 标出 other 与正文 base 不同的部分：去掉共同的开头与结尾，中间一段为不同。
 * 群发内容通常只有称呼、日期等一处不同，这样足够直观，也不需要引入差异算法库。
 */
export function diffSegments(base: string, other: string): DiffSegment[] {
  const a = Array.from(base)
  const b = Array.from(other)
  let p = 0
  while (p < a.length && p < b.length && a[p] === b[p]) p++
  let s = 0
  while (s < a.length - p && s < b.length - p && a[a.length - 1 - s] === b[b.length - 1 - s]) s++
  const out: DiffSegment[] = []
  const head = b.slice(0, p).join('')
  const mid = b.slice(p, b.length - s).join('')
  const tail = b.slice(b.length - s).join('')
  if (head) out.push({ text: head, changed: false })
  if (mid) out.push({ text: mid, changed: true })
  if (tail) out.push({ text: tail, changed: false })
  return out.length ? out : [{ text: '', changed: false }]
}

export type BatchPhase = 'pending' | 'running' | 'done' | 'rejected' | 'expired'

/** batchPhase 是确认卡的阶段：待决定、执行中（approved）、已结束、已取消、已过期。 */
export function batchPhase(status: ConfirmationStatus | string, expiresAt: string, now: Date): BatchPhase {
  switch (status) {
    case 'pending':
      return expiresAt && new Date(expiresAt).getTime() <= now.getTime() ? 'expired' : 'pending'
    case 'approved':
      return 'running'
    case 'executed':
    case 'failed':
      return 'done'
    case 'rejected':
      return 'rejected'
    default:
      return 'expired'
  }
}

/** batchCounts 按逐项状态计数（执行中显示 "已发送 N / 总数"）。 */
export function batchCounts(b: BatchConfirmData): {
  finished: number
  succeeded: number
  failed: number
  total: number
} {
  let succeeded = 0
  let failed = 0
  for (const it of b.items) {
    if (it.status === 'done') succeeded++
    else if (it.status === 'failed') failed++
  }
  return { finished: succeeded + failed, succeeded, failed, total: b.items.length || b.total }
}
