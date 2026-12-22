import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  ACTIVITY_QUERY_KEY,
  ACTIVITY_RESULT_INLINE_MAX,
  activityActionKey,
  activityOutcomeKey,
  activityOutcomeTone,
  activityResultFolded,
  activityResultPreview,
  activityResultText,
  activitySite,
  BROWSER_ACTIVE_WINDOW_MS,
  BROWSER_POLL_MS,
  type BrowserActivityItem,
  type BrowserConfirmation,
  browserStatus,
  CONFIRMATIONS_QUERY_KEY,
  confirmationsQuery,
  decideConfirmation,
  fetchBrowserActivity,
  isPendingExpired,
  looksSensitiveResultText,
  pendingKind,
  pendingRemainingSeconds,
  remainingParts,
  sortPending,
  stopAllSessions,
} from './browserActivity.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fake(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  } as unknown as ApiClient
  return { client, calls }
}

const NOW = Date.parse('2026-12-15T00:00:00Z')
const iso = (offsetSec: number) => new Date(NOW + offsetSec * 1000).toISOString()

const pending = (id: string, expiresInSec: number, createdAtSec = 0): BrowserConfirmation => ({
  id,
  kind: 'domain_grant',
  sessionId: 'sess-1',
  origin: 'https://example.com',
  url: 'https://example.com/page',
  script: 'return document.title',
  scriptSha256: 'sha',
  createdAt: iso(createdAtSec),
  expiresAt: iso(expiresInSec),
})

const activity = (over: Partial<BrowserActivityItem> = {}): BrowserActivityItem => ({
  at: '2026-12-15T00:00:00Z',
  action: 'evaluate',
  url: 'https://example.com/list',
  origin: 'https://example.com',
  result: { ok: true },
  scriptSummary: 'return document.title',
  outcome: 'ok',
  durationMs: 42,
  ...over,
})

describe('待确认请求：倒计时、过期与排序', () => {
  it('remainingSeconds：向上取整到秒；已过期或非法时间为 0', () => {
    expect(pendingRemainingSeconds(iso(30), NOW)).toBe(30)
    expect(pendingRemainingSeconds(iso(30.2), NOW)).toBe(31)
    expect(pendingRemainingSeconds(iso(-1), NOW)).toBe(0)
    expect(pendingRemainingSeconds('not-a-date', NOW)).toBe(0)
    expect(remainingParts(75)).toEqual({ minutes: 1, seconds: 15 })
    expect(remainingParts(30)).toEqual({ minutes: 0, seconds: 30 })
    expect(remainingParts(0)).toEqual({ minutes: 0, seconds: 0 })
  })

  it('isPendingExpired：到期即过期（含非法时间）', () => {
    expect(isPendingExpired(pending('a', 0), NOW)).toBe(true)
    expect(isPendingExpired(pending('a', -5), NOW)).toBe(true)
    expect(isPendingExpired(pending('a', 1), NOW)).toBe(false)
    expect(isPendingExpired({ expiresAt: 'bad' }, NOW)).toBe(true)
  })

  it('sortPending：过滤已过期，按到期时间升序（先到期先处理），到期相同按创建时间升序', () => {
    const items = [
      pending('late', 30),
      pending('expired', -5),
      pending('mid', 20),
      pending('soon-b', 10, 5),
      pending('soon-a', 10, 1),
    ]
    expect(sortPending(items, NOW).map((p) => p.id)).toEqual(['soon-a', 'soon-b', 'mid', 'late'])
    expect(sortPending([], NOW)).toEqual([])
  })

  it('pendingKind：未知种类归为 other（不直接展示原始枚举值）', () => {
    expect(pendingKind('domain_grant')).toBe('domain_grant')
    expect(pendingKind('network_request')).toBe('network_request')
    expect(pendingKind('unknown_kind')).toBe('other')
    expect(BROWSER_POLL_MS).toBe(2000)
  })
})

describe('活动时间线：业务化动作 / 结果 / 站点', () => {
  it('action 与 outcome 映射；未知值归 other / unknown', () => {
    expect(activityActionKey('evaluate')).toBe('evaluate')
    expect(activityActionKey('confirm')).toBe('confirm')
    expect(activityActionKey('grant')).toBe('grant')
    expect(activityActionKey('nope')).toBe('other')
    // 结构化页面动作与员工中途停止（ADR-471、ADR-499）
    expect(activityActionKey('page_read')).toBe('page_read')
    expect(activityActionKey('page_click')).toBe('page_click')
    expect(activityActionKey('page_close')).toBe('page_close')
    expect(activityActionKey('user_stop')).toBe('user_stop')
    expect(activityActionKey('page_nope')).toBe('other')
    expect(activityOutcomeKey('ok')).toBe('ok')
    expect(activityOutcomeKey('denied')).toBe('denied')
    expect(activityOutcomeKey('error')).toBe('error')
    expect(activityOutcomeKey('weird')).toBe('unknown')
    expect(activityOutcomeKey(undefined)).toBe('unknown')
  })

  it('outcome 色调：成功 / 已拒绝（警告）/ 出错 / 未知中性', () => {
    expect(activityOutcomeTone('ok')).toBe('success')
    expect(activityOutcomeTone('denied')).toBe('warning')
    expect(activityOutcomeTone('error')).toBe('error')
    expect(activityOutcomeTone('weird')).toBe('neutral')
    expect(activityOutcomeTone(undefined)).toBe('neutral')
  })

  it('activitySite：优先 origin；否则取 URL 主机；无法解析时回退原字符串', () => {
    expect(activitySite({ origin: 'https://example.com', url: 'https://example.com/a' })).toBe('https://example.com')
    expect(activitySite({ url: 'https://example.com/a/b' })).toBe('example.com')
    expect(activitySite({ url: 'http://localhost:3000/x' })).toBe('localhost:3000')
    expect(activitySite({ url: 'not a url' })).toBe('not a url')
  })

  it('browserStatus：有待确认 → confirm；最近 5 分钟内有活动 → active；否则 idle', () => {
    expect(browserStatus(2, undefined, NOW)).toBe('confirm')
    expect(browserStatus(0, iso(-30), NOW)).toBe('active')
    expect(browserStatus(0, iso(-BROWSER_ACTIVE_WINDOW_MS / 1000 + 5), NOW)).toBe('active')
    expect(browserStatus(0, iso(-BROWSER_ACTIVE_WINDOW_MS / 1000 - 1), NOW)).toBe('idle')
    expect(browserStatus(0, undefined, NOW)).toBe('idle')
    expect(browserStatus(0, 'bad', NOW)).toBe('idle')
  })
})

describe('浏览器能力调用参数（confirmation.list / decide / activity / session.stop）', () => {
  it('confirmationsQuery：调用 platform.browser.confirmation.list 返回 items', async () => {
    const { client, calls } = fake({ 'platform.browser.confirmation.list': () => ({ items: [pending('a', 20)] }) })
    const q = confirmationsQuery(client)
    expect(q.queryKey).toEqual(CONFIRMATIONS_QUERY_KEY)
    const out = await q.queryFn({})
    expect(out.items).toHaveLength(1)
    expect(calls[0]?.cap).toBe('platform.browser.confirmation.list')
    expect(calls[0]?.args).toEqual({})
  })

  it('decideConfirmation：{id, allow} + 幂等键（允许 / 拒绝分别传布尔）', async () => {
    const { client, calls } = fake({
      'platform.browser.confirmation.decide': (args) => ({ id: args?.id, status: args?.allow ? 'allowed' : 'denied' }),
    })
    expect(await decideConfirmation(client, 'c1', true, { idempotencyKey: 'k1' })).toEqual({
      id: 'c1',
      status: 'allowed',
    })
    expect(await decideConfirmation(client, 'c2', false, { idempotencyKey: 'k2' })).toEqual({
      id: 'c2',
      status: 'denied',
    })
    expect(calls).toEqual([
      {
        cap: 'platform.browser.confirmation.decide',
        args: { id: 'c1', allow: true },
        opts: { idempotencyKey: 'k1' },
      },
      {
        cap: 'platform.browser.confirmation.decide',
        args: { id: 'c2', allow: false },
        opts: { idempotencyKey: 'k2' },
      },
    ])
  })

  it('fetchBrowserActivity：limit + 可选 cursor + signal', async () => {
    const { client, calls } = fake({
      'platform.browser.activity': () => ({ items: [activity()], nextCursor: '123:9' }),
    })
    const ac = new AbortController()
    const page1 = await fetchBrowserActivity(client, { limit: 20, signal: ac.signal })
    expect(page1.items).toHaveLength(1)
    await fetchBrowserActivity(client, { limit: 20, cursor: '123:9' })
    expect(calls).toEqual([
      { cap: 'platform.browser.activity', args: { limit: 20 }, opts: { signal: ac.signal } },
      { cap: 'platform.browser.activity', args: { limit: 20, cursor: '123:9' }, opts: {} },
    ])
    expect(ACTIVITY_QUERY_KEY).toEqual(['platform.browser.activity'])
  })

  it('stopAllSessions：省略 sessionId（断开本人全部连接）+ 幂等键', async () => {
    const { client, calls } = fake({ 'platform.browser.session.stop': () => ({ stopped: 2 }) })
    expect(await stopAllSessions(client, { idempotencyKey: 'k3' })).toEqual({ stopped: 2 })
    expect(calls).toEqual([{ cap: 'platform.browser.session.stop', args: {}, opts: { idempotencyKey: 'k3' } }])
  })

  describe('活动结果 result 的安全纯文本展示', () => {
    it('activityResultText：字符串/数字/布尔/对象/数组；空值不展示；HTML 保持原文字符串（由渲染层转义）', () => {
      expect(activityResultText('页面标题：合同管理')).toBe('页面标题：合同管理')
      expect(activityResultText('  padded  ')).toBe('padded')
      expect(activityResultText('<img src=x onerror=alert(1)>')).toBe('<img src=x onerror=alert(1)>')
      expect(activityResultText(0)).toBe('0')
      expect(activityResultText(false)).toBe('false')
      expect(activityResultText({ ok: true, count: 2 })).toBe('{"ok":true,"count":2}')
      expect(activityResultText([1, 'a'])).toBe('[1,"a"]')
      // 空/无信息不展示
      for (const empty of [undefined, null, '', '   ', {}, [], [null, undefined], { a: undefined }]) {
        expect(activityResultText(empty)).toBeUndefined()
      }
      // 非有限数字 / 无法序列化
      expect(activityResultText(Number.NaN)).toBeUndefined()
      expect(activityResultText(Number.POSITIVE_INFINITY)).toBeUndefined()
    })

    it('敏感结果隐藏：JWT/Bearer/密码或 token 赋值整段隐藏；对象敏感键剔除；嵌套/数组同样处理；剔除后为空则隐藏', () => {
      const jwt = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1MSJ9.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c'
      expect(looksSensitiveResultText(jwt)).toBe(true)
      expect(looksSensitiveResultText('Bearer abc.def.ghi')).toBe(true)
      expect(looksSensitiveResultText('password=hunter2')).toBe(true)
      expect(looksSensitiveResultText('token: abc')).toBe(true)
      expect(looksSensitiveResultText('正常结果 text')).toBe(false)
      for (const s of [jwt, 'Bearer abc.def.ghi', 'password=hunter2', 'token: abc']) {
        expect(activityResultText(s)).toBeUndefined()
      }
      expect(activityResultText({ token: 'x' })).toBeUndefined()
      expect(activityResultText({ cookie: 'sid=1' })).toBeUndefined()
      expect(activityResultText({ ok: true, token: 'x', cookie: 'sid=1', nested: { password: 'p', name: 'n' } })).toBe(
        '{"ok":true,"nested":{"name":"n"}}',
      )
      expect(activityResultText([{ apiKey: 'k' }, { safe: 1 }, 'bearer abc'])).toBe('[{"safe":1}]')
      // 循环引用与过深结构有保护（不抛错）
      const cyclic: Record<string, unknown> = { ok: true }
      cyclic.self = cyclic
      expect(activityResultText(cyclic)).toBe('{"ok":true,"self":"[…]"}')
      let deep: unknown = 'leaf'
      for (let i = 0; i < 10; i++) deep = { next: deep }
      expect(activityResultText(deep)).toContain('[…]')
    })

    it('activityResultFolded / activityResultPreview：>160 字符或含换行折叠；预览折叠空白并截断到 80 字符 + …', () => {
      expect(ACTIVITY_RESULT_INLINE_MAX).toBe(160)
      expect(activityResultFolded('A'.repeat(160))).toBe(false)
      expect(activityResultFolded('A'.repeat(161))).toBe(true)
      expect(activityResultFolded('line1\nline2')).toBe(true)
      expect(activityResultFolded('line1 line2')).toBe(false)
      expect(activityResultPreview('  多行\n  文本  ')).toBe('多行 文本')
      const longPreview = activityResultPreview('B'.repeat(200))
      expect(longPreview).toBe(`${'B'.repeat(80)}…`)
      expect([...longPreview].length).toBe(81)
    })
  })
})
