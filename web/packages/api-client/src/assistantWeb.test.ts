import { describe, expect, it } from 'vitest'
import {
  getAssistantWebSettings,
  setAssistantWebSettings,
  testAssistantWebSearch,
  WEB_SEARCH_PROVIDERS,
  webSearchIsModel,
  webSearchNeedsKey,
  webSearchProviderNeedsEndpoint,
} from './assistantWeb.ts'
import type { createApiClient } from './client.ts'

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

const view = {
  search: {
    enabled: true,
    provider: 'searxng',
    endpoint: 'http://s',
    count: 5,
    timeoutSec: 10,
    apiKeySet: false,
    ready: true,
  },
  fetch: { enabled: true, timeoutSec: 20, maxBytes: 5242880 },
  providers: ['searxng', 'bing', 'brave', 'tavily', 'bocha', 'custom'],
  defaultEndpoints: { bing: 'https://api.bing.microsoft.com/v7.0/search' },
}

describe('助理联网设置（ADR-271）', () => {
  it('get / set / test 的能力与参数；密钥只在 apiKey 中传、不回显', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.web.get': () => view,
      'platform.assistant.web.set': () => ({ ...view, search: { ...view.search, apiKeySet: true } }),
      'platform.assistant.web.test': () => ({ ok: true, results: [{ title: 't', url: 'https://x' }], tookMs: 12 }),
    })
    const got = await getAssistantWebSettings(client)
    expect(got.search.provider).toBe('searxng')
    const saved = await setAssistantWebSettings(
      client,
      { search: { enabled: true, provider: 'bing' }, apiKey: 'sk-1' },
      { idempotencyKey: 'k1' },
    )
    expect(saved.search.apiKeySet).toBe(true)
    expect(calls[1]).toMatchObject({
      cap: 'platform.assistant.web.set',
      args: { search: { enabled: true, provider: 'bing' }, apiKey: 'sk-1' },
      opts: { idempotencyKey: 'k1' },
    })
    const r = await testAssistantWebSearch(client, {
      query: '差旅',
      search: { provider: 'searxng', endpoint: 'http://s' },
    })
    expect(r.results).toHaveLength(1)
    expect(calls[2]?.args).toEqual({ query: '差旅', search: { provider: 'searxng', endpoint: 'http://s' } })
  })

  it('哪些服务需要 Key / 地址', () => {
    expect(webSearchNeedsKey('bing')).toBe(true)
    expect(webSearchNeedsKey('searxng')).toBe(false)
    expect(webSearchNeedsKey('custom')).toBe(false)
    expect(webSearchProviderNeedsEndpoint('searxng')).toBe(true)
    expect(webSearchProviderNeedsEndpoint('tavily')).toBe(false)
  })

  it('模型自带搜索（ADR-477）：不需要 Key 与地址', () => {
    expect(WEB_SEARCH_PROVIDERS).toContain('model')
    expect(webSearchIsModel('model')).toBe(true)
    expect(webSearchIsModel('bing')).toBe(false)
    expect(webSearchNeedsKey('model')).toBe(false)
    expect(webSearchProviderNeedsEndpoint('model')).toBe(false)
  })
})
