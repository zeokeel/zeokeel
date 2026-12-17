import { QueryClient } from '@tanstack/react-query'
import { type ApiClient, ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { builderKeys, loadDraft, recentEffects, refreshAfterSave, testEnvEffectsQuery, testEnvExists } from './api.ts'

function fake(handlers: Record<string, () => unknown>) {
  const calls: string[] = []
  const client = {
    async call(cap: string) {
      calls.push(cap)
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h()
    },
  } as unknown as ApiClient
  return { client, calls }
}

const notFound = () => {
  throw new ApiError(404, { code: 'not_found', message: '没有草稿', retryable: false })
}
const published = () => ({ id: 'v', versionNo: 2, status: 'published', contentHash: 'h', content: { resources: [] } })

describe('loadDraft（构建工作室的草稿状态）', () => {
  it('已知没有草稿时不请求 draft.get（第 12.10.6 节：无草稿是正常状态，不产生 404）', async () => {
    const { client, calls } = fake({ 'crm.dsl.get': published })
    const d = await loadDraft(client, 'crm', false)
    expect(d.fromDraft).toBe(false)
    expect(d.version.versionNo).toBe(2)
    expect(calls).toEqual(['crm.dsl.get'])
  })
  it('有草稿或不确定时读取草稿；草稿不存在时回到发布版本', async () => {
    const draft = () => ({ id: 'd', versionNo: null, status: 'draft', contentHash: 'x', content: { resources: [] } })
    expect((await loadDraft(fake({ 'crm.dsl.draft.get': draft }).client, 'crm', true)).fromDraft).toBe(true)
    const { client, calls } = fake({ 'crm.dsl.draft.get': notFound, 'crm.dsl.get': published })
    expect((await loadDraft(client, 'crm')).fromDraft).toBe(false)
    expect(calls).toEqual(['crm.dsl.draft.get', 'crm.dsl.get'])
  })
})

describe('refreshAfterSave（保存草稿后刷新）', () => {
  it('先使应用信息失效，再刷新草稿：草稿重新读取时不会复用保存前 hasDraft=false 的缓存', async () => {
    const qc = new QueryClient()
    qc.setQueryData(builderKeys.app('crm'), { key: 'crm', hasDraft: false })
    const seen: unknown[] = []
    const orig = qc.invalidateQueries.bind(qc)
    qc.invalidateQueries = ((f: { queryKey: unknown[] }) => {
      if (JSON.stringify(f.queryKey) === JSON.stringify(builderKeys.draft('crm')))
        seen.push(qc.getQueryState(builderKeys.app('crm'))?.isInvalidated)
      return orig(f)
    }) as typeof qc.invalidateQueries
    await refreshAfterSave(qc, 'crm')
    expect(seen).toEqual([true])
  })
})

describe('testEnvEffectsQuery（测试版副作用，ADR-219）', () => {
  it('发布面板与测试版面板共用同一键与同一份数据：先由一处读入，另一处取最近 50 条', async () => {
    const items = Array.from({ length: 120 }, (_, i) => ({ id: `e${i}` }))
    const seen: unknown[] = []
    const client = {
      async call(cap: string, input: unknown) {
        seen.push([cap, input])
        return { items }
      },
    } as unknown as ApiClient
    const qc = new QueryClient()
    const opts = testEnvEffectsQuery(client, 'crm')
    expect(opts.queryKey).toEqual(['builder.effects', 'crm'])
    const all = await qc.fetchQuery(opts)
    expect(all.items).toHaveLength(120)
    expect(seen).toEqual([['crm.testenv.effects', { limit: 200 }]])
    // 测试版面板从同一缓存截取最近 50 条（select），不会把发布面板的统计截断成 50 条
    expect(recentEffects(qc.getQueryData(opts.queryKey) as typeof all).items).toHaveLength(50)
    expect((qc.getQueryData(opts.queryKey) as typeof all).items).toHaveLength(120)
  })
})

describe('testEnvExists（没有测试版时不读副作用，第八轮审计）', () => {
  it('status 为 none / 空表示没有测试版；ready、blocked 等表示存在', () => {
    expect(testEnvExists(null)).toBe(false)
    expect(testEnvExists({ status: 'none' })).toBe(false)
    expect(testEnvExists({ status: 'ready' })).toBe(true)
    expect(testEnvExists({ status: 'blocked' })).toBe(true)
  })
})
