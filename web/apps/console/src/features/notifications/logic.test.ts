import { describe, expect, it } from 'vitest'
import { listArgs, markAllArgs, NOTIFY_KINDS, notifyKind } from './logic.ts'

describe('通知中心筛选（ADR-093）', () => {
  it('页签顺序：全部、审批、提及、自动化、系统、时限', () => {
    expect(NOTIFY_KINDS).toEqual([
      'all',
      'agent_waiting',
      'approval',
      'mention',
      'agent_task',
      'automation',
      'system',
      'sla',
    ])
  })
  it('地址参数 → 类型，非法值为全部', () => {
    expect(notifyKind('sla')).toBe('sla')
    expect(notifyKind('x')).toBe('all')
    expect(notifyKind(null)).toBe('all')
  })
  it('列表参数：只看未读与类型', () => {
    expect(listArgs('all', false)).toEqual({ limit: 20 })
    expect(listArgs('approval', true, 'c1')).toEqual({ limit: 20, kind: 'approval', unread: true, cursor: 'c1' })
  })
  it('全部已读只作用于当前类型', () => {
    expect(markAllArgs('all')).toEqual({})
    expect(markAllArgs('mention')).toEqual({ kind: 'mention' })
  })
})
