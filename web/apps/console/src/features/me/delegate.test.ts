import { describe, expect, it } from 'vitest'
import { delegateInput, delegateProblem, overlapsDelegation, sortDelegates } from './delegate.ts'

const iso = (s: string) => ({ toISOString: () => new Date(s).toISOString() })

describe('审批委托表单', () => {
  const base = {
    delegateId: 'u2',
    range: [iso('2026-12-20T00:00:00Z'), iso('2026-12-27T00:00:00Z')] as const,
    appMode: 'all' as const,
    reason: ' 年假 ',
  }
  it('delegateInput：全部应用时不带 apps；原因去空格', () => {
    expect(delegateInput(base)).toEqual({
      delegateId: 'u2',
      startsAt: '2026-12-20T00:00:00.000Z',
      endsAt: '2026-12-27T00:00:00.000Z',
      reason: '年假',
    })
    expect(delegateInput({ ...base, appMode: 'some', apps: ['crm'], reason: '' })).toEqual({
      delegateId: 'u2',
      startsAt: '2026-12-20T00:00:00.000Z',
      endsAt: '2026-12-27T00:00:00.000Z',
      apps: ['crm'],
    })
  })
  it('delegateInput：管理员为他人设置时带 userId', () => {
    expect(delegateInput(base, 'u9')).toEqual({
      userId: 'u9',
      delegateId: 'u2',
      startsAt: '2026-12-20T00:00:00.000Z',
      endsAt: '2026-12-27T00:00:00.000Z',
      reason: '年假',
    })
  })
  it('delegateProblem：不能委托给自己；结束时间须晚于开始时间', () => {
    expect(delegateProblem(base, 'u1')).toBeUndefined()
    expect(delegateProblem(base, 'u2')).toBe('self')
    expect(delegateProblem({ ...base, range: [base.range[1], base.range[0]] }, 'u1')).toBe('range')
  })
})

describe('委托不传递的提示', () => {
  const theirs = [
    { id: 'x', userId: 'u2', delegateId: 'u3', startsAt: '2026-12-25T00:00:00Z', endsAt: '2026-12-30T00:00:00Z' },
  ]
  it('受托人在同一期间也委托了别人时提示', () => {
    expect(overlapsDelegation(theirs, '2026-12-20T00:00:00Z', '2026-12-26T00:00:00Z')).toBe(true)
    expect(overlapsDelegation(theirs, '2026-12-20T00:00:00Z', '2026-12-25T00:00:00Z')).toBe(false)
  })
})

describe('委托列表排序', () => {
  it('生效中在前，其次未开始，已结束在后', () => {
    const now = new Date('2026-12-15T00:00:00Z')
    const d = (id: string, s: string, e: string) => ({ id, userId: 'u1', delegateId: 'u2', startsAt: s, endsAt: e })
    const out = sortDelegates(
      [
        d('ended', '2026-12-01T00:00:00Z', '2026-12-05T00:00:00Z'),
        d('upcoming', '2026-12-20T00:00:00Z', '2026-12-25T00:00:00Z'),
        d('active', '2026-12-10T00:00:00Z', '2026-12-18T00:00:00Z'),
      ],
      now,
    )
    expect(out.map((x) => x.id)).toEqual(['active', 'upcoming', 'ended'])
  })
})
