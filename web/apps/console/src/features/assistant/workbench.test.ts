import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  activeTaskIdsOf,
  base64ToBytes,
  type ComposerState,
  composerReducer,
  contextChips,
  contextFromPath,
  excludeContext,
  formatBytes,
  initialComposer,
  previewKind,
  type StreamState,
  sendFailureOf,
  siteExamplesKind,
  streamBanner,
  streamReducer,
  workspaceUsage,
} from './workbench.ts'

describe('输入区状态机（判别联合，替代散落布尔）', () => {
  it('空消息提交 → invalid(required)，编辑后回到 idle', () => {
    let s: ComposerState = initialComposer
    s = composerReducer(s, { type: 'submit', text: '   ' })
    expect(s).toEqual({ status: 'invalid', reason: 'required' })
    s = composerReducer(s, { type: 'edit' })
    expect(s).toEqual({ status: 'idle' })
  })

  it('只有附件（ADR-431）：空正文也可以发送', () => {
    const s = composerReducer(initialComposer, { type: 'submit', text: '  ', allowEmpty: true })
    expect(s).toEqual({ status: 'sending', message: '' })
  })

  it('超长消息 → invalid(tooLong)', () => {
    const s = composerReducer(initialComposer, { type: 'submit', text: 'a'.repeat(4001) })
    expect(s).toEqual({ status: 'invalid', reason: 'tooLong' })
  })

  it('合法消息 → sending(带去空白后的正文)；成功 → idle；sending 期间再次提交被忽略', () => {
    let s = composerReducer(initialComposer, { type: 'submit', text: '  帮我整理合同 ' })
    expect(s).toEqual({ status: 'sending', message: '帮我整理合同' })
    expect(composerReducer(s, { type: 'submit', text: '再来一条' })).toBe(s)
    s = composerReducer(s, { type: 'succeeded' })
    expect(s).toEqual({ status: 'idle' })
  })

  it('失败 → failed(分类)；编辑不清除失败提示（保留到下一次提交），再次提交进入 sending', () => {
    let s = composerReducer(initialComposer, { type: 'submit', text: '帮我整理合同' })
    s = composerReducer(s, {
      type: 'failed',
      failure: sendFailureOf(
        new ApiError(409, { code: 'conflict', message: '同时运行的任务已达 3 个', retryable: false }),
        true,
      ),
    })
    expect(s).toEqual({ status: 'failed', failure: { kind: 'busy' } })
    expect(composerReducer(s, { type: 'edit' })).toBe(s)
    expect(composerReducer(s, { type: 'submit', text: '帮我整理合同' }).status).toBe('sending')
  })

  it('失败分类：unavailable / 会话失效(not_found 且有会话) / 其他', () => {
    expect(sendFailureOf(new ApiError(503, { code: 'unavailable', message: 'x', retryable: false }), true)).toEqual({
      kind: 'unavailable',
    })
    expect(sendFailureOf(new ApiError(404, { code: 'not_found', message: 'x', retryable: false }), true)).toEqual({
      kind: 'stale',
    })
    const other = new ApiError(500, { code: 'internal', message: 'x', retryable: false })
    expect(sendFailureOf(new ApiError(404, { code: 'not_found', message: 'x', retryable: false }), false).kind).toBe(
      'other',
    )
    expect(sendFailureOf(other, true)).toEqual({ kind: 'other', error: other })
  })
})

describe('事件流状态（只在异常时提示，不显示事件序号）', () => {
  it('connecting/open/closed 不显示横幅；reconnecting 显示 "正在重新连接"；失败可重试时给重连按钮', () => {
    let s: StreamState = { status: 'idle' }
    s = streamReducer(s, { type: 'status', status: 'connecting' })
    expect(streamBanner(s)).toBeUndefined()
    s = streamReducer(s, { type: 'status', status: 'open' })
    expect(streamBanner(s)).toBeUndefined()
    s = streamReducer(s, { type: 'status', status: 'reconnecting' })
    expect(streamBanner(s)).toEqual({ key: 'reconnecting', action: false })
    s = streamReducer(s, {
      type: 'lost',
      error: new ApiError(0, { code: 'unavailable', message: 'x', retryable: true }),
    })
    expect(streamBanner(s)).toEqual({ key: 'lost', action: true })
    s = streamReducer(s, { type: 'status', status: 'closed' })
    expect(streamBanner(s)).toBeUndefined()
  })

  it('不可重试的错误（任务不存在等）显示业务原因、不给重连', () => {
    const s = streamReducer(
      { status: 'open' },
      { type: 'lost', error: new ApiError(404, { code: 'not_found', message: '任务不存在', retryable: false }) },
    )
    expect(streamBanner(s)).toEqual({ key: 'fatal', action: false })
  })
})

describe('页面上下文的显示（问助理抽屉）', () => {
  it('应用 · 对象 · 已选 N 条 / 当前记录 / 有筛选', () => {
    expect(
      contextChips(
        { app: 'crm', object: 'opportunity', selected: ['a', 'b'], filter: { field: 'stage' } },
        { appTitle: '客户管理', objectTitle: '商机' },
      ),
    ).toEqual([
      { key: 'app', params: { name: '客户管理' } },
      { key: 'object', params: { name: '商机' } },
      { key: 'selected', params: { count: 2 } },
      { key: 'filtered', params: {} },
    ])
    expect(contextChips({ app: 'crm', object: 'opportunity', recordId: 'r1' }, {})).toEqual([
      { key: 'app', params: { name: 'crm' } },
      { key: 'object', params: { name: 'opportunity' } },
      { key: 'record', params: {} },
    ])
  })
})

describe('文件辅助', () => {
  it('大小格式化', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(2048)).toBe('2 KB')
    expect(formatBytes(1536 * 1024)).toBe('1.5 MB')
  })
  it('预览类型：图片 / PDF / 文本类；其他不可预览', () => {
    expect(previewKind('image/png')).toBe('image')
    expect(previewKind('application/pdf')).toBe('pdf')
    expect(previewKind('text/csv')).toBe('text')
    expect(previewKind('application/json')).toBe('text')
    expect(previewKind('application/vnd.openxmlformats-officedocument.spreadsheetml.sheet')).toBeUndefined()
  })
  it('base64 解码为字节', () => {
    expect([...base64ToBytes('aGk=')]).toEqual([104, 105])
  })
})

describe('文案键覆盖（工作台新组件）', () => {
  it('ThreadView / Composer / 工作台页面用到的 assistantWorkbench.* 与 personalAssistant.* 键在中英文都存在', async () => {
    const { readFileSync } = await import('node:fs')
    // 首屏文案（i18n.ts）与页面文案（i18n.lazy.ts，ADR-215）合起来
    const { collectMessages } = await import('../registry.ts')
    const messages = collectMessages({
      eager: (await import('./i18n.ts')) as never,
      page: (await import('./i18n.lazy.ts')) as never,
    })
    const files = ['ThreadView.tsx', 'Composer.tsx', 'PersonalAssistantPage.tsx']
    const keys = new Set<string>()
    for (const f of files) {
      const src = readFileSync(new URL(f, import.meta.url), 'utf8')
      for (const m of src.matchAll(/t\('((?:assistantWorkbench|personalAssistant)\.[A-Za-z0-9_.]+)'/g))
        keys.add(m[1] as string)
    }
    expect(keys.size).toBeGreaterThan(20)
    const lookup = (root: unknown, path: string) =>
      path
        .split('.')
        .reduce<unknown>((o, k) => (o && typeof o === 'object' ? (o as Record<string, unknown>)[k] : undefined), root)
    const missing: string[] = []
    for (const lng of ['zh-CN', 'en-US'] as const) {
      for (const k of keys) if (lookup(messages[lng], k) === undefined) missing.push(`${lng}:${k}`)
    }
    expect(missing).toEqual([])
  })
})

describe('问助理的页面上下文', () => {
  it('contextFromPath：站点地址推出应用 / 对象 / 记录 / 视图；新建页不算记录；非站点为 undefined', () => {
    expect(contextFromPath('/a/crm')).toEqual({ app: 'crm' })
    expect(contextFromPath('/a/crm/objects/opportunity')).toEqual({ app: 'crm', object: 'opportunity' })
    expect(contextFromPath('/a/crm/objects/opportunity/r1')).toEqual({
      app: 'crm',
      object: 'opportunity',
      recordId: 'r1',
    })
    expect(contextFromPath('/a/crm/objects/opportunity/new')).toEqual({ app: 'crm', object: 'opportunity' })
    expect(contextFromPath('/a/crm/views/pipeline')).toEqual({ app: 'crm', view: 'pipeline' })
    expect(contextFromPath('/assistant')).toBeUndefined()
  })

  it('excludeContext：去掉用户点了 "不带上" 的分段；去掉应用则整份不带', () => {
    const ctx = { app: 'crm', object: 'opportunity', selected: ['1'], filter: { a: 1 }, recordId: 'r1' }
    expect(excludeContext(ctx, new Set(['selected', 'filtered']))).toEqual({
      app: 'crm',
      object: 'opportunity',
      recordId: 'r1',
    })
    expect(excludeContext(ctx, new Set(['object']))).toEqual({ app: 'crm' })
    expect(excludeContext(ctx, new Set(['app']))).toBeUndefined()
  })

  it('siteExamplesKind：记录页 / 列表页 / 应用首页', () => {
    expect(siteExamplesKind({ app: 'crm', object: 'o', recordId: 'r' })).toBe('record')
    expect(siteExamplesKind({ app: 'crm', object: 'o' })).toBe('list')
    expect(siteExamplesKind({ app: 'crm', view: 'v' })).toBe('list')
    expect(siteExamplesKind(undefined)).toBe('home')
  })
})

describe('工作区用量（platform.runtime.mine）', () => {
  it('未启用 → 业务说明；已满 / 将满（≥ 90%）/ 正常；上限为 0 时不算百分比', () => {
    expect(
      workspaceUsage({
        enabled: false,
        reason: '管理员尚未开启',
        workspace: { usedMB: 0, limitMB: 0, full: false },
        runtimes: [],
      }),
    ).toEqual({
      kind: 'disabled',
      reason: '管理员尚未开启',
    })
    expect(
      workspaceUsage({ enabled: true, workspace: { usedMB: 1024, limitMB: 1024, full: true }, runtimes: [] }),
    ).toMatchObject({ kind: 'full', percent: 100 })
    expect(
      workspaceUsage({ enabled: true, workspace: { usedMB: 950, limitMB: 1000, full: false }, runtimes: [] }),
    ).toMatchObject({ kind: 'near', percent: 95 })
    expect(
      workspaceUsage({ enabled: true, workspace: { usedMB: 12.4, limitMB: 1000, full: false }, runtimes: [] }),
    ).toEqual({
      kind: 'ok',
      usedMB: 12,
      limitMB: 1000,
      percent: 1,
    })
    expect(
      workspaceUsage({ enabled: true, workspace: { usedMB: 5, limitMB: 0, full: false }, runtimes: [] }),
    ).toMatchObject({ kind: 'ok', percent: 0 })
  })

  it('本人生效的 CPU 与内存（ADR-462）：换算为核与 GB；旧后端没有 limits 时不带', () => {
    expect(
      workspaceUsage({
        enabled: true,
        workspace: { usedMB: 1, limitMB: 4096, full: false },
        limits: { cpuMillis: 1500, memoryMB: 2048, workspaceMB: 4096 },
        runtimes: [],
      }),
    ).toMatchObject({ kind: 'ok', cpuCores: 1.5, memoryMB: 2048 })
    expect(
      workspaceUsage({ enabled: true, workspace: { usedMB: 1, limitMB: 4096, full: false }, runtimes: [] }),
    ).not.toHaveProperty('cpuCores')
  })
})

describe('删除会话的冲突', () => {
  it('conflict 的 details.activeTaskIds → 未结束任务列表；其他错误为 undefined', () => {
    const e = new ApiError(409, {
      code: 'conflict',
      message: '有未结束的任务',
      retryable: false,
      details: { activeTaskIds: ['t1', 't2', 3] },
    })
    expect(activeTaskIdsOf(e)).toEqual(['t1', 't2'])
    expect(activeTaskIdsOf(new ApiError(404, { code: 'not_found', message: 'x', retryable: false }))).toBeUndefined()
    expect(activeTaskIdsOf(new Error('x'))).toBeUndefined()
  })
})
