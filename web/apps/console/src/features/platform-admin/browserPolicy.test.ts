import { type ApiClient, ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  type BrowserPolicy,
  blocklistSaveInput,
  browserPolicyQuery,
  formatBlocklistText,
  isSavedPushFailure,
  POLICY_QUERY_KEY,
  parseBlocklistText,
  policyMatchesPayload,
  restoreDefaultInput,
  restorePolicy,
  saveBrowserPolicy,
} from './browserPolicy.ts'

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

const policy = (over: Partial<BrowserPolicy> = {}): BrowserPolicy => ({
  siteBlocklist: ['*.gov.cn', '*.icbc.com.cn'],
  hardForbidden: ['chrome://', 'file://'],
  isDefault: true,
  defaultSiteBlocklist: ['*.gov.cn', '*.icbc.com.cn'],
  ...over,
})

const unavailable = (details?: Record<string, unknown>) =>
  new ApiError(503, {
    code: 'unavailable',
    message: '站点黑名单已保存，但推送到浏览器会话失败：连接已断开',
    retryable: true,
    ...(details ? { details } : {}),
  })

describe('站点黑名单解析与校验（与后端 NormalizeBrowserSiteBlocklist 对齐）', () => {
  it('多行输入：去空行、去重、归一化大小写与尾点；通配后缀与普通主机名都合法', () => {
    expect(parseBlocklistText('*.gov.cn\n\n  *.ICBC.com.cn.  \n*.gov.cn\nexample.com.\n*.bank\nlocalhost\n')).toEqual({
      entries: ['*.gov.cn', '*.icbc.com.cn', 'example.com', '*.bank', 'localhost'],
      problems: [],
      tooMany: false,
    })
    expect(parseBlocklistText('')).toEqual({ entries: [], problems: [], tooMany: false })
    expect(parseBlocklistText('\n  \n')).toEqual({ entries: [], problems: [], tooMany: false })
  })

  it('非法条目按行号报告：scheme / 路径 / 端口 / 空白 / 通配符位置 / 标签连字符 / 过长标签', () => {
    const long = `${'a'.repeat(64)}.com`
    const text = [
      'good.com',
      'bad host',
      'https://example.com',
      'example.com/path',
      '*.gov.cn:443',
      '*.*.com',
      '-bad.com',
      'bad-.com',
      'a..b',
      long,
      '*.ok.com',
    ].join('\n')
    const r = parseBlocklistText(text)
    expect(r.entries).toEqual(['good.com', '*.ok.com'])
    expect(r.problems).toEqual([
      { line: 2, raw: 'bad host', reason: 'invalid' },
      { line: 3, raw: 'https://example.com', reason: 'invalid' },
      { line: 4, raw: 'example.com/path', reason: 'invalid' },
      { line: 5, raw: '*.gov.cn:443', reason: 'invalid' },
      { line: 6, raw: '*.*.com', reason: 'invalid' },
      { line: 7, raw: '-bad.com', reason: 'invalid' },
      { line: 8, raw: 'bad-.com', reason: 'invalid' },
      { line: 9, raw: 'a..b', reason: 'invalid' },
      { line: 10, raw: long, reason: 'invalid' },
    ])
  })

  it('最多 1000 条（去重后计数）；留空是合法的空名单', () => {
    const ok = Array.from({ length: 1000 }, (_, i) => `h${i}.com`).join('\n')
    const r1 = parseBlocklistText(ok)
    expect(r1.problems).toEqual([])
    expect(r1.tooMany).toBe(false)
    expect(r1.entries).toHaveLength(1000)
    const over = Array.from({ length: 1001 }, (_, i) => `h${i}.com`).join('\n')
    const r2 = parseBlocklistText(over)
    expect(r2.problems).toEqual([])
    expect(r2.tooMany).toBe(true)
    // 重复条目去重后不超过上限
    const dup = [...Array.from({ length: 1000 }, (_, i) => `h${i}.com`), 'h0.com'].join('\n')
    expect(parseBlocklistText(dup).tooMany).toBe(false)
  })

  it('formatBlocklistText：保存后的名单回填为每行一条', () => {
    expect(formatBlocklistText(['*.gov.cn', '*.icbc.com.cn'])).toBe('*.gov.cn\n*.icbc.com.cn')
    expect(formatBlocklistText([])).toBe('')
  })
})

describe('保存参数与保存后核对', () => {
  it('保存替换名单 / 恢复默认 / 核对是否已落库', () => {
    expect(blocklistSaveInput(['*.gov.cn'])).toEqual({ siteBlocklist: ['*.gov.cn'] })
    expect(blocklistSaveInput([])).toEqual({ siteBlocklist: [] })
    expect(restoreDefaultInput()).toEqual({ restoreDefault: true })
    expect(policyMatchesPayload({ siteBlocklist: ['*.gov.cn', '*.icbc.com.cn'] }, policy())).toBe(true)
    expect(policyMatchesPayload({ siteBlocklist: ['*.gov.cn'] }, policy())).toBe(false)
    expect(policyMatchesPayload({ restoreDefault: true }, policy())).toBe(true)
    expect(
      policyMatchesPayload({ restoreDefault: true }, policy({ siteBlocklist: ['*.gov.cn'], isDefault: false })),
    ).toBe(false)
  })

  it('isSavedPushFailure：unavailable 且 details.saved 或读回名单一致才算「已保存但推送失败」', () => {
    expect(isSavedPushFailure(unavailable({ saved: true }), { siteBlocklist: ['x.com'] }, null)).toBe(true)
    expect(isSavedPushFailure(unavailable(), { siteBlocklist: ['x.com'] }, policy({ siteBlocklist: ['x.com'] }))).toBe(
      true,
    )
    expect(isSavedPushFailure(unavailable(), { siteBlocklist: ['x.com'] }, policy())).toBe(false)
    expect(
      isSavedPushFailure(
        new ApiError(403, { code: 'forbidden', message: 'x', retryable: false }),
        { restoreDefault: true },
        policy(),
      ),
    ).toBe(false)
    expect(isSavedPushFailure(new Error('network'), { restoreDefault: true }, policy())).toBe(false)
  })
})

describe('capacities：policy.get / policy.set 调用参数', () => {
  it('browserPolicyQuery：读取站点黑名单', async () => {
    const { client, calls } = fake({ 'platform.browser.policy.get': () => policy() })
    const q = browserPolicyQuery(client)
    expect(q.queryKey).toEqual(POLICY_QUERY_KEY)
    const out = await q.queryFn({})
    expect(out.hardForbidden).toEqual(['chrome://', 'file://'])
    expect(calls[0]?.cap).toBe('platform.browser.policy.get')
    expect(calls[0]?.args).toEqual({})
  })

  it('saveBrowserPolicy / restorePolicy：走 policy.set，带幂等键', async () => {
    const { client, calls } = fake({ 'platform.browser.policy.set': () => policy({ isDefault: false }) })
    await saveBrowserPolicy(client, { siteBlocklist: ['*.gov.cn'] }, { idempotencyKey: 'k1' })
    await restorePolicy(client, { idempotencyKey: 'k2' })
    expect(calls).toEqual([
      {
        cap: 'platform.browser.policy.set',
        args: { siteBlocklist: ['*.gov.cn'] },
        opts: { idempotencyKey: 'k1' },
      },
      { cap: 'platform.browser.policy.set', args: { restoreDefault: true }, opts: { idempotencyKey: 'k2' } },
    ])
  })
})
