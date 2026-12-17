import { describe, expect, it, vi } from 'vitest'
import {
  browserLabel,
  deviceIsNew,
  deviceListQuery,
  pairHashFragment,
  pairRemainingSeconds,
  revokeDevice,
  startPairing,
  stripPairHash,
} from './browserDevices.ts'

describe('浏览器连接（ADR-191）', () => {
  it('配对片段写入地址栏供插件识别，用完清除', () => {
    expect(pairHashFragment('ABCD-EFGH', 'wss://paas.example.com/browser/bridge')).toBe(
      '#zk-pair=ABCD-EFGH&zk-bridge=wss%3A%2F%2Fpaas.example.com%2Fbrowser%2Fbridge',
    )
    expect(stripPairHash('/me/browser#zk-pair=ABCD-EFGH&zk-bridge=x')).toBe('/me/browser')
    expect(stripPairHash('/me/browser#other')).toBe('/me/browser#other')
  })

  it('剩余时间与浏览器名称', () => {
    const now = Date.parse('2026-12-15T00:00:00Z')
    expect(pairRemainingSeconds('2026-12-15T00:10:00Z', now)).toBe(600)
    expect(pairRemainingSeconds('2026-12-14T23:00:00Z', now)).toBe(0)
    expect(browserLabel('edge')).toBe('Edge')
    expect(browserLabel('chrome')).toBe('Chrome')
  })

  it('配对开始后出现的在线设备视为本次连接成功', () => {
    const since = Date.parse('2026-12-15T00:00:00Z')
    expect(
      deviceIsNew({ id: 'd', name: 'x', browser: 'chrome', online: true, createdAt: '2026-12-15T00:00:05Z' }, since),
    ).toBe(true)
    expect(
      deviceIsNew({ id: 'd', name: 'x', browser: 'chrome', online: true, createdAt: '2026-12-14T00:00:05Z' }, since),
    ).toBe(false)
    expect(
      deviceIsNew({ id: 'd', name: 'x', browser: 'chrome', online: false, createdAt: '2026-12-15T00:00:05Z' }, since),
    ).toBe(false)
  })

  it('能力调用参数', async () => {
    const call = vi.fn().mockResolvedValue({})
    await startPairing({ call }, { idempotencyKey: 'k1' })
    expect(call).toHaveBeenCalledWith('platform.browser.pair.start', {}, { idempotencyKey: 'k1' })
    await revokeDevice({ call }, 'dev-1', { idempotencyKey: 'k2' })
    expect(call).toHaveBeenCalledWith('platform.browser.device.revoke', { deviceId: 'dev-1' }, { idempotencyKey: 'k2' })
    await deviceListQuery({ call }).queryFn()
    expect(call).toHaveBeenCalledWith('platform.browser.device.list', {}, { signal: undefined })
  })
})
