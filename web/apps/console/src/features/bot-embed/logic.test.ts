import { describe, expect, it } from 'vitest'
import { mpStatusView } from './logic.ts'

describe('服务号状态（第 23.6.3.2 节，ADR-411）', () => {
  it('没启用：未启用', () => {
    expect(mpStatusView('', undefined)).toEqual({ state: 'off', tone: 'neutral' })
    expect(mpStatusView('内网地址', { enabled: false, status: 'off', lastError: '' })).toEqual({
      state: 'off',
      tone: 'neutral',
    })
  })
  it('看得出微信访问不到：未连通（优先于其他状态）', () => {
    expect(mpStatusView('平台地址是内网地址', { enabled: true, status: 'pending', lastError: '' })).toEqual({
      state: 'unreachable',
      tone: 'warning',
    })
    expect(mpStatusView('内网', { enabled: true, status: 'connected', lastError: '' }).state).toBe('unreachable')
  })
  it('等待微信验证、已连通、出错', () => {
    expect(mpStatusView('', { enabled: true, status: 'pending', lastError: '' })).toEqual({
      state: 'waiting',
      tone: 'processing',
    })
    expect(mpStatusView('', { enabled: true, status: 'connected', lastError: '' })).toEqual({
      state: 'connected',
      tone: 'success',
    })
    expect(mpStatusView('', { enabled: true, status: 'error', lastError: '令牌不一致' })).toEqual({
      state: 'error',
      tone: 'error',
    })
  })
})
