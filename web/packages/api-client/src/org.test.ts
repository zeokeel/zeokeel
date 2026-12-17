import { describe, expect, it } from 'vitest'
import { delegateState, handoverOutcome, handoverRunning, handoverTotals, primaryPosition } from './org.ts'

describe('委托状态 delegateState', () => {
  const d = { startsAt: '2026-12-10T00:00:00Z', endsAt: '2026-12-20T00:00:00Z' }
  it('开始前为 upcoming，期间为 active，结束后（含结束时刻）为 ended', () => {
    expect(delegateState(d, new Date('2026-12-09T23:59:59Z'))).toBe('upcoming')
    expect(delegateState(d, new Date('2026-12-10T00:00:00Z'))).toBe('active')
    expect(delegateState(d, new Date('2026-12-19T00:00:00Z'))).toBe('active')
    expect(delegateState(d, new Date('2026-12-20T00:00:00Z'))).toBe('ended')
  })
})

describe('离职交接', () => {
  const report = {
    apps: [
      {
        app: 'crm',
        title: '客户管理',
        status: 'succeeded',
        records: { moved: 120, total: 120 },
        tasks: 3,
        shares: 2,
        staticRefs: [],
      },
      {
        app: 'exp',
        title: '报销',
        status: 'succeeded',
        records: { moved: 5, total: 5 },
        tasks: 0,
        shares: 0,
        staticRefs: ['审批 “报销审批” 第 2 步写死了该员工'],
      },
      {
        app: 'inv',
        title: '库存',
        status: 'failed',
        records: { moved: 10, total: 40 },
        tasks: 0,
        shares: 0,
        staticRefs: [],
        error: '超时',
      },
    ],
  } as const
  it('handoverTotals：合计记录、待办、分享与需人工处理的引用数', () => {
    expect(handoverTotals(report.apps)).toEqual({ records: 135, tasks: 3, shares: 2, manual: 1 })
  })
  it('handoverOutcome：按应用分为成功、失败、需人工处理', () => {
    const o = handoverOutcome(report.apps)
    expect(o.succeeded.map((a) => a.app)).toEqual(['crm', 'exp'])
    expect(o.failed.map((a) => a.app)).toEqual(['inv'])
    expect(o.manual.map((a) => a.app)).toEqual(['exp'])
  })
  it('handoverOutcome：有不能转交的待办也列入需人工处理', () => {
    const o = handoverOutcome([
      { status: 'succeeded', staticRefs: [], skippedTasks: ['报销单 #12：接收人是发起人，不能审批自己的申请'] },
    ])
    expect(o.manual.length).toBe(1)
  })
  it('handoverRunning：排队与执行中需要继续轮询', () => {
    expect(handoverRunning('queued')).toBe(true)
    expect(handoverRunning('running')).toBe(true)
    expect(handoverRunning('succeeded')).toBe(false)
    expect(handoverRunning('failed')).toBe(false)
  })
})

describe('primaryPosition', () => {
  it('取主岗位；没有主岗位时取第一个；没有岗位为 undefined', () => {
    const a = { positionId: 'p1', code: 'A', name: '专员', level: 3, isPrimary: false }
    const b = { positionId: 'p2', code: 'B', name: '经理', level: 5, isPrimary: true }
    expect(primaryPosition([a, b])?.name).toBe('经理')
    expect(primaryPosition([a])?.name).toBe('专员')
    expect(primaryPosition(undefined)).toBeUndefined()
  })
})
