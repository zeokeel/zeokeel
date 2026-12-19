// 新建向导与构建工作室的数据加载（react-query；全部经 @zeokeel/api-client 调用能力）。

import { keepPreviousData, type QueryClient, queryOptions, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type ApiClient,
  type AppItemV2,
  type DraftPlanOutput,
  type DraftSaveOutput,
  type DraftSaveV2Input,
  type DraftValidateV2Output,
  type DslVersion,
  isApiErrorCode,
  type JobItem,
  type TestEnvEffectsOutput,
  type TestEnvInfo,
} from '@zeokeel/api-client'
import { type DraftHashes, draftHashes } from '@zeokeel/assistant'
import { useApiClient } from '@zeokeel/renderer'
import { idem } from '../../shared/useAction.ts'

export const builderKeys = {
  app: (app: string) => ['builder.app', app] as const,
  draft: (app: string) => ['builder.draft', app] as const,
  testenv: (app: string) => ['builder.testenv', app] as const,
  plan: (app: string) => ['builder.plan', app] as const,
  validate: (app: string) => ['builder.validate', app] as const,
  effects: (app: string) => ['builder.effects', app] as const,
}

/** 草稿（无草稿时为当前发布版本）及其资源哈希。 */
export interface DraftState {
  version: DslVersion
  /** 存在草稿（否则 version 为发布版本或空）。 */
  fromDraft: boolean
  hashes: DraftHashes
}

/**
 * loadDraft：草稿，没有时为发布版本。hasDraft 为 false（platform.app.get 已表明没有草稿）时不请求 draft.get：
 * 没有草稿是正常状态，不应在每个工作室页面产生一次 404（第 12.10.6 节）。
 */
export async function loadDraft(client: ApiClient, app: string, hasDraft?: boolean): Promise<DraftState> {
  let version: DslVersion | undefined
  let fromDraft = hasDraft !== false
  if (fromDraft) {
    try {
      version = await client.call<DslVersion>(`${app}.dsl.draft.get`)
    } catch (e) {
      if (!isApiErrorCode(e, 'not_found')) throw e
      fromDraft = false
    }
  }
  if (!fromDraft) {
    try {
      version = await client.call<DslVersion>(`${app}.dsl.get`)
    } catch (e2) {
      if (!isApiErrorCode(e2, 'not_found')) throw e2
    }
  }
  const v = version ?? {
    id: '',
    versionNo: null,
    status: 'none',
    contentHash: '',
    content: { resources: [] },
    sources: {},
  }
  return { version: v, fromDraft, hashes: await draftHashes(v) }
}

export function useAppInfo(app: string, enabled = true) {
  const client = useApiClient()
  return useQuery({
    queryKey: builderKeys.app(app),
    enabled: enabled && app !== '',
    queryFn: () => client.call<AppItemV2>('platform.app.get', { key: app }),
  })
}

export function useDraft(app: string, enabled = true) {
  const client = useApiClient()
  const qc = useQueryClient()
  return useQuery({
    queryKey: builderKeys.draft(app),
    enabled: enabled && app !== '',
    queryFn: async () => {
      // 与 useAppInfo 共用缓存（同时刷新时复用进行中的请求）；读不到应用信息时照旧读取草稿
      const info = await qc
        .fetchQuery({
          queryKey: builderKeys.app(app),
          queryFn: () => client.call<AppItemV2>('platform.app.get', { key: app }),
          // 失效（保存后刷新）的缓存总会重新读取；刚读取过的直接复用
          staleTime: 5_000,
        })
        .catch(() => undefined)
      return loadDraft(client, app, info?.hasDraft)
    },
  })
}

/** 当前草稿的校验结果（草稿不存在时视为有效）。 */
export function useDraftValidation(app: string, draftHash: string | undefined, fromDraft: boolean | undefined) {
  const client = useApiClient()
  return useQuery({
    queryKey: [...builderKeys.validate(app), draftHash ?? ''],
    enabled: app !== '' && draftHash !== undefined,
    // 草稿变化时保留上一次结果，避免向导整页回到加载状态（对话面板被卸载）
    placeholderData: keepPreviousData,
    queryFn: async (): Promise<DraftValidateV2Output> =>
      fromDraft ? client.call<DraftValidateV2Output>(`${app}.dsl.draft.validate`) : { valid: true, diagnostics: [] },
  })
}

/** 草稿相对正式版的资源级差异与迁移计划（没有草稿时为 null）。 */
export function useDraftPlan(app: string, draftHash: string | undefined, enabled: boolean) {
  const client = useApiClient()
  return useQuery({
    queryKey: [...builderKeys.plan(app), draftHash ?? ''],
    enabled: enabled && app !== '',
    placeholderData: keepPreviousData,
    retry: false,
    queryFn: async (): Promise<DraftPlanOutput | null> => {
      try {
        return await client.call<DraftPlanOutput>(`${app}.dsl.draft.plan`)
      } catch (e) {
        if (isApiErrorCode(e, 'not_found')) return null
        throw e
      }
    },
  })
}

/** 发布面板统计副作用时读取的条数上限；测试版面板展示其中最近 RECENT_EFFECTS 条。 */
const EFFECTS_LIMIT = 200
const RECENT_EFFECTS = 50

/**
 * 测试版产生的副作用（ADR-219：键与 queryFn 同处定义，发布面板与测试版面板共用同一缓存；
 * 曾各自以 limit 200 / 50 写入同一键，先开测试版面板会让发布面板的统计只算到 50 条）。
 */
export function testEnvEffectsQuery(client: ApiClient, app: string) {
  return queryOptions({
    queryKey: builderKeys.effects(app),
    retry: false,
    queryFn: ({ signal }) =>
      client.call<TestEnvEffectsOutput>(`${app}.testenv.effects`, { limit: EFFECTS_LIMIT }, { signal }),
  })
}

/** 测试版是否存在：status 为 none 时 testenv.effects 会返回 409，不查询（第八轮审计：/studio/:app/test 与 /publish 加载即报错）。 */
export function testEnvExists(info: { status?: string } | null | undefined): boolean {
  return !!info && info.status !== 'none'
}

/** 测试版面板的展示：最近 RECENT_EFFECTS 条（select，不改缓存）。 */
export function recentEffects(out: TestEnvEffectsOutput): TestEnvEffectsOutput {
  return out.items.length > RECENT_EFFECTS ? { ...out, items: out.items.slice(0, RECENT_EFFECTS) } : out
}

/** 测试版状态；能力尚未提供（旧后端）时为 undefined。同步中、创建中时每 3 秒刷新。 */
export function useTestEnv(app: string, enabled = true) {
  const client = useApiClient()
  return useQuery({
    queryKey: builderKeys.testenv(app),
    enabled: enabled && app !== '',
    retry: false,
    refetchInterval: (q) => {
      const s = q.state.data?.status
      return s === 'provisioning' || s === 'syncing' || (s === 'ready' && q.state.data && !q.state.data.inSync)
        ? 3000
        : false
    },
    queryFn: async (): Promise<TestEnvInfo | null> => {
      try {
        return await client.call<TestEnvInfo>(`${app}.testenv.get`)
      } catch (e) {
        if (isApiErrorCode(e, 'not_found')) return null
        throw e
      }
    },
  })
}

/**
 * refreshAfterSave：保存草稿后刷新草稿、校验、计划、测试版状态与应用信息。
 * 应用信息（hasDraft）必须先标记失效：草稿查询重新读取时会经 fetchQuery 复用应用信息缓存，
 * 若仍是保存前的 hasDraft=false，会跳过 draft.get 而读到正式版（AI 提议 "全部接受" 后看不到已接受状态）。
 */
export async function refreshAfterSave(qc: QueryClient, app: string): Promise<void> {
  await qc.invalidateQueries({ queryKey: builderKeys.app(app), refetchType: 'none' })
  await Promise.all(
    [
      builderKeys.draft(app),
      builderKeys.validate(app),
      builderKeys.plan(app),
      builderKeys.testenv(app),
      builderKeys.app(app),
    ].map((k) => qc.invalidateQueries({ queryKey: k })),
  )
}

/** 保存草稿（按资源）并刷新草稿、校验、计划与测试版状态。 */
export function useSaveDraft(app: string) {
  const client = useApiClient()
  const qc = useQueryClient()
  const refresh = () => refreshAfterSave(qc, app)
  return {
    refresh,
    save: async (input: DraftSaveV2Input): Promise<DraftSaveOutput> => {
      const r = await client.call<DraftSaveOutput>(`${app}.dsl.draft.save`, { ...input }, idem())
      await refresh()
      return r
    },
    revert: async (resources: string[], ifContentHash?: string): Promise<DraftSaveOutput> => {
      const r = await client.call<DraftSaveOutput>(
        `${app}.dsl.draft.revert`,
        { resources, ...(ifContentHash ? { ifContentHash } : {}) },
        idem(),
      )
      await refresh()
      return r
    },
  }
}

const JOB_DONE = new Set(['succeeded', 'failed', 'dead', 'cancelled'])

/**
 * waitJob：轮询 platform.job.get 直到任务结束（测试版的同步、示例数据、重置、清空都是异步任务）。
 * 超过 max 次仍未结束时返回最后一次读到的状态，由调用方照常刷新。
 */
export async function waitJob(
  client: ApiClient,
  id: string,
  opts: { interval?: number; max?: number } = {},
): Promise<JobItem> {
  const interval = opts.interval ?? 1500
  const max = opts.max ?? 120
  let job: JobItem | undefined
  for (let i = 0; i < max; i++) {
    job = await client.call<JobItem>('platform.job.get', { id })
    if (JOB_DONE.has(job.status)) return job
    if (interval > 0) await new Promise((r) => setTimeout(r, interval))
  }
  return job as JobItem
}

/**
 * runTestEnvJob：提交测试版任务（<app>.testenv.sync / seed / reset / clear），立即刷新一次测试版状态（显示 "同步中" 等），
 * 等任务结束后再刷新（示例数据计数、同步结果）。任务失败时抛出带原因的错误。
 */
export async function runTestEnvJob(
  client: ApiClient,
  qc: QueryClient,
  app: string,
  cap: 'sync' | 'seed' | 'reset' | 'clear',
  input: Record<string, unknown>,
  opts: { interval?: number; max?: number; onSubmitted?: () => void } = {},
): Promise<void> {
  const j = await client.call<{ jobId?: string; status?: string }>(`${app}.testenv.${cap}`, input, idem())
  opts.onSubmitted?.()
  await qc.invalidateQueries({ queryKey: builderKeys.testenv(app) })
  if (!j.jobId) return
  const done = await waitJob(client, j.jobId, opts)
  await qc.invalidateQueries({ queryKey: builderKeys.testenv(app) })
  if (done.status !== 'succeeded' && JOB_DONE.has(done.status))
    throw new Error(done.lastError || `任务未成功（${done.status}）`)
}

/**
 * refreshTestEnvAfterTurns：助手每轮结束后刷新测试版状态。助手可以重试测试版同步（<app>.testenv.sync，ADR-468），
 * 也可以在测试版写示例数据（allowTestWrites，第 14.9 节）；不刷新时面板一直停在旧状态与旧的数据计数。返回取消订阅。
 */
export function refreshTestEnvAfterTurns(
  store: { subscribe: (fn: (s: { running: boolean }, prev: { running: boolean }) => void) => () => void },
  qc: QueryClient,
  app: string,
): () => void {
  return store.subscribe((s, prev) => {
    if (prev.running && !s.running) void qc.invalidateQueries({ queryKey: builderKeys.testenv(app) })
  })
}

/** 记住向导停在的步骤（个人偏好 wizard.<key>.step，第 14.6 节）。 */
export async function rememberStep(client: ApiClient, app: string, step: number | null): Promise<void> {
  try {
    await client.call('platform.ui.preferences.set', { key: `wizard.${app}.step`, value: step }, idem())
  } catch {
    // 偏好写入失败不影响向导
  }
}

/** 当前发布版本（版本号；构建中的应用为空白 Application 的版本）。 */
export function usePublished(app: string) {
  const client = useApiClient()
  return useQuery({
    queryKey: ['builder.published', app],
    enabled: app !== '',
    retry: false,
    queryFn: async (): Promise<DslVersion | null> => {
      try {
        return await client.call<DslVersion>(`${app}.dsl.get`)
      } catch (e) {
        if (isApiErrorCode(e, 'not_found')) return null
        throw e
      }
    },
  })
}
