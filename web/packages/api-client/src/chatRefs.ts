// 输入框 / @ # 引用（第 21.14.6 节，ADR-346）：标签数据结构、触发字符识别、技能数据源。
// 发送时作为 platform.assistant.personal.chat 的可选 refs（结构化上下文）传给后端。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>

/** 一次最多引用的项数（与服务端 agentRefsMax 一致）。 */
export const CHAT_REFS_MAX = 8

export type ChatRef =
  | { type: 'app'; app: string; label: string; icon?: string | undefined; color?: string | undefined }
  | { type: 'record'; app: string; object: string; id: string; label: string; hint?: string | undefined }
  | { type: 'file'; path: string; label: string }
  | { type: 'skill'; name: string; label: string }

export type ChatRefTriggerChar = '/' | '@' | '#'

export interface ChatRefTrigger {
  char: ChatRefTriggerChar
  /** 触发字符在文本中的位置。 */
  at: number
  /** 触发字符之后、光标之前的查询文字。 */
  query: string
}

export function chatRefKey(r: ChatRef): string {
  switch (r.type) {
    case 'app':
      return `app:${r.app}`
    case 'record':
      return `record:${r.app}:${r.object}:${r.id}`
    case 'file':
      return `file:${r.path}`
    case 'skill':
      return `skill:${r.name}`
  }
}

/** 添加一项引用：已存在则不变；超过上限时丢弃新项。 */
export function withRef(list: readonly ChatRef[], r: ChatRef): ChatRef[] {
  const k = chatRefKey(r)
  if (list.some((x) => chatRefKey(x) === k) || list.length >= CHAT_REFS_MAX) return [...list]
  return [...list, r]
}

/** 发给服务端的形态（去掉只用于显示的字段）。 */
export function chatRefsForWire(refs: readonly ChatRef[]): Record<string, string>[] {
  return refs.map((r): Record<string, string> => {
    if (r.type === 'app') return { type: 'app', app: r.app, label: r.label }
    if (r.type === 'record') return { type: 'record', app: r.app, object: r.object, id: r.id, label: r.label }
    if (r.type === 'file') return { type: 'file', path: r.path, label: r.label }
    return { type: 'skill', name: r.name, label: r.label }
  })
}

const QUERY_MAX = 40

/**
 * 光标前是否正在输入引用：@ / # 位于开头、空白或非 ASCII 字母数字之后（排除邮箱、网址）；
 * / 只在整段开头触发（避免与日期、路径冲突）。查询文字里出现空白即结束。
 */
export function refTrigger(text: string, caret: number): ChatRefTrigger | undefined {
  const head = text.slice(0, caret)
  for (let i = head.length - 1; i >= 0 && head.length - i <= QUERY_MAX + 1; i--) {
    const c = head[i] as string
    if (/\s/.test(c)) return undefined
    if (c === '@' || c === '#' || c === '/') {
      const prev = i > 0 ? head[i - 1] : undefined
      if (c === '/') {
        if (head.slice(0, i).trim() !== '') return undefined
      } else if (prev !== undefined && !/\s/.test(prev) && /[A-Za-z0-9._:/-]/.test(prev)) {
        return undefined
      }
      return { char: c, at: i, query: head.slice(i + 1) }
    }
  }
  return undefined
}

/** / 弹层里的技能项。 */
export interface SlashSkill {
  name: string
  title: string
  description?: string | undefined
}

/**
 * 技能数据源接口（ADR-346）：读 "我的技能"（platform.skill.mine.list，ADR-336）中对本人生效的技能——
 * 本人的个人技能与分发给本人的团队技能，不含已停用的；按名称 / 标题过滤。
 */
export type SlashSource = (client: Caller, query: string, opts?: { signal?: AbortSignal }) => Promise<SlashSkill[]>

export const skillSlashSource: SlashSource = async (client, query, opts = {}) => {
  const out = await client.call<{
    items?: { name: string; title?: string; when?: string; description?: string; status?: string }[]
  }>('platform.skill.mine.list', {}, opts.signal ? { signal: opts.signal } : {})
  const kw = query.trim().toLowerCase()
  return (out.items ?? [])
    .filter((s) => s.status !== 'disabled')
    .map((s) => ({ name: s.name, title: s.title || s.name, description: s.when || s.description }))
    .filter((s) => kw === '' || s.name.toLowerCase().includes(kw) || s.title.toLowerCase().includes(kw))
}
