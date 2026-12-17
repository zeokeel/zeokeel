// 审批委托（休假代审）的表单逻辑（ADR-075；platform.delegate.*）。
import { type ApprovalDelegate, type DelegateSetInput, type DelegateState, delegateState } from '@zeokeel/api-client'

type Instant = { toISOString(): string }

export interface DelegateForm {
  delegateId?: string | undefined
  range?: readonly [Instant, Instant] | null | undefined
  appMode: 'all' | 'some'
  apps?: string[] | undefined
  reason?: string | undefined
}

/** 表单的问题：委托给自己（self）、结束不晚于开始（range）；没有问题为 undefined。 */
export function delegateProblem(f: DelegateForm, meId: string | undefined): 'self' | 'range' | undefined {
  if (f.delegateId && meId && f.delegateId === meId) return 'self'
  const [a, b] = f.range ?? []
  if (a && b && new Date(b.toISOString()).getTime() <= new Date(a.toISOString()).getTime()) return 'range'
  return undefined
}

/** 表单 → platform.delegate.set；userId 为空时是本人，否则为平台管理员替他人设置。 */
export function delegateInput(f: DelegateForm, userId?: string): DelegateSetInput {
  const [a, b] = f.range ?? []
  const out: DelegateSetInput = {
    ...(userId ? { userId } : {}),
    delegateId: f.delegateId ?? '',
    startsAt: a ? a.toISOString() : '',
    endsAt: b ? b.toISOString() : '',
  }
  if (f.appMode === 'some' && f.apps?.length) out.apps = [...f.apps]
  const reason = f.reason?.trim()
  if (reason) out.reason = reason
  return out
}

/** 受托人自己在 [start, end) 内也设置了委托（委托不传递：待办仍交给受托人本人）。 */
export function overlapsDelegation(
  theirs: readonly Pick<ApprovalDelegate, 'startsAt' | 'endsAt'>[],
  start: string,
  end: string,
): boolean {
  const s = new Date(start).getTime()
  const e = new Date(end).getTime()
  return theirs.some((d) => new Date(d.startsAt).getTime() < e && new Date(d.endsAt).getTime() > s)
}

const RANK: Record<DelegateState, number> = { active: 0, upcoming: 1, ended: 2 }

/** 生效中在前，其次未开始，已结束在后；同组按开始时间。 */
export function sortDelegates<T extends Pick<ApprovalDelegate, 'startsAt' | 'endsAt'>>(
  items: readonly T[],
  now: Date = new Date(),
): T[] {
  return [...items].sort(
    (a, b) =>
      RANK[delegateState(a, now)] - RANK[delegateState(b, now)] ||
      new Date(a.startsAt).getTime() - new Date(b.startsAt).getTime(),
  )
}
