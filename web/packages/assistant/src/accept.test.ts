import { type DslProposal, type ProposalItem, sha256Hex } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { acceptInput, draftHashes, latestOf, proposalView, undoInput } from './accept.ts'

const item = (p: Partial<ProposalItem> & Pick<ProposalItem, 'kind' | 'name' | 'change'>): ProposalItem => ({
  id: `${p.kind}/${p.name}`,
  title: '',
  group: 'model',
  requires: [],
  ...p,
})

async function withHash(p: Omit<ProposalItem, 'afterHash'>): Promise<ProposalItem> {
  return p.after === undefined ? p : { ...p, afterHash: await sha256Hex(p.after) }
}

const resource = (kind: string, name: string, id: string) => ({ kind, metadata: { name, id } })

async function fixture() {
  const items = await Promise.all([
    withHash(item({ kind: 'Object', name: 'a', change: 'modified', resourceId: 'obj_a', before: 'A0', after: 'A1' })),
    withHash(item({ kind: 'View', name: 'v', change: 'added', after: 'V1', requires: ['Object/a'] })),
    withHash(item({ kind: 'Role', name: 'r', change: 'removed', resourceId: 'rol_r', before: 'R0' })),
  ])
  const proposal: DslProposal = {
    id: 'c:2',
    summary: '',
    baseContentHash: 'base',
    candidateHash: 'cand',
    items,
    validation: { errors: [], warnings: [] },
    plan: null,
    fixRounds: 0,
    publishCapability: 'x.dsl.publish',
  }
  return proposal
}

describe('draftHashes', () => {
  it('按 Kind/name 索引草稿中各资源文本的哈希（sources 键为稳定 ID）', async () => {
    const h = await draftHashes({
      contentHash: 'H',
      content: { resources: [resource('Object', 'a', 'obj_a')] },
      sources: { obj_a: 'A0' },
    })
    expect(h.contentHash).toBe('H')
    expect(h.byKey.get('Object/a')).toBe(await sha256Hex('A0'))
    expect(h.byKey.size).toBe(1)
  })
})

describe('proposalView（接受状态由哈希推导，第 14.3.3 节）', () => {
  it('草稿等于基线：全部待接受、可操作', async () => {
    const p = await fixture()
    const d = await draftHashes({
      contentHash: 'base',
      content: { resources: [resource('Object', 'a', 'obj_a'), resource('Role', 'r', 'rol_r')] },
      sources: { obj_a: 'A0', rol_r: 'R0' },
    })
    const v = await proposalView(p, d, true)
    expect(v.states).toEqual({ 'Object/a': 'pending', 'View/v': 'pending', 'Role/r': 'pending' })
    expect(v.stale).toBe(false)
    expect(v.operable).toBe(true)
    expect(v.allAccepted).toBe(false)
  })

  it('部分接受后（刷新也正确）：已接受项按 afterHash / 不存在判定，仍可继续接受', async () => {
    const p = await fixture()
    const d = await draftHashes({
      contentHash: 'h2',
      content: {
        resources: [resource('Object', 'a', 'obj_a'), resource('View', 'v', 'viw_v'), resource('Role', 'r', 'rol_r')],
      },
      sources: { obj_a: 'A1', viw_v: 'V1', rol_r: 'R0' },
    })
    const v = await proposalView(p, d, true)
    expect(v.states).toEqual({ 'Object/a': 'accepted', 'View/v': 'accepted', 'Role/r': 'pending' })
    expect(v.operable).toBe(true)
  })

  it('全部接受', async () => {
    const p = await fixture()
    const d = await draftHashes({
      contentHash: 'cand',
      content: { resources: [resource('Object', 'a', 'obj_a'), resource('View', 'v', 'viw_v')] },
      sources: { obj_a: 'A1', viw_v: 'V1' },
    })
    const v = await proposalView(p, d, true)
    expect(v.allAccepted).toBe(true)
    expect(v.anyAccepted).toBe(true)
  })

  it('草稿中该资源被别处修改：过期（只读）', async () => {
    const p = await fixture()
    const d = await draftHashes({
      contentHash: 'other',
      content: { resources: [resource('Object', 'a', 'obj_a'), resource('Role', 'r', 'rol_r')] },
      sources: { obj_a: 'A-edited', rol_r: 'R0' },
    })
    const v = await proposalView(p, d, true)
    expect(v.states['Object/a']).toBe('diverged')
    expect(v.stale).toBe(true)
    expect(v.operable).toBe(false)
  })

  it('不是最新的提议：只读', async () => {
    const p = await fixture()
    const d = await draftHashes({
      contentHash: 'base',
      content: { resources: [resource('Object', 'a', 'obj_a'), resource('Role', 'r', 'rol_r')] },
      sources: { obj_a: 'A0', rol_r: 'R0' },
    })
    const v = await proposalView(p, d, false)
    expect(v.operable).toBe(false)
    expect(v.stale).toBe(false)
  })
})

describe('acceptInput / undoInput', () => {
  it('接受：after 作为 resources，删除项进 remove（优先稳定 ID），ifContentHash 为当前草稿哈希', async () => {
    const p = await fixture()
    expect(acceptInput(p, ['Object/a', 'View/v', 'Role/r'], 'base')).toEqual({
      resources: ['A1', 'V1'],
      remove: ['rol_r'],
      ifContentHash: 'base',
    })
    expect(acceptInput(p, ['View/v'], 'h')).toEqual({ resources: ['V1'], ifContentHash: 'h' })
  })

  it('撤销接受：修改与删除项恢复 before，新增项删除', async () => {
    const p = await fixture()
    expect(undoInput(p, ['Object/a', 'View/v', 'Role/r'], 'cand')).toEqual({
      resources: ['A0', 'R0'],
      remove: ['View/v'],
      ifContentHash: 'cand',
    })
  })
})

describe('latestOf', () => {
  it('最新的提议与待回答的追问', async () => {
    const p = await fixture()
    const msgs = [
      { id: '1', role: 'assistant' as const, createdAt: '', parts: [{ type: 'proposal' as const, proposal: p }] },
      { id: '2', role: 'user' as const, createdAt: '', parts: [{ type: 'text' as const, text: 'x' }] },
      {
        id: '3',
        role: 'assistant' as const,
        createdAt: '',
        parts: [{ type: 'question' as const, questions: [{ id: 'q', text: '?' }] }],
      },
    ]
    // 提议：全部消息中最新的一个；追问：只在最后一条消息是带追问的助手回复时
    expect(latestOf(msgs)).toEqual({ proposal: p, question: { messageId: '3', questions: [{ id: 'q', text: '?' }] } })
    expect(latestOf(msgs.slice(0, 2))).toEqual({ proposal: p })
    expect(latestOf([])).toEqual({})
  })
})
