import { describe, expect, it } from 'vitest'
import { wechatStatus } from './wechat.ts'

// 侧栏与手机版 "我的" 里的微信状态（ADR-351 第 6 条，第 21.12.5 节）：未开启 / 未绑定 / 绑定中 / 已绑定 / 需重新绑定
describe('wechatStatus', () => {
  it('管理员未开启 → off', () => {
    expect(wechatStatus({ available: false })).toBe('off')
    // 开关被关掉时即使留有旧绑定也视为未开启
    expect(wechatStatus({ available: false, binding: { status: 'active', notify: true } })).toBe('off')
  })
  it('可绑定未绑定 → unbound', () => {
    expect(wechatStatus({ available: true })).toBe('unbound')
    expect(wechatStatus({ available: true, binding: { status: 'none', notify: true } })).toBe('unbound')
  })
  it('扫码中（含已扫码待确认）→ binding', () => {
    expect(wechatStatus({ available: true, binding: { status: 'pending', notify: true, qrState: 'wait' } })).toBe(
      'binding',
    )
    expect(wechatStatus({ available: true, binding: { status: 'pending', notify: true, qrState: 'scaned' } })).toBe(
      'binding',
    )
  })
  it('已绑定 → bound；失效 → expired', () => {
    expect(wechatStatus({ available: true, binding: { status: 'active', notify: true } })).toBe('bound')
    expect(wechatStatus({ available: true, binding: { status: 'expired', notify: true } })).toBe('expired')
  })
})
