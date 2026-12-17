import { describe, expect, it } from 'vitest'
import { slaDuration, slaView } from './sla.ts'

describe('slaDuration', () => {
  it('把秒数拆成小时与分钟（向上取整到分钟）', () => {
    expect(slaDuration(0)).toEqual({ key: 'sla.lessThanMinute', values: {} })
    expect(slaDuration(59)).toEqual({ key: 'sla.lessThanMinute', values: {} })
    expect(slaDuration(61)).toEqual({ key: 'sla.minutes', values: { m: 2 } })
    expect(slaDuration(3600)).toEqual({ key: 'sla.hours', values: { h: 1 } })
    expect(slaDuration(5400)).toEqual({ key: 'sla.hoursMinutes', values: { h: 1, m: 30 } })
    expect(slaDuration(-7200)).toEqual({ key: 'sla.hours', values: { h: 2 } })
  })
})

describe('slaView', () => {
  it('计时中：剩余时间，不足 20% 或 1 小时内为预警', () => {
    expect(
      slaView({ name: 'a', title: 'A', status: 'running', remainingSeconds: 7200, targetSeconds: 14400 }),
    ).toMatchObject({
      tone: 'processing',
      line: 'remaining',
      seconds: 7200,
    })
    expect(
      slaView({ name: 'a', title: 'A', status: 'running', remainingSeconds: 1800, targetSeconds: 14400 }),
    ).toMatchObject({
      tone: 'warning',
    })
  })
  it('计时中但剩余为负：已超时（扫描尚未处理）', () => {
    expect(
      slaView({ name: 'a', title: 'A', status: 'running', remainingSeconds: -60, targetSeconds: 3600 }),
    ).toMatchObject({
      tone: 'error',
      line: 'overdue',
      seconds: 60,
    })
  })
  it('超时、暂停、完成', () => {
    expect(slaView({ name: 'a', title: 'A', status: 'breached', remainingSeconds: -3600 })).toMatchObject({
      tone: 'error',
      line: 'overdue',
    })
    expect(slaView({ name: 'a', title: 'A', status: 'breached', stoppedAt: '2026-12-14T06:00:00Z' })).toMatchObject({
      tone: 'error',
      line: 'breachedAt',
    })
    expect(slaView({ name: 'a', title: 'A', status: 'paused', remainingSeconds: 600 })).toMatchObject({
      tone: 'default',
      line: 'remaining',
    })
    expect(slaView({ name: 'a', title: 'A', status: 'met', stoppedAt: '2026-12-14T06:00:00Z' })).toMatchObject({
      tone: 'success',
      line: 'finishedAt',
    })
    expect(slaView({ name: 'a', title: 'A', status: 'pending' })).toMatchObject({ tone: 'default', line: 'none' })
  })
})
