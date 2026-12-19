// 联网工具在对话中的详情（第 21.8.6 节，ADR-271～273）：tool_result.web → 步骤行 "搜索：xxx（N 条结果）" / "读取网页：标题"，
// 展开可查看来源链接。只接受 http(s) 链接（防止注入 javascript: 等）。

export interface ThreadWebSource {
  title: string
  url: string
  publishedAt?: string
}

export interface ThreadWebInfo {
  kind: 'search' | 'fetch'
  /** search：搜索词与结果条数、来源。 */
  query?: string
  count?: number
  sources?: ThreadWebSource[]
  /** fetch：最终地址、域名、网页标题、HTTP 状态码。 */
  url?: string
  site?: string
  title?: string
  status?: number
  binary?: boolean
}

const isRec = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const s = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' ? v.trim() : undefined)

/** 只保留 http(s) 地址。 */
export function safeWebUrl(raw: unknown): string | undefined {
  const u = s(raw)
  return u && /^https?:\/\//i.test(u) ? u : undefined
}

export function parseThreadWeb(raw: unknown): ThreadWebInfo | undefined {
  if (!isRec(raw)) return undefined
  const kind = raw.kind
  if (kind !== 'search' && kind !== 'fetch') return undefined
  const out: ThreadWebInfo = { kind }
  if (kind === 'search') {
    const q = s(raw.query)
    if (q) out.query = q
    if (typeof raw.count === 'number') out.count = raw.count
    if (Array.isArray(raw.sources)) {
      const sources: ThreadWebSource[] = []
      for (const it of raw.sources) {
        if (!isRec(it)) continue
        const url = safeWebUrl(it.url)
        if (!url) continue
        const src: ThreadWebSource = { title: s(it.title) ?? url, url }
        const at = s(it.publishedAt)
        if (at) src.publishedAt = at
        sources.push(src)
      }
      out.sources = sources
    }
    return out
  }
  const url = safeWebUrl(raw.url)
  if (url) out.url = url
  for (const k of ['site', 'title'] as const) {
    const v = s(raw[k])
    if (v) out[k] = v
  }
  if (typeof raw.status === 'number') out.status = raw.status
  if (raw.binary === true) out.binary = true
  return out
}

/** 回复引用的来源（assistant_message.citations，ADR-481）：只取 http(s)、按网址去重；没有时为 undefined。 */
export function parseThreadCitations(raw: unknown): ThreadWebSource[] | undefined {
  if (!Array.isArray(raw)) return undefined
  const out: ThreadWebSource[] = []
  const seen = new Set<string>()
  for (const it of raw) {
    if (!isRec(it)) continue
    const url = safeWebUrl(it.url)
    if (!url || seen.has(url)) continue
    seen.add(url)
    out.push({ title: s(it.title) ?? url, url })
  }
  return out.length > 0 ? out : undefined
}
