import { type ApiClient, ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  fetchRuntimeDetail,
  fetchRuntimeEgress,
  fetchRuntimeList,
  formatBytes,
  formatCapacityMb,
  formatCpu,
  RUNTIME_EGRESS_KEY,
  type RuntimeItem,
  resetRuntime,
  runRuntimeGC,
  runtimeEndReasonKey,
  runtimeEventDetailPairs,
  runtimeEventKindKey,
  runtimeEventKindTone,
  runtimeExpiresShown,
  runtimeListArgs,
  runtimeListKey,
  runtimeRowActions,
  runtimeStateKey,
  runtimeStateTone,
  runtimeSummary,
  runtimeUnavailableInfo,
  stopRuntime,
} from './runtimeLogic.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fake(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  } as unknown as ApiClient
  return { client, calls }
}

const NOW = Date.parse('2026-12-15T08:00:00Z')

const runtime = (over: Partial<RuntimeItem> = {}): RuntimeItem => ({
  id: 'rt-1',
  userId: 'u-1',
  sessionId: 'session-1234567890',
  state: 'running',
  hostUid: 165530,
  baseImage: 'sha256:abc',
  cpuMillis: 1000,
  memoryMb: 1024,
  diskMb: 2048,
  pidsLimit: 256,
  lastActiveAt: '2026-12-15T07:55:00Z',
  expiresAt: '2026-12-15T16:00:00Z',
  createdAt: '2026-12-15T07:00:00Z',
  ...over,
})

describe('U15：已停止的不显示到期时间，列表显示回收原因', () => {
  it('只有运行中（含创建、重置中）显示到期时间', () => {
    expect(runtimeExpiresShown(runtime())).toBe(true)
    expect(runtimeExpiresShown(runtime({ state: 'creating' }))).toBe(true)
    expect(runtimeExpiresShown(runtime({ state: 'stopped' }))).toBe(false)
    expect(runtimeExpiresShown(runtime({ state: 'failed' }))).toBe(false)
  })
  it('回收原因：已知原因映射为文案键，未知原样，运行中没有', () => {
    expect(runtimeEndReasonKey(runtime({ state: 'stopped', endReason: 'idle' }))).toBe('runtime.eventReason.idle')
    expect(runtimeEndReasonKey(runtime({ state: 'stopped', endReason: 'conversation_deleted' }))).toBe(
      'runtime.eventReason.conversation_deleted',
    )
    expect(runtimeEndReasonKey(runtime({ state: 'stopped', endReason: 'stopped' }))).toBe('runtime.eventReason.stopped')
    expect(runtimeEndReasonKey(runtime({ state: 'failed', endReason: 'stale' }))).toBe('runtime.eventReason.stale')
    expect(runtimeEndReasonKey(runtime({ state: 'stopped', endReason: 'weird' }))).toBe('runtime.eventReason.other')
    expect(runtimeEndReasonKey(runtime({ state: 'stopped' }))).toBeUndefined()
    expect(runtimeEndReasonKey(runtime({ endReason: 'idle' }))).toBeUndefined()
  })
})

describe('运行时状态、概览与行操作', () => {
  it('状态业务化键与色调；未知状态不展示原始值', () => {
    expect(runtimeStateKey('running')).toBe('running')
    expect(runtimeStateKey('failed')).toBe('failed')
    expect(runtimeStateKey('weird')).toBe('other')
    expect(runtimeStateKey(undefined)).toBe('other')
    expect(runtimeStateTone('running')).toBe('success')
    expect(runtimeStateTone('creating')).toBe('processing')
    expect(runtimeStateTone('resetting')).toBe('processing')
    expect(runtimeStateTone('stopped')).toBe('neutral')
    expect(runtimeStateTone('failed')).toBe('error')
    expect(runtimeStateTone('absent')).toBe('neutral')
    expect(runtimeStateTone('weird')).toBe('neutral')
  })

  it('runtimeSummary：按状态计数，运行中且已到到期时间计为已过期', () => {
    const items = [
      runtime({ id: 'a', state: 'running', expiresAt: '2026-12-15T09:00:00Z' }),
      runtime({ id: 'b', state: 'running', expiresAt: '2026-12-15T07:00:00Z' }),
      runtime({ id: 'c', state: 'stopped' }),
      runtime({ id: 'd', state: 'failed' }),
      runtime({ id: 'e', state: 'creating', expiresAt: '2026-12-15T07:00:00Z' }),
      runtime({ id: 'f', state: 'weird' }),
    ]
    expect(runtimeSummary(items, NOW)).toEqual({
      total: 6,
      running: 2,
      stopped: 1,
      failed: 1,
      other: 2,
      expired: 1,
    })
    expect(runtimeSummary([], NOW)).toEqual({ total: 0, running: 0, stopped: 0, failed: 0, other: 0, expired: 0 })
  })

  it('行操作：运行中可停止+重置；已停止/失败只能重置；不存在无操作；详情恒有', () => {
    expect(runtimeRowActions('running')).toEqual(['detail', 'stop', 'reset'])
    expect(runtimeRowActions('creating')).toEqual(['detail', 'stop', 'reset'])
    expect(runtimeRowActions('resetting')).toEqual(['detail', 'stop', 'reset'])
    expect(runtimeRowActions('stopped')).toEqual(['detail', 'reset'])
    expect(runtimeRowActions('failed')).toEqual(['detail', 'reset'])
    expect(runtimeRowActions('absent')).toEqual(['detail'])
    expect(runtimeRowActions('weird')).toEqual(['detail'])
  })

  it('formatCpu：毫核转核；formatBytes：1024 进制与一位小数', () => {
    expect(formatCpu(1000)).toBe('1')
    expect(formatCpu(1500)).toBe('1.5')
    expect(formatCpu(500)).toBe('0.5')
    expect(formatCpu(250)).toBe('0.25')
    expect(formatCpu(2000)).toBe('2')
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(512)).toBe('512 B')
    expect(formatBytes(1024)).toBe('1 KB')
    expect(formatBytes(1536)).toBe('1.5 KB')
    expect(formatBytes(1048576)).toBe('1 MB')
    expect(formatBytes(300)).toBe('300 B')
    expect(formatBytes(1073741824)).toBe('1 GB')
    expect(formatBytes(1610612736)).toBe('1.5 GB')
  })

  it('formatCapacityMb：≥ 1024 MB 用 GB 简写（占用列保持单行），不足 1024 MB 仍用 MB', () => {
    expect(formatCapacityMb(512)).toBe('512 MB')
    expect(formatCapacityMb(1024)).toBe('1 GB')
    expect(formatCapacityMb(2048)).toBe('2 GB')
    expect(formatCapacityMb(1536)).toBe('1.5 GB')
    expect(formatCapacityMb(1900)).toBe('1.9 GB')
  })
})

describe('事件时间线：业务化动作与详情', () => {
  it('事件类型与色调；未知类型归 other', () => {
    for (const k of ['create', 'start', 'stop', 'reset', 'kill', 'fail', 'expire'])
      expect(runtimeEventKindKey(k)).toBe(k)
    expect(runtimeEventKindKey('weird')).toBe('other')
    expect(runtimeEventKindTone('create')).toBe('processing')
    expect(runtimeEventKindTone('start')).toBe('success')
    expect(runtimeEventKindTone('stop')).toBe('neutral')
    expect(runtimeEventKindTone('kill')).toBe('warning')
    expect(runtimeEventKindTone('fail')).toBe('error')
    expect(runtimeEventKindTone('expire')).toBe('neutral')
    expect(runtimeEventKindTone('weird')).toBe('neutral')
  })

  it('detail 展开为键值对：跳过 baseImage 与空值，对象/数组安全字符串化', () => {
    expect(runtimeEventDetailPairs({ hostUid: 1001, baseImage: 'abcdef', reason: '' })).toEqual([
      { key: 'hostUid', value: '1001' },
    ])
    expect(
      runtimeEventDetailPairs({ prevState: 'running', newHostUid: 1002, reason: '管理员重置', extra: { a: 1 } }),
    ).toEqual([
      { key: 'prevState', value: 'running' },
      { key: 'newHostUid', value: '1002' },
      { key: 'reason', value: '管理员重置' },
      { key: 'extra', value: '{"a":1}' },
    ])
    expect(runtimeEventDetailPairs({ tags: ['a', 'b'], ok: true, none: null })).toEqual([
      { key: 'tags', value: 'a, b' },
      { key: 'ok', value: 'true' },
    ])
    expect(runtimeEventDetailPairs(undefined)).toEqual([])
    expect(runtimeEventDetailPairs('raw')).toEqual([])
  })

  it('runtimeUnavailableInfo：仅 unavailable（非预期缺陷）识别为不支持沙箱并给出原因/建议', () => {
    const e = new ApiError(503, {
      code: 'unavailable',
      message: '用户隔离运行时已禁用：cgroup 不可用',
      hint: '修复 `zeokeel runtime doctor` 报告的问题后重启',
      retryable: false,
    })
    expect(runtimeUnavailableInfo(e)).toEqual({
      reason: '用户隔离运行时已禁用：cgroup 不可用',
      hint: '修复 `zeokeel runtime doctor` 报告的问题后重启',
    })
    expect(
      runtimeUnavailableInfo(new ApiError(500, { code: 'internal', message: 'x', retryable: false })),
    ).toBeUndefined()
    expect(
      runtimeUnavailableInfo(new ApiError(403, { code: 'forbidden', message: 'x', retryable: false })),
    ).toBeUndefined()
    expect(runtimeUnavailableInfo(new Error('network'))).toBeUndefined()
  })
})

describe('运行时能力调用参数（platform.runtime.*）', () => {
  it('list：过滤条件 + limit/cursor + 查询键区分过滤器', async () => {
    const { client, calls } = fake({
      'platform.runtime.list': () => ({ items: [runtime()], nextCursor: 'c2' }),
    })
    expect(runtimeListKey({})).toEqual(['platform.runtime.list', '', ''])
    expect(runtimeListKey({ userId: 'u-1', state: 'running' })).toEqual(['platform.runtime.list', 'u-1', 'running'])
    expect(runtimeListArgs({}, undefined)).toEqual({ limit: 50 })
    expect(runtimeListArgs({ userId: 'u-1', state: 'running' }, 'c2')).toEqual({
      userId: 'u-1',
      state: 'running',
      limit: 50,
      cursor: 'c2',
    })
    const ac = new AbortController()
    const out = await fetchRuntimeList(client, { state: 'running' }, { cursor: 'c1', signal: ac.signal })
    expect(out.nextCursor).toBe('c2')
    expect(calls[0]).toEqual({
      cap: 'platform.runtime.list',
      args: { state: 'running', limit: 50, cursor: 'c1' },
      opts: { signal: ac.signal },
    })
  })

  it('get / stop / reset / gc / egress 参数与幂等键', async () => {
    const { client, calls } = fake({
      'platform.runtime.get': () => ({ ...runtime(), events: [] }),
      'platform.runtime.stop': () => ({ runtimeId: 'rt-1', state: 'stopped' }),
      'platform.runtime.reset': () => ({ runtimeId: 'rt-1', state: 'running' }),
      'platform.runtime.gc': (args) => ({ deleted: args?.dryRun ? 3 : 3, freedBytes: 2048 }),
      'platform.runtime.egress': () => ({ items: [] }),
    })
    await fetchRuntimeDetail(client, 'rt-1')
    expect(await stopRuntime(client, 'rt-1', { idempotencyKey: 'k1' })).toEqual({ runtimeId: 'rt-1', state: 'stopped' })
    expect(await resetRuntime(client, 'rt-1', { idempotencyKey: 'k2' })).toEqual({
      runtimeId: 'rt-1',
      state: 'running',
    })
    expect(await runRuntimeGC(client, true, { idempotencyKey: 'k3' })).toEqual({ deleted: 3, freedBytes: 2048 })
    expect(await runRuntimeGC(client, false, { idempotencyKey: 'k4' })).toEqual({ deleted: 3, freedBytes: 2048 })
    await fetchRuntimeEgress(client, { limit: 50, cursor: 'c9' })
    expect(RUNTIME_EGRESS_KEY).toEqual(['platform.runtime.egress'])
    expect(calls).toEqual([
      { cap: 'platform.runtime.get', args: { runtimeId: 'rt-1' }, opts: {} },
      { cap: 'platform.runtime.stop', args: { runtimeId: 'rt-1' }, opts: { idempotencyKey: 'k1' } },
      { cap: 'platform.runtime.reset', args: { runtimeId: 'rt-1' }, opts: { idempotencyKey: 'k2' } },
      { cap: 'platform.runtime.gc', args: { dryRun: true }, opts: { idempotencyKey: 'k3' } },
      { cap: 'platform.runtime.gc', args: { dryRun: false }, opts: { idempotencyKey: 'k4' } },
      { cap: 'platform.runtime.egress', args: { limit: 50, cursor: 'c9' }, opts: {} },
    ])
  })
})
