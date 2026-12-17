import { describe, expect, it } from 'vitest'
import { appendUserMessage, applyAgentEvent, type ChatEntry, initialConversationState } from './assistantThread.ts'
import {
  commandHead,
  countSteps,
  elapsedText,
  groupThread,
  mergeSteps,
  outputLines,
  parseThreadPlan,
  planProgress,
  stepElapsedMs,
  stepGroupSummary,
  stepLabel,
  stepState,
  withAppName,
} from './assistantThreadSteps.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const ev = (seq: number, type: string, payload: Record<string, unknown> = {}, at?: string): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: at ?? `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const start = () => appendUserMessage(initialConversationState(), 't1', '查一下内存')
const tool = (id: string, patch: Partial<ChatEntry> = {}): ChatEntry => ({
  id,
  kind: 'tool',
  taskId: 't1',
  callId: id,
  toolStatus: 'ok',
  ...patch,
})

describe('步骤事件归约（ADR-327～329）', () => {
  it('命令步骤带命令、输出、开始与结束时间；能力 ID 只用于归类', () => {
    let s = start()
    s = applyAgentEvent(
      s,
      ev(1, 'tool_started', { callId: 'c1', capabilityId: 'bash', title: '执行命令', command: 'free -m' }),
    )
    s = applyAgentEvent(
      s,
      ev(3, 'tool_result', {
        callId: 'c1',
        capabilityId: 'bash',
        ok: true,
        output: { stdout: 'Mem: 1\n', exitCode: 0, durationMs: 1800 },
      }),
    )
    const e = s.entries.find((x) => x.kind === 'tool') as ChatEntry
    expect(e).toMatchObject({
      capabilityId: 'bash',
      command: 'free -m',
      startedAt: '2026-12-16T09:00:01Z',
      endedAt: '2026-12-16T09:00:03Z',
      output: { stdout: 'Mem: 1\n', exitCode: 0, durationMs: 1800 },
    })
    expect(stepElapsedMs(e, Date.now())).toBe(2000)
  })

  it('查找操作带关键词', () => {
    const s = applyAgentEvent(
      start(),
      ev(1, 'tool_started', {
        callId: 'c1',
        capabilityId: 'search_capabilities',
        title: '查找可用操作',
        query: '客户',
      }),
    )
    expect(s.entries.at(-1)).toMatchObject({ query: '客户' })
  })

  it('update_plan 不是步骤：每个任务一张计划卡，出现在首次列计划的位置并原地刷新', () => {
    let s = start()
    s = applyAgentEvent(s, ev(1, 'tool_started', { callId: 'p1', capabilityId: 'update_plan', title: '更新计划' }))
    s = applyAgentEvent(
      s,
      ev(2, 'tool_result', {
        callId: 'p1',
        capabilityId: 'update_plan',
        ok: true,
        plan: {
          items: [
            { title: '查看内存', status: 'in_progress' },
            { title: '整理结论', status: 'pending' },
          ],
        },
      }),
    )
    s = applyAgentEvent(s, ev(3, 'tool_started', { callId: 'c1', capabilityId: 'bash', title: '执行命令' }))
    s = applyAgentEvent(s, ev(4, 'tool_started', { callId: 'p2', capabilityId: 'update_plan', title: '更新计划' }))
    s = applyAgentEvent(
      s,
      ev(5, 'tool_result', {
        callId: 'p2',
        capabilityId: 'update_plan',
        ok: true,
        plan: {
          items: [
            { title: '查看内存', status: 'done' },
            { title: '整理结论', status: 'in_progress' },
          ],
        },
      }),
    )
    expect(s.entries.map((e) => e.kind)).toEqual(['user', 'plan', 'tool'])
    const plan = s.entries[1] as ChatEntry
    expect(plan.id).toBe('plan:t1')
    expect(planProgress(plan.plan)).toMatchObject({ done: 1, total: 2, current: '整理结论', complete: false })
    expect(countSteps(s.entries)).toBe(1)
  })

  it('finish（提交结果）不作为步骤显示', () => {
    let s = start()
    s = applyAgentEvent(s, ev(1, 'tool_started', { callId: 'f', capabilityId: 'finish', title: '提交结果' }))
    s = applyAgentEvent(s, ev(2, 'tool_result', { callId: 'f', capabilityId: 'finish', ok: true }))
    expect(s.entries.filter((e) => e.kind === 'tool')).toHaveLength(0)
  })

  it('计划解析：不认识的状态与空标题丢弃；空清单合法', () => {
    expect(
      parseThreadPlan({
        items: [
          { title: 'a', status: 'doing' },
          { title: ' ', status: 'done' },
          { title: 'b', status: 'done' },
        ],
      }),
    ).toEqual({ items: [{ title: 'b', status: 'done' }] })
    expect(parseThreadPlan({ items: [] })).toEqual({ items: [] })
    expect(parseThreadPlan(null)).toBeUndefined()
    expect(planProgress({ items: [{ title: 'a', status: 'done' }] }).complete).toBe(true)
  })
})

describe('步骤摘要以任务状态为准（B1）', () => {
  const steps = [tool('a'), tool('b')]
  it('任务还在运行、组内步骤都已结束：按步骤自身结果显示已完成（B5，ADR-367 修订）', () => {
    expect(stepGroupSummary(steps, 'running').status).toBe('done')
    expect(stepGroupSummary(steps, 'queued').status).toBe('done')
  })
  it('有进行中的步骤：正在…', () => {
    const s = stepGroupSummary([tool('a'), tool('b', { toolStatus: 'started', title: '查询客户' })], 'running')
    expect(s.status).toBe('running')
    expect(s.current?.title).toBe('查询客户')
  })
  it('只有任务 done 才是已完成；等员工时不带对勾；失败优先', () => {
    expect(stepGroupSummary(steps, 'done').status).toBe('done')
    expect(stepGroupSummary(steps, 'waiting_user').status).toBe('done')
    expect(stepGroupSummary([tool('a', { toolStatus: 'pending' })], 'waiting_approval').status).toBe('waiting')
    expect(stepGroupSummary([tool('a', { toolStatus: 'error' }), tool('b')], 'done')).toMatchObject({
      status: 'failed',
      failed: 1,
      total: 2,
    })
  })
  it('任务取消 / 失败后仍未结束的步骤：已中断', () => {
    const s = [tool('a'), tool('b', { toolStatus: 'started' })]
    expect(stepGroupSummary(s, 'cancelled').status).toBe('stopped')
    expect(stepState(s[1] as ChatEntry, 'cancelled')).toBe('stopped')
    expect(stepState(s[1] as ChatEntry, 'running')).toBe('running')
  })
})

describe('业务化标题与同类合并（P3）', () => {
  it('界面元数据换成 "查看「应用」的页面结构"；查找操作带关键词；命令带第一行；不出现能力 ID', () => {
    expect(stepLabel(tool('a', { capabilityId: 'crm.ui.manifest', title: '界面元数据' }))).toEqual({
      key: 'assistantSteps.label.uiMeta',
      app: 'crm',
    })
    expect(stepLabel(tool('a', { capabilityId: 'search_capabilities', query: '客户' }))).toEqual({
      key: 'assistantSteps.label.lookupQuery',
      params: { query: '客户' },
    })
    expect(stepLabel(tool('a', { capabilityId: 'bash', command: '\n free -m\nuptime' }))).toEqual({
      key: 'assistantProcess.cmd.system',
    })
    // 认不出主程序时退回 "运行命令 + 第一行"
    expect(stepLabel(tool('a', { capabilityId: 'bash', command: '\n echo hi\ncd /tmp' }))).toEqual({
      key: 'assistantSteps.label.command',
      code: 'echo hi',
    })
    expect(stepLabel(tool('a', { capabilityId: 'crm.customer.query', title: '查询客户' }))).toEqual({ app: 'crm' })
    expect(stepLabel(tool('a', { capabilityId: 'platform.todo.list', title: '我的待办' }))).toEqual({})
  })

  it('应用名找不到时不外露应用键：页面结构改为通用说法，能力不附应用', () => {
    const ui = stepLabel(tool('a', { capabilityId: 'crm.ui.manifest' }))
    expect(withAppName(ui, '客户关系管理')).toEqual({
      key: 'assistantSteps.label.uiMeta',
      params: { app: '客户关系管理' },
    })
    expect(withAppName(ui, undefined)).toEqual({ key: 'assistantSteps.label.uiMetaGeneric', params: {} })
    const cap = stepLabel(tool('a', { capabilityId: 'crm.customer.query', title: '查询客户' }))
    expect(withAppName(cap, '客户关系管理')).toEqual({ params: {}, appName: '客户关系管理' })
    expect(withAppName(cap, undefined)).toEqual({ params: {} })
  })

  it('连续 3 条及以上同类且成功的才合并；失败的不合并；2 条照常逐条显示；同一能力合并为 ×N', () => {
    const runs = mergeSteps([
      tool('1', { capabilityId: 'crm.ui.manifest' }),
      tool('2', { capabilityId: 'hr.ui.manifest' }),
      tool('2b', { capabilityId: 'it.ui.manifest' }),
      tool('3', { capabilityId: 'hr.ui.manifest', toolStatus: 'error' }),
      tool('4', { capabilityId: 'read_file', file: { op: 'read', name: 'a.csv' } }),
      tool('5', { capabilityId: 'read_file', file: { op: 'read', name: 'b.csv' } }),
      tool('6', { capabilityId: 'read_file', file: { op: 'read', name: 'c.csv' } }),
      tool('7', { capabilityId: 'crm.customer.query', title: '查询客户' }),
      tool('8', { capabilityId: 'crm.customer.query', title: '查询客户' }),
      tool('8b', { capabilityId: 'crm.customer.query', title: '查询客户' }),
      tool('9', { capabilityId: 'bash' }),
      tool('10', { capabilityId: 'bash' }),
    ])
    expect(runs.map((r) => r.entries.length)).toEqual([3, 1, 3, 3, 1, 1])
    expect(runs[0]?.merged).toEqual({ key: 'assistantSteps.merged.uiMeta', params: { count: 3 } })
    expect(runs[1]?.merged).toBeUndefined()
    expect(runs[2]?.merged).toEqual({ key: 'assistantSteps.merged.fileRead', params: { count: 3 } })
    expect(runs[3]?.merged).toEqual({ key: 'assistantSteps.merged.same', params: { title: '查询客户', count: 3 } })
    expect(runs[4]?.merged).toBeUndefined()
  })

  it('网络搜索与读取网页分开归类', () => {
    const runs = mergeSteps([
      tool('s1', { capabilityId: 'web_search' }),
      tool('s2', { capabilityId: 'web_search' }),
      tool('s3', { capabilityId: 'web_search' }),
      tool('f1', { capabilityId: 'web_fetch' }),
    ])
    expect(runs.map((r) => r.merged?.key)).toEqual(['assistantSteps.merged.webSearch', undefined])
  })

  it('分组：同一任务连续步骤一组，计划卡与需要处理的条目不并入', () => {
    const items = groupThread([
      { id: 'u', kind: 'user', taskId: 't1' },
      { id: 'p', kind: 'plan', taskId: 't1', plan: { items: [] } },
      tool('a'),
      tool('b'),
      tool('c', { browser: { connect: true } as ChatEntry['browser'] }),
    ])
    expect(items.map((i) => (i.kind === 'steps' ? `steps:${i.entries.length}` : i.entry.kind))).toEqual([
      'user',
      'plan',
      'steps:2',
      'tool',
    ])
  })

  it('用时与输出工具函数', () => {
    expect(elapsedText(3400)).toEqual({ key: 'assistantSteps.elapsed.seconds', params: { value: 3 } })
    expect(elapsedText(125_000)).toEqual({ key: 'assistantSteps.elapsed.minutes', params: { m: 2, s: 5 } })
    expect(outputLines('a\r\nb\n\n')).toEqual(['a', 'b'])
    expect(commandHead('x'.repeat(100), 10)).toBe(`${'x'.repeat(10)}…`)
    const running = tool('r', { toolStatus: 'started', startedAt: '2026-12-16T09:00:00Z' })
    expect(stepElapsedMs(running, Date.parse('2026-12-16T09:00:05Z'))).toBe(5000)
  })
})
