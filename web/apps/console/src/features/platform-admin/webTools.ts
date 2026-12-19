// "AI 模型" 页的 "联网搜索与网页读取" 表单逻辑（第 21.8.6 节，ADR-271、272）：纯函数，便于测试。
import {
  type AssistantWebSettings,
  isHttpUrl,
  type WebSearchConfigInput,
  type WebSearchCustom,
  type WebSearchProvider,
  webSearchIsModel,
  webSearchNeedsKey,
  webSearchProviderNeedsEndpoint,
} from '@zeokeel/api-client'

const MB = 1024 * 1024

export interface WebToolsForm {
  searchEnabled: boolean
  provider: WebSearchProvider | ''
  endpoint: string
  count: number
  language: string
  region: string
  timeoutSec: number
  /** 模型自带搜索：单次回复内最多搜索次数（ADR-477）。 */
  maxUses: number
  custom: Required<WebSearchCustom>
  /** 新填写的 API Key（留空表示保持不变）。 */
  apiKey: string
  clearApiKey: boolean
  fetchEnabled: boolean
  fetchTimeoutSec: number
  fetchMaxMB: number
}

export type WebToolsField =
  | 'provider'
  | 'endpoint'
  | 'apiKey'
  | 'custom'
  | 'count'
  | 'timeoutSec'
  | 'maxUses'
  | 'fetchTimeoutSec'
  | 'fetchMaxMB'
export type WebToolsErrors = Partial<Record<WebToolsField, 'required' | 'url' | 'range'>>

const emptyCustom: Required<WebSearchCustom> = {
  method: 'GET',
  urlTemplate: '',
  headers: '',
  bodyTemplate: '',
  resultsPath: '',
  titleField: '',
  urlField: '',
  snippetField: '',
  dateField: '',
}

export function formFromWebSettings(v: AssistantWebSettings): WebToolsForm {
  const s = v.search
  const c = s.custom ?? undefined
  return {
    searchEnabled: s.enabled,
    provider: s.provider ?? '',
    endpoint: s.endpoint ?? '',
    count: s.count || 5,
    language: s.language ?? '',
    region: s.region ?? '',
    timeoutSec: s.timeoutSec || 10,
    maxUses: s.maxUses || 5,
    custom: { ...emptyCustom, ...(c ?? {}), method: c?.method === 'POST' ? 'POST' : 'GET' },
    apiKey: '',
    clearApiKey: false,
    fetchEnabled: v.fetch.enabled,
    fetchTimeoutSec: v.fetch.timeoutSec || 20,
    fetchMaxMB: Math.round(((v.fetch.maxBytes || 5 * MB) / MB) * 10) / 10,
  }
}

const inRange = (n: number, lo: number, hi: number) => Number.isFinite(n) && n >= lo && n <= hi

/** 校验：搜索关闭时只校验网页读取部分。 */
export function webToolsErrors(f: WebToolsForm, apiKeySet: boolean): WebToolsErrors {
  const e: WebToolsErrors = {}
  if (f.searchEnabled && webSearchIsModel(f.provider)) {
    if (!inRange(f.maxUses, 1, 20)) e.maxUses = 'range'
  } else if (f.searchEnabled) {
    if (!f.provider) e.provider = 'required'
    if (f.endpoint.trim() && !isHttpUrl(f.endpoint.trim())) e.endpoint = 'url'
    else if (!f.endpoint.trim() && webSearchProviderNeedsEndpoint(f.provider)) e.endpoint = 'required'
    const hasKey = f.apiKey.trim() !== '' || (apiKeySet && !f.clearApiKey)
    if (webSearchNeedsKey(f.provider) && !hasKey) e.apiKey = 'required'
    if (f.provider === 'custom') {
      const c = f.custom
      if (!c.urlTemplate.trim() || !c.resultsPath.trim() || !c.titleField.trim() || !c.urlField.trim())
        e.custom = 'required'
    }
    if (!inRange(f.count, 1, 10)) e.count = 'range'
    if (!inRange(f.timeoutSec, 1, 60)) e.timeoutSec = 'range'
  }
  if (!inRange(f.fetchTimeoutSec, 1, 120)) e.fetchTimeoutSec = 'range'
  if (!inRange(f.fetchMaxMB, 0.0625, 50)) e.fetchMaxMB = 'range'
  return e
}

/** 测试搜索用的草稿配置（未保存的修改也生效）。 */
export function searchDraft(f: WebToolsForm): WebSearchConfigInput {
  if (webSearchIsModel(f.provider)) return { enabled: f.searchEnabled, provider: f.provider, maxUses: f.maxUses }
  const out: WebSearchConfigInput = {
    enabled: f.searchEnabled,
    provider: f.provider,
    endpoint: f.endpoint.trim(),
    count: f.count,
    language: f.language.trim(),
    region: f.region.trim(),
    timeoutSec: f.timeoutSec,
  }
  if (f.provider === 'custom') {
    const c = f.custom
    out.custom = {
      method: c.method === 'POST' ? 'POST' : 'GET',
      urlTemplate: c.urlTemplate.trim(),
      headers: c.headers,
      bodyTemplate: c.bodyTemplate,
      resultsPath: c.resultsPath.trim(),
      titleField: c.titleField.trim(),
      urlField: c.urlField.trim(),
      snippetField: c.snippetField.trim(),
      dateField: c.dateField.trim(),
    }
  }
  return out
}

/** platform.assistant.web.set 的参数：Key 只在填写时提交。 */
export function savePayload(f: WebToolsForm): {
  search?: WebSearchConfigInput
  fetch?: { enabled: boolean; timeoutSec: number; maxBytes: number }
  apiKey?: string
  clearApiKey?: boolean
} {
  const key = webSearchIsModel(f.provider) ? '' : f.apiKey.trim()
  return {
    search: searchDraft(f),
    fetch: { enabled: f.fetchEnabled, timeoutSec: f.fetchTimeoutSec, maxBytes: Math.round(f.fetchMaxMB * MB) },
    ...(key ? { apiKey: key } : f.clearApiKey ? { clearApiKey: true } : {}),
  }
}
