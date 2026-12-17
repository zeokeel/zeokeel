// 记录评论的纯逻辑（ADR-117，第 7.13 节）：一层回复、@ 提及与正文高亮切分（控制台与移动端共用）。
import type { CommentItem } from './admin.ts'

const MAX_MENTIONS = 50

/** 提交评论时的 mentions：已选用户中正文仍包含 "@姓名" 的（去重，≤ 50）。 */
export function mentionsIn(body: string, picked: ReadonlyArray<{ id: string; name: string }>): string[] {
  const out: string[] = []
  for (const p of picked) {
    if (out.includes(p.id) || !body.includes(`@${p.name}`)) continue
    out.push(p.id)
    if (out.length >= MAX_MENTIONS) break
  }
  return out
}

export interface Segment {
  text: string
  mention?: true
}

/** 按被提及用户的姓名切分正文，用于高亮；长名字优先，其余文字按纯文本显示。 */
export function commentSegments(body: string, names: readonly string[]): Segment[] {
  const tokens = [...new Set(names.filter(Boolean))].map((n) => `@${n}`).sort((a, b) => b.length - a.length)
  const out: Segment[] = []
  let buf = ''
  let i = 0
  while (i < body.length) {
    const tok = tokens.find((t) => body.startsWith(t, i))
    if (tok) {
      if (buf) out.push({ text: buf })
      buf = ''
      out.push({ text: tok, mention: true })
      i += tok.length
    } else {
      buf += body[i]
      i++
    }
  }
  if (buf) out.push({ text: buf })
  return out
}

export interface Thread {
  comment: CommentItem
  replies: CommentItem[]
}

/** 只允许一层回复：回复挂到父评论下；父评论不在列表中时作为顶层。 */
export function threadComments(items: readonly CommentItem[]): Thread[] {
  const top = new Map<string, Thread>()
  const ids = new Set(items.map((c) => c.id))
  for (const c of items) if (!c.parent_id || !ids.has(c.parent_id)) top.set(c.id, { comment: c, replies: [] })
  for (const c of items) if (c.parent_id && ids.has(c.parent_id)) top.get(c.parent_id)?.replies.push(c)
  return [...top.values()]
}
