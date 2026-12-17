import { describe, expect, it } from 'vitest'
import { CHANNEL_GUIDES, connectionView, isLongConnectionKind, pollInterval } from './logic.ts'

describe('机器人渠道连接状态（第 23.6.3.1 节）', () => {
  it('只处理钉钉 / 飞书 / 企业微信', () => {
    expect(isLongConnectionKind('wecom')).toBe(true)
    expect(isLongConnectionKind('feishu')).toBe(true)
    expect(isLongConnectionKind('dingtalk')).toBe(true)
    expect(isLongConnectionKind('web')).toBe(false)
    expect(isLongConnectionKind('mp')).toBe(false)
  })

  it('状态映射：已连接 / 连接中 / 出错 / 未启用；启用了但没有实例在连接时提示', () => {
    expect(connectionView(undefined)).toEqual({ state: 'off', tone: 'neutral' })
    expect(connectionView({ enabled: false, status: 'off', running: false, lastError: '' })).toEqual({
      state: 'off',
      tone: 'neutral',
    })
    expect(connectionView({ enabled: true, status: 'connected', running: true, lastError: '' })).toEqual({
      state: 'connected',
      tone: 'success',
    })
    expect(connectionView({ enabled: true, status: 'pending', running: true, lastError: '' })).toEqual({
      state: 'pending',
      tone: 'processing',
    })
    expect(connectionView({ enabled: true, status: 'error', running: true, lastError: 'x' })).toEqual({
      state: 'error',
      tone: 'error',
    })
    expect(connectionView({ enabled: true, status: 'connected', running: false, lastError: '' })).toEqual({
      state: 'noWorker',
      tone: 'warning',
    })
    expect(connectionView({ enabled: true, status: 'pending', running: false, lastError: '' })).toEqual({
      state: 'noWorker',
      tone: 'warning',
    })
    expect(connectionView({ enabled: true, status: 'error', running: false, lastError: '凭据不对' })).toEqual({
      state: 'error',
      tone: 'error',
    })
  })

  it('连接中时更频繁地刷新，其余慢一些，未启用不刷新', () => {
    expect(pollInterval('pending')).toBe(3000)
    expect(pollInterval('noWorker')).toBe(3000)
    expect(pollInterval('connected')).toBe(30000)
    expect(pollInterval('error')).toBe(15000)
    expect(pollInterval('off')).toBe(false)
  })

  it('三家都有后台步骤与权限点', () => {
    for (const kind of ['wecom', 'feishu', 'dingtalk'] as const) {
      const g = CHANNEL_GUIDES[kind]
      expect(g.steps.length).toBeGreaterThanOrEqual(3)
      expect(g.needs.length).toBeGreaterThanOrEqual(2)
    }
    expect(CHANNEL_GUIDES.feishu.needs).toContain('im:message.p2p_msg:readonly')
  })
})
