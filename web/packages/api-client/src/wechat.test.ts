import { describe, expect, it } from 'vitest'
import type { createApiClient } from './client.ts'
import {
  bindWechat,
  getWechat,
  getWechatAdmin,
  setWechatAdmin,
  unbindWechat,
  updateWechat,
  WECHAT_KEY,
  wechatPhase,
} from './wechat.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('微信 ClawBot（ADR-306）', () => {
  it('员工侧能力与参数', async () => {
    const pending = {
      available: true,
      binding: { status: 'pending', qrUrl: 'https://q', qrState: 'wait', notify: true },
    }
    const { client, calls } = fakeClient({
      'platform.assistant.wechat.get': () => ({ available: true }),
      'platform.assistant.wechat.bind': () => pending,
      'platform.assistant.wechat.update': (a) => ({
        available: true,
        binding: { status: 'active', notify: a?.notify },
      }),
      'platform.assistant.wechat.unbind': () => ({ available: true }),
    })
    expect((await getWechat(client)).available).toBe(true)
    expect((await bindWechat(client, { idempotencyKey: 'k1' })).binding?.qrUrl).toBe('https://q')
    expect((await updateWechat(client, { notify: false })).binding?.notify).toBe(false)
    await unbindWechat(client)
    expect(calls.map((c) => c.cap)).toEqual([
      'platform.assistant.wechat.get',
      'platform.assistant.wechat.bind',
      'platform.assistant.wechat.update',
      'platform.assistant.wechat.unbind',
    ])
    expect(calls[1]?.opts).toEqual({ idempotencyKey: 'k1' })
    expect(calls[2]?.args).toEqual({ notify: false })
    expect(WECHAT_KEY).toEqual(['assistant', 'wechat'])
  })

  it('管理员能力', async () => {
    const view = {
      enabled: false,
      baseUrl: '',
      defaultBaseUrl: 'https://ilinkai.weixin.qq.com',
      counts: { active: 3, pending: 1, problem: 0 },
    }
    const { client, calls } = fakeClient({
      'platform.assistant.wechat.admin.get': () => view,
      'platform.assistant.wechat.admin.set': (a) => ({ ...view, ...a }),
    })
    expect((await getWechatAdmin(client)).counts.active).toBe(3)
    expect((await setWechatAdmin(client, { enabled: true })).enabled).toBe(true)
    expect(calls[1]?.args).toEqual({ enabled: true })
  })

  it('界面阶段：不可用 / 未绑定 / 扫码中 / 已扫码 / 已绑定 / 失效', () => {
    expect(wechatPhase({ available: false })).toBe('unavailable')
    expect(wechatPhase({ available: true })).toBe('unbound')
    expect(wechatPhase({ available: true, binding: { status: 'none', notify: true, problem: 'qr_expired' } })).toBe(
      'unbound',
    )
    expect(wechatPhase({ available: true, binding: { status: 'pending', notify: true, qrState: 'wait' } })).toBe(
      'scanning',
    )
    expect(wechatPhase({ available: true, binding: { status: 'pending', notify: true, qrState: 'scaned' } })).toBe(
      'scanned',
    )
    expect(wechatPhase({ available: true, binding: { status: 'active', notify: true } })).toBe('bound')
    expect(
      wechatPhase({ available: true, binding: { status: 'expired', notify: true, problem: 'session_expired' } }),
    ).toBe('expired')
    // 管理员关闭后，已绑定的人仍看到绑定（可解除），但标为不可用
    expect(wechatPhase({ available: false, binding: { status: 'active', notify: true } })).toBe('unavailable')
  })
})
