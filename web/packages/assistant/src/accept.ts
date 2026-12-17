// 提议的逐项接受与撤销（第 14.3.3、14.3.4 节）。接受状态不存储：某项 "已接受" 等价于当前草稿中该资源的文本哈希
// 等于该项 afterHash（删除项：草稿中不存在该资源），刷新后仍正确。
import {
  type AssistantMessage,
  type AssistantQuestion,
  type DraftSaveV2Input,
  type DslProposal,
  type DslVersion,
  isRecord,
  sha256Hex,
} from '@zeokeel/api-client'

/** 草稿（无草稿时为发布版本）的内容哈希与各资源文本的哈希（键 "<Kind>/<name>"）。 */
export interface DraftHashes {
  contentHash: string
  byKey: ReadonlyMap<string, string>
}

/** 由 <app>.dsl.draft.get（或 dsl.get）的输出计算各资源的文本哈希：content.resources 给出 ID → Kind/name，sources 给出文本。 */
export async function draftHashes(v: Pick<DslVersion, 'contentHash' | 'content' | 'sources'>): Promise<DraftHashes> {
  const byKey = new Map<string, string>()
  const sources = v.sources ?? {}
  for (const r of v.content?.resources ?? []) {
    if (!isRecord(r) || !isRecord(r.metadata)) continue
    const id = r.metadata.id
    const text = typeof id === 'string' ? sources[id] : undefined
    if (text === undefined) continue
    byKey.set(`${String(r.kind)}/${String(r.metadata.name)}`, await sha256Hex(text))
  }
  return { contentHash: v.contentHash, byKey }
}

/** accepted：已接受；pending：草稿中仍是提议生成时的内容；diverged：草稿中该资源已被别处修改。 */
export type ItemState = 'accepted' | 'pending' | 'diverged'

export interface ProposalView {
  states: Record<string, ItemState>
  /** 有项已被别处修改：提议已过期（第 14.3.3 节），只读，可 "基于最新草稿重新生成"。 */
  stale: boolean
  /** 可操作：是最新的提议且未过期。 */
  operable: boolean
  anyAccepted: boolean
  allAccepted: boolean
}

export async function proposalView(p: DslProposal, draft: DraftHashes, latest: boolean): Promise<ProposalView> {
  const states: Record<string, ItemState> = {}
  for (const i of p.items) {
    const cur = draft.byKey.get(`${i.kind}/${i.name}`)
    let s: ItemState
    if (i.change === 'removed') {
      s = cur === undefined ? 'accepted' : cur === (await sha256Hex(i.before ?? '')) ? 'pending' : 'diverged'
    } else if (cur !== undefined && cur === (i.afterHash ?? (await sha256Hex(i.after ?? '')))) {
      s = 'accepted'
    } else if (i.change === 'added') {
      s = cur === undefined ? 'pending' : 'diverged'
    } else {
      s = cur !== undefined && cur === (await sha256Hex(i.before ?? '')) ? 'pending' : 'diverged'
    }
    states[i.id] = s
  }
  const vals = Object.values(states)
  const stale = vals.includes('diverged')
  return {
    states,
    stale,
    operable: latest && !stale,
    anyAccepted: vals.includes('accepted'),
    allAccepted: vals.length > 0 && vals.every((s) => s === 'accepted'),
  }
}

const removeKey = (i: DslProposal['items'][number]) => i.resourceId ?? i.id

function saveInput(resources: string[], remove: string[], ifContentHash: string): DraftSaveV2Input {
  return {
    ...(resources.length > 0 ? { resources } : {}),
    ...(remove.length > 0 ? { remove } : {}),
    ifContentHash,
  }
}

/** 接受所选项：新增 / 修改项以 after 保存，删除项进 remove；ifContentHash 为当前草稿哈希（防止覆盖他人的修改）。 */
export function acceptInput(p: DslProposal, ids: readonly string[], draftHash: string): DraftSaveV2Input {
  const sel = p.items.filter((i) => ids.includes(i.id))
  return saveInput(
    sel.filter((i) => i.change !== 'removed' && i.after !== undefined).map((i) => i.after as string),
    sel.filter((i) => i.change === 'removed').map(removeKey),
    draftHash,
  )
}

/** 撤销接受：修改、删除项恢复 before，新增项删除；ifContentHash 为接受后的草稿哈希，此后草稿又被修改时返回 conflict。 */
export function undoInput(p: DslProposal, ids: readonly string[], draftHash: string): DraftSaveV2Input {
  const sel = p.items.filter((i) => ids.includes(i.id))
  return saveInput(
    sel.filter((i) => i.change !== 'added' && i.before !== undefined).map((i) => i.before as string),
    sel.filter((i) => i.change === 'added').map((i) => i.id),
    draftHash,
  )
}

/** 会话中最新的提议（只有它可操作），以及等待回答的追问（只在最后一条消息是带追问的助手回复时）。 */
export function latestOf(messages: readonly AssistantMessage[]): {
  proposal?: DslProposal
  question?: { messageId: string; questions: AssistantQuestion[] }
} {
  const out: ReturnType<typeof latestOf> = {}
  for (let k = messages.length - 1; k >= 0 && !out.proposal; k--) {
    const m = messages[k] as AssistantMessage
    if (m.role !== 'assistant') continue
    const p = m.parts.findLast((x) => x.type === 'proposal')
    if (p?.type === 'proposal') out.proposal = p.proposal
  }
  const last = messages.at(-1)
  const q = last?.role === 'assistant' ? last.parts.find((x) => x.type === 'question') : undefined
  if (q?.type === 'question' && last) out.question = { messageId: last.id, questions: q.questions }
  return out
}
