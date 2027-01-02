import { type GlobalSearchHit, groupSearchHits, snippetParts } from '@zeokeel/api-client'
import { notificationPath } from '../shared/links.ts'

// 顶栏全局搜索的记录部分（platform.search，ADR-094）。

/** 记录搜索的最少字数（去掉首尾空白）。 */
export const RECORD_MIN_CHARS = 2

export function recordSearchEnabled(q: string): boolean {
  return [...q.trim()].length >= RECORD_MIN_CHARS
}

/** 部署开启了全文检索（有 platform.search）才搜记录：没有时（如找不到分词词典）不请求，避免每次输入都 404。 */
export function recordSearchAvailable(caps: ReadonlySet<string> | undefined): boolean {
  return caps?.has('platform.search') ?? false
}

/** 对话按标题搜索（platform.assistant.conversation.list 的 q）：有 1 个字就搜。 */
export function conversationSearchEnabled(q: string): boolean {
  return q.trim() !== ''
}

/** 搜索结果中对话的去处。 */
export function conversationHref(id: string): string {
  return `/assistant/c/${encodeURIComponent(id)}`
}

/** 命中记录的详情页（与通知链接同一规则：/a/<app>/objects/<object>/<id>）。 */
export function hitPath(h: Pick<GlobalSearchHit, 'app' | 'object' | 'id'>): string | undefined {
  if (!h.object || !h.id) return undefined
  return notificationPath({ app: h.app, object: h.object, id: h.id }, 'prod')
}

/**
 * 回车打开的项：按下拉顺序（应用、对话、按应用分组的记录、模板）取第一个可打开的项，值与下拉选项一致
 * （app:<key> / cnv:<对话 ID> / tpl:<模板名> / rec:<路径>）；没有时为 undefined。
 */
export function firstSearchValue(
  appKeys: readonly string[],
  templateNames: readonly string[],
  hits: readonly GlobalSearchHit[],
  conversationIds: readonly string[] = [],
  pageHrefs: readonly string[] = [],
): string | undefined {
  if (appKeys[0]) return `app:${appKeys[0]}`
  if (pageHrefs[0]) return `nav:${pageHrefs[0]}`
  if (conversationIds[0]) return `cnv:${conversationIds[0]}`
  for (const g of groupSearchHits(hits)) {
    for (const h of g.hits) {
      const p = hitPath(h)
      if (p) return `rec:${p}`
    }
  }
  if (templateNames[0]) return `tpl:${templateNames[0]}`
  return undefined
}

/** 命中片段：【】标记的词用 <mark> 显示，其余按纯文本。 */
/**
 * 记录搜索结果的第二行摘要：与标题相同（不分大小写）的不重复显示（第八轮审计：第二行重复标题）；
 * 没有摘要或只有空白时返回 undefined。
 */
export function recordSnippet(hit: { title: string; snippet?: string | null }): string | undefined {
  const raw = hit.snippet?.trim()
  if (!raw) return undefined
  return raw.toLowerCase() === hit.title.trim().toLowerCase() ? undefined : raw
}

export function SnippetText({ text }: { text: string }) {
  return (
    <>
      {snippetParts(text).map((p, i) =>
        // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
        p.hit ? <mark key={i}>{p.text}</mark> : <span key={i}>{p.text}</span>,
      )}
    </>
  )
}

/** "问助理" 下拉项的值（P2-7）；空白输入时没有该项。 */
export function askValue(q: string): string | undefined {
  const s = q.trim()
  return s ? `ask:${s}` : undefined
}

/** 打开 AI 工作台并预填问题（不直接发送，员工确认后再发）。 */
export function askHref(text: string): string {
  return `/assistant?ask=${encodeURIComponent(text)}`
}

/** 读取并去掉查询串中的 ask 参数：返回预填文本与剩余查询串；没有或为空时 undefined。 */
export function takeAsk(search: string): { text: string; rest: string } | undefined {
  const p = new URLSearchParams(search)
  const text = p.get('ask')?.trim()
  if (!text) return undefined
  p.delete('ask')
  const rest = p.toString()
  return { text, rest: rest ? `?${rest}` : '' }
}

export interface SearchPage {
  key: string
  /** 已翻译的名称与说明。 */
  label: string
  desc?: string | undefined
  href: string
}

/** 功能页（侧栏与管理后台的导航项，ADR-489）：名称命中在前、说明命中在后；同一路径只保留第一个。 */
export function searchPages<P extends SearchPage>(q: string, pages: readonly P[]): P[] {
  const s = q.trim().toLowerCase()
  if (!s) return []
  const byName = pages.filter((p) => p.label.toLowerCase().includes(s))
  const byDesc = pages.filter((p) => !byName.includes(p) && p.desc?.toLowerCase().includes(s))
  const seen = new Set<string>()
  return [...byName, ...byDesc].filter((p) => {
    if (seen.has(p.href)) return false
    seen.add(p.href)
    return true
  })
}
