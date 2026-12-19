// 助理联网设置（第 21.8.6 节，ADR-271～274）：管理员在 "AI 模型" 页配置联网搜索服务与网页读取。
// - platform.assistant.web.get / set / test：仅界面、仅平台管理员；API Key 只写不读（apiKeySet 表示是否已设置）。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type MutOpts = { idempotencyKey?: string; signal?: AbortSignal }

/** model：模型自带搜索（ADR-477），由模型服务商在模型调用内执行，目前只有 Anthropic 协议的模型支持。 */
export type WebSearchProvider = 'searxng' | 'bing' | 'brave' | 'tavily' | 'bocha' | 'custom' | 'model'

export const WEB_SEARCH_PROVIDERS: readonly WebSearchProvider[] = [
  'searxng',
  'bing',
  'brave',
  'tavily',
  'bocha',
  'custom',
  'model',
]

export interface WebSearchCustom {
  method?: 'GET' | 'POST' | ''
  urlTemplate: string
  headers?: string
  bodyTemplate?: string
  resultsPath: string
  titleField: string
  urlField: string
  snippetField?: string
  dateField?: string
}

export interface WebSearchConfigInput {
  enabled?: boolean
  provider: WebSearchProvider | ''
  endpoint?: string
  count?: number
  language?: string
  region?: string
  timeoutSec?: number
  custom?: WebSearchCustom | null
  /** 模型自带搜索：单次回复内最多搜索次数（1–20，默认 5）。 */
  maxUses?: number
}

export interface WebSearchConfigView extends WebSearchConfigInput {
  enabled: boolean
  count: number
  timeoutSec: number
  apiKeySet: boolean
  /** 配置完整且开启：助理对话中可用 web_search。 */
  ready: boolean
}

export interface WebFetchConfig {
  enabled: boolean
  timeoutSec: number
  maxBytes: number
}

export interface AssistantWebSettings {
  search: WebSearchConfigView
  fetch: WebFetchConfig
  providers?: WebSearchProvider[]
  defaultEndpoints?: Partial<Record<WebSearchProvider, string>>
}

export interface WebSearchResultItem {
  title: string
  url: string
  snippet?: string
  publishedAt?: string
}

/** 需要 API Key 才能使用的服务。 */
export function webSearchNeedsKey(p: WebSearchProvider | ''): boolean {
  return p === 'bing' || p === 'brave' || p === 'tavily' || p === 'bocha'
}

/** 模型自带搜索（ADR-477）：不需要地址、Key，也不能在设置页单独测试。 */
export function webSearchIsModel(p: WebSearchProvider | ''): boolean {
  return p === 'model'
}

/** 必须填写服务地址的服务（其余可留空使用官方地址）。 */
export function webSearchProviderNeedsEndpoint(p: WebSearchProvider | ''): boolean {
  return p === 'searxng'
}

export async function getAssistantWebSettings(
  client: Caller,
  opts: { signal?: AbortSignal } = {},
): Promise<AssistantWebSettings> {
  return client.call<AssistantWebSettings>('platform.assistant.web.get', {}, opts.signal ? { signal: opts.signal } : {})
}

export async function setAssistantWebSettings(
  client: Caller,
  input: { search?: WebSearchConfigInput; fetch?: Partial<WebFetchConfig>; apiKey?: string; clearApiKey?: boolean },
  opts: MutOpts = {},
): Promise<AssistantWebSettings> {
  return client.call<AssistantWebSettings>('platform.assistant.web.set', { ...input }, opts)
}

/** 测试结果：搜索服务失败时 ok=false 并给出业务化原因（不作为平台错误）。 */
export interface WebSearchTestOutput {
  ok: boolean
  results: WebSearchResultItem[]
  error?: { kind?: string; status?: number; message: string }
  tookMs?: number
}

/** 用表单草稿（未保存也可）搜索一次；apiKey 省略时用已保存的。 */
export async function testAssistantWebSearch(
  client: Caller,
  input: { query: string; search?: WebSearchConfigInput; apiKey?: string },
  opts: { signal?: AbortSignal } = {},
): Promise<WebSearchTestOutput> {
  return client.call<WebSearchTestOutput>(
    'platform.assistant.web.test',
    { ...input },
    opts.signal ? { signal: opts.signal } : {},
  )
}
