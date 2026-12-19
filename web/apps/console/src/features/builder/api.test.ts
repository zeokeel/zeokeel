import { QueryClient } from '@tanstack/react-query'
import { type ApiClient, ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { createStore } from 'zustand/vanilla'
import {
  builderKeys,
  loadDraft,
  recentEffects,
  refreshAfterSave,
  refreshTestEnvAfterTurns,
  runTestEnvJob,
  testEnvEffectsQuery,
  testEnvExists,
  waitJob,
} from './api.ts'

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

describe('waitJob（测试版的示例数据 / 重置 / 清空是异步任务：等任务结束再刷新面板，走查：显示 5 条实际 20 条）', () => {
  it('轮询 platform.job.get 直到任务结束，返回最终状态', async () => {
    const states = ['queued', 'running', 'succeeded']
    const seen: unknown[] = []
    const client = {
      async call(cap: string, input: unknown) {
        expect(cap).toBe('platform.job.get')
        seen.push(input)
        return { id: 'j1', status: states.shift() }
      },
    } as unknown as ApiClient
    const job = await waitJob(client, 'j1', { interval: 0 })
    expect(job.status).toBe('succeeded')
    expect(seen).toEqual([{ id: 'j1' }, { id: 'j1' }, { id: 'j1' }])
  })

  it('超过次数上限时返回最后一次的状态（不无限等待）', async () => {
    const client = { call: async () => ({ id: 'j1', status: 'running' }) } as unknown as ApiClient
    const job = await waitJob(client, 'j1', { interval: 0, max: 3 })
    expect(job.status).toBe('running')
  })
})

describe('runTestEnvJob（提交测试版任务 → 等任务结束 → 刷新测试版状态）', () => {
  function setup(final: Record<string, unknown>) {
    const calls: string[] = []
    const client = {
      async call(cap: string) {
        calls.push(cap)
        if (cap === 'crm.testenv.seed') return { jobId: 'j1', status: 'queued' }
        return final
      },
    } as unknown as ApiClient
    const qc = new QueryClient()
    const invalidated: unknown[] = []
    const orig = qc.invalidateQueries.bind(qc)
    qc.invalidateQueries = ((f: { queryKey: readonly unknown[] }) => {
      invalidated.push(f.queryKey)
      return orig(f)
    }) as typeof qc.invalidateQueries
    return { client, qc, calls, invalidated }
  }

  it('成功：提交后立即刷新一次，任务结束后再刷新（数据计数随之更新）', async () => {
    const { client, qc, calls, invalidated } = setup({ id: 'j1', status: 'succeeded' })
    await runTestEnvJob(client, qc, 'crm', 'seed', { perObject: 20 }, { interval: 0 })
    expect(calls).toEqual(['crm.testenv.seed', 'platform.job.get'])
    expect(invalidated).toEqual([builderKeys.testenv('crm'), builderKeys.testenv('crm')])
  })

  it('任务失败：抛出带原因的错误（界面显示），测试版状态照样刷新', async () => {
    const { client, qc, invalidated } = setup({ id: 'j1', status: 'failed', lastError: '对象 customer 不存在' })
    await expect(runTestEnvJob(client, qc, 'crm', 'seed', {}, { interval: 0 })).rejects.toThrow('对象 customer 不存在')
    expect(invalidated).toHaveLength(2)
  })
})

describe('refreshTestEnvAfterTurns（助手重试测试版同步或在测试版写数据后，测试版状态随之刷新，ADR-468）', () => {
  it('每轮结束（running 由 true 变 false）刷新测试版状态；开始与其他变化不刷新', () => {
    const qc = new QueryClient()
    const keys: unknown[] = []
    qc.invalidateQueries = ((f: { queryKey: unknown }) => {
      keys.push(f.queryKey)
      return Promise.resolve()
    }) as typeof qc.invalidateQueries
    const store = createStore<{ running: boolean; n: number }>()(() => ({ running: false, n: 0 }))
    const stop = refreshTestEnvAfterTurns(store, qc, 'crm')
    store.setState({ running: true })
    store.setState({ n: 1 })
    expect(keys).toEqual([])
    store.setState({ running: false })
    expect(keys).toEqual([builderKeys.testenv('crm')])
    stop()
    store.setState({ running: true })
    store.setState({ running: false })
    expect(keys).toHaveLength(1)
  })
})
