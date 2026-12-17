// 助理联网工具（第 21.8.6 节，ADR-271～274）的模拟：管理员的 platform.assistant.web.get / set / test，
// 以及对话剧本（消息含 "差旅住宿标准"）：web_search → web_fetch → 回答，工具结果带 web 来源信息。
import type { Args, MockBackend } from './backend.ts'

export interface WebToolsMock {
  search: {
    enabled: boolean
    provider: string
    endpoint: string
    count: number
    language: string
    region: string
    timeoutSec: number
    custom?: Record<string, unknown>
  }
  apiKey: string
  fetch: { enabled: boolean; timeoutSec: number; maxBytes: number }
}

const NEEDS_KEY = new Set(['bing', 'brave', 'tavily', 'bocha'])

export function installWebTools(b: MockBackend): WebToolsMock {
  const m: WebToolsMock = {
    search: { enabled: false, provider: '', endpoint: '', count: 5, language: '', region: '', timeoutSec: 10 },
    apiKey: '',
    fetch: { enabled: true, timeoutSec: 20, maxBytes: 5 * 1024 * 1024 },
  }
  const view = () => {
    const s = m.search
    const ready =
      s.enabled &&
      !!s.provider &&
      (s.provider !== 'searxng' || !!s.endpoint) &&
      (!NEEDS_KEY.has(s.provider) || !!m.apiKey)
    return {
      search: { ...s, apiKeySet: !!m.apiKey, ready },
      fetch: { ...m.fetch },
      providers: ['searxng', 'bing', 'brave', 'tavily', 'bocha', 'custom'],
      defaultEndpoints: {
        bing: 'https://api.bing.microsoft.com/v7.0/search',
        brave: 'https://api.search.brave.com/res/v1/web/search',
        tavily: 'https://api.tavily.com/search',
        bocha: 'https://api.bochaai.com/v1/web-search',
      },
    }
  }
  const admin = { allowed: (u: { role: string }) => u.role === 'admin' }
  b.on('platform.assistant.web.get', { ...admin, handler: () => view() })
  b.on('platform.assistant.web.set', {
    ...admin,
    handler: (a: Args) => {
      if (a.search) m.search = { ...m.search, ...(a.search as WebToolsMock['search']) }
      if (a.fetch) m.fetch = { ...m.fetch, ...(a.fetch as WebToolsMock['fetch']) }
      if (typeof a.apiKey === 'string') m.apiKey = a.apiKey
      if (a.clearApiKey === true) m.apiKey = ''
      return view()
    },
  })
  b.on('platform.assistant.web.test', {
    ...admin,
    handler: (a: Args) => {
      const s = (a.search as WebToolsMock['search'] | undefined) ?? m.search
      if (String(s.endpoint ?? '').includes('down')) {
        return {
          ok: false,
          results: [],
          error: { kind: 'network', message: '连不上搜索服务（down.intra），请管理员检查服务地址与网络' },
        }
      }
      return {
        ok: true,
        results: [
          { title: '2026 年差旅住宿标准', url: 'http://policy.intra/travel', snippet: '一线城市每晚 500 元' },
          { title: '差旅报销常见问题', url: 'https://example.com/faq', snippet: '发票抬头与报销时限' },
        ],
        tookMs: 120,
      }
    },
  })
  return m
}

/** 对话剧本：消息含 "差旅住宿标准" 时搜索并读取网页后回答；返回 true 表示已处理。 */
export function webScript<T extends { goal: string }>(
  t: T,
  push: (t: T, type: string, payload?: Record<string, unknown>) => void,
  finish: (t: T, text: string) => void,
): boolean {
  if (!t.goal.includes('差旅住宿标准')) return false
  push(t, 'tool_started', {
    turnSeq: 1,
    callId: 'w1',
    capabilityId: 'web_search',
    title: '搜索：差旅住宿标准',
    sideEffect: false,
  })
  push(t, 'tool_result', {
    callId: 'w1',
    capabilityId: 'web_search',
    ok: true,
    web: {
      kind: 'search',
      query: '差旅住宿标准',
      count: 2,
      sources: [
        { title: '2026 年差旅住宿标准', url: 'http://policy.intra/travel', publishedAt: '2026-12-01T08:00:00Z' },
        { title: '差旅报销常见问题', url: 'https://example.com/faq' },
      ],
    },
  })
  push(t, 'origin_changed', { from: 'user_directive', to: 'autonomous', reason: 'browser_page' })
  push(t, 'tool_started', {
    turnSeq: 1,
    callId: 'w2',
    capabilityId: 'web_fetch',
    title: '读取网页：policy.intra',
    sideEffect: false,
  })
  push(t, 'tool_result', {
    callId: 'w2',
    capabilityId: 'web_fetch',
    ok: true,
    web: {
      kind: 'fetch',
      url: 'http://policy.intra/travel',
      site: 'policy.intra',
      title: '2026 年差旅住宿标准',
      status: 200,
    },
  })
  finish(
    t,
    '根据公司制度页面，一线城市住宿标准为每晚 500 元（来源：[2026 年差旅住宿标准](http://policy.intra/travel)）。',
  )
  return true
}
