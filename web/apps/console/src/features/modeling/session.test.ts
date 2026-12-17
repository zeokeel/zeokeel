import { type ApiClient, ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  draftExists,
  kindSchemasOf,
  loadSource,
  planDraft,
  publishDraft,
  saveSource,
  validateDraft,
} from './session.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: unknown }

function fake(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: unknown) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  } as unknown as ApiClient
  return { client, calls }
}

const notFound = () => {
  throw new ApiError(404, { code: 'not_found', message: '没有草稿', retryable: false })
}

describe('建模会话（<app>.dsl.* 能力，第 5.17 节）', () => {
  it('loadSource：读取草稿的拼接源文本', async () => {
    const { client, calls } = fake({
      'crm.dsl.draft.get': () => ({ id: 'd', status: 'draft', source: 'kind: A\n', contentHash: 'h' }),
    })
    expect(await loadSource(client, 'crm', true)).toEqual({ source: 'kind: A\n', fromDraft: true })
    expect(calls.map((c) => c.cap)).toEqual(['crm.dsl.draft.get'])
  })

  it('loadSource：已知没有草稿（platform.app.get 的 hasDraft = false）时不请求 draft.get（第 12.10.6 节：无草稿是正常状态，不产生 404）', async () => {
    const { client, calls } = fake({
      'crm.dsl.get': () => ({ id: 'v', status: 'published', source: 'kind: B\n' }),
    })
    expect(await loadSource(client, 'crm', false)).toEqual({ source: 'kind: B\n', fromDraft: false })
    expect(calls.map((c) => c.cap)).toEqual(['crm.dsl.get'])
  })

  it('loadSource：未给出时先问 platform.app.get；读不到应用信息时照旧读取草稿', async () => {
    const { client, calls } = fake({
      'platform.app.get': () => ({ key: 'crm', hasDraft: false }),
      'crm.dsl.get': () => ({ id: 'v', status: 'published', source: 'kind: B\n' }),
    })
    expect(await loadSource(client, 'crm')).toEqual({ source: 'kind: B\n', fromDraft: false })
    expect(calls.map((c) => c.cap)).toEqual(['platform.app.get', 'crm.dsl.get'])
    expect(await draftExists(fake({}).client, 'crm')).toBeUndefined()
    expect(await draftExists(fake({ 'platform.app.get': () => ({ hasDraft: true }) }).client, 'crm')).toBe(true)
  })

  it('loadSource：没有草稿时从当前发布版本开始', async () => {
    const { client } = fake({
      'crm.dsl.draft.get': notFound,
      'crm.dsl.get': () => ({ id: 'v', status: 'published', source: 'kind: B\n' }),
    })
    expect(await loadSource(client, 'crm', true)).toEqual({ source: 'kind: B\n', fromDraft: false })
  })

  it('loadSource：都没有时为空文本；其他错误照常抛出', async () => {
    const { client } = fake({ 'crm.dsl.draft.get': notFound, 'crm.dsl.get': notFound })
    expect(await loadSource(client, 'crm', true)).toEqual({ source: '', fromDraft: false })
    const { client: c2 } = fake({
      'crm.dsl.draft.get': () => {
        throw new ApiError(403, { code: 'forbidden', message: 'x', retryable: false })
      },
    })
    await expect(loadSource(c2, 'crm', true)).rejects.toThrow('x')
  })

  it('saveSource：整份保存（source），带幂等键；随后读回平台改写后的文本（分配的稳定 ID）', async () => {
    const { client, calls } = fake({
      'crm.dsl.draft.save': () => ({
        id: 'd',
        contentHash: 'h',
        valid: false,
        diagnostics: [{ severity: 'error', message: 'm' }],
        assignedIds: [],
      }),
      'crm.dsl.draft.get': () => ({ id: 'd', status: 'draft', source: 'kind: A\nmetadata: {id: obj_1}\n' }),
    })
    const r = await saveSource(client, 'crm', 'kind: A\n')
    expect(calls[0]).toMatchObject({ cap: 'crm.dsl.draft.save', args: { source: 'kind: A\n' } })
    expect(((calls[0]?.opts ?? {}) as { idempotencyKey?: string }).idempotencyKey).toBeTruthy()
    expect(r).toEqual({
      source: 'kind: A\nmetadata: {id: obj_1}\n',
      valid: false,
      diagnostics: [{ severity: 'error', message: 'm' }],
    })
  })

  it('validateDraft / planDraft：返回诊断与计划', async () => {
    const { client } = fake({
      'crm.dsl.draft.validate': () => ({ valid: true, diagnostics: null }),
      'crm.dsl.draft.plan': () => ({
        risk: 'low',
        text: '',
        executable: true,
        changes: null,
        plan: null,
        contentHash: 'h',
      }),
    })
    expect(await validateDraft(client, 'crm')).toEqual({ valid: true, diagnostics: [] })
    expect((await planDraft(client, 'crm')).contentHash).toBe('h')
  })

  it('publishDraft：参数名 contentHash（后端 dsl.publish 的输入）', async () => {
    const { client, calls } = fake({ 'crm.dsl.publish': () => ({ migrationId: 'mig_1', status: 'approved' }) })
    expect((await publishDraft(client, 'crm', 'h')).migrationId).toBe('mig_1')
    expect(calls[0]?.args).toEqual({ contentHash: 'h' })
  })

  it('kindSchemasOf：<app>.dsl.schema 的 schemas', () => {
    expect(kindSchemasOf({ schemas: { Object: { type: 'object' } } })).toEqual({ Object: { type: 'object' } })
    expect(kindSchemasOf({ kinds: { View: {} } } as never)).toEqual({})
    expect(kindSchemasOf(undefined)).toEqual({})
  })
})
