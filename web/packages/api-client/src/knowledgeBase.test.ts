import { describe, expect, it } from 'vitest'
import type { createApiClient } from './client.ts'
import {
  buildKbTree,
  KB_UPLOAD_CHUNK,
  kbAcceptFile,
  kbPageHref,
  kbWikiLinks,
  listKnowledgeBases,
  saveKbPage,
  setKbGrants,
  uploadKbFile,
} from './knowledgeBase.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient(results: unknown[] | unknown = {}) {
  const calls: Call[] = []
  const queue = Array.isArray(results) ? [...results] : undefined
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      return queue ? queue.shift() : results
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('knowledgeBase（第 22 章，ADR-355～358）', () => {
  it('目录树：按 / 分层，总览页置顶，只有下级的目录也成为节点', () => {
    const tree = buildKbTree([
      { path: '报价/折扣', title: '折扣政策' },
      { path: 'index', title: '总览' },
      { path: '报价', title: '报价' },
      { path: '合同/模板/采购', title: '采购合同模板' },
      { path: '报价/标准报价', title: '标准报价' },
    ])
    expect(tree.map((n) => n.key)).toEqual(['index', '报价', '合同'])
    expect(tree[1]?.page?.title).toBe('报价')
    expect(tree[1]?.children.map((n) => n.title)).toEqual(['标准报价', '折扣政策'])
    expect(tree[2]?.page).toBeUndefined()
    expect(tree[2]?.title).toBe('合同')
    expect(tree[2]?.children[0]?.children[0]?.title).toBe('采购合同模板')
  })

  it('wiki 链接 [[路径|文字]] 换成站内链接', () => {
    const md = '见 [[报价/标准报价]] 与 [[合同/流程|合同流程]]，代码 `[[x]]` 不变'
    expect(kbWikiLinks(md, 'k1')).toBe(
      '见 [标准报价](/assistant/knowledge/k1?page=%E6%8A%A5%E4%BB%B7%2F%E6%A0%87%E5%87%86%E6%8A%A5%E4%BB%B7) 与 [合同流程](/assistant/knowledge/k1?page=%E5%90%88%E5%90%8C%2F%E6%B5%81%E7%A8%8B)，代码 `[[x]]` 不变',
    )
    expect(kbPageHref('k1', 'index')).toBe('/assistant/knowledge/k1?page=index')
  })

  it('只接受 txt / md / docx / pdf，最大 20 MB', () => {
    expect(kbAcceptFile({ name: 'a.PDF', size: 10 })).toBeUndefined()
    expect(kbAcceptFile({ name: 'a.doc', size: 10 })).toBe('format')
    expect(kbAcceptFile({ name: 'a.md', size: 21 * 1024 * 1024 })).toBe('size')
  })

  it('大文件分片上传：第一片不带 uploadId，之后带上，最后一片 final', async () => {
    const { client, calls } = fakeClient([
      { id: 'u1', status: 'uploading' },
      { id: 'u1', status: 'uploading' },
      { id: 'u1', status: 'pending' },
    ])
    const bytes = new Uint8Array(KB_UPLOAD_CHUNK * 2 + 5).fill(65)
    const file = new File([bytes], '手册.md')
    const progress: number[] = []
    const r = await uploadKbFile(client, 'kb1', file, { onProgress: (p) => progress.push(p) })
    expect(r.status).toBe('pending')
    expect(calls.map((c) => [c.args?.uploadId, c.args?.final])).toEqual([
      [undefined, false],
      ['u1', false],
      ['u1', true],
    ])
    expect(
      calls.every((c) => c.cap === 'platform.kb.source.upload' && c.args?.kbId === 'kb1' && c.args?.name === '手册.md'),
    ).toBe(true)
    expect(progress.at(-1)).toBe(1)
  })

  it('小文件一次上传并 final', async () => {
    const { client, calls } = fakeClient({ id: 's', status: 'pending' })
    await uploadKbFile(client, 'kb1', new File(['hello'], 'a.txt'))
    expect(calls).toHaveLength(1)
    expect(calls[0]?.args).toMatchObject({ final: true, contentBase64: 'aGVsbG8=' })
  })

  it('其他调用只传需要的参数', async () => {
    const { client, calls } = fakeClient({ items: [] })
    await listKnowledgeBases(client)
    await saveKbPage(client, { kbId: 'k', path: 'a', content: 'x', baseVersion: 2 }, { idempotencyKey: 'i' })
    await setKbGrants(client, 'k', [{ type: 'all' }, { type: 'user', id: 'u' }])
    expect(calls.map((c) => c.cap)).toEqual(['platform.kb.list', 'platform.kb.page.save', 'platform.kb.grants.set'])
    expect(calls[1]?.opts).toEqual({ idempotencyKey: 'i' })
    expect(calls[2]?.args).toEqual({ id: 'k', grants: [{ type: 'all' }, { type: 'user', id: 'u' }] })
  })
})
