import type { assistantThread } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import type { ChatEntry } from './personalAssistant.ts'
import {
  ConversationWorkDock,
  latestDockTask,
  PlanDock,
  SubtaskList,
  WorkChip,
  WorkDock,
  WorkPanel,
} from './WorkDock.tsx'

// 输入框上方的固定栏（ADR-501）：计划与子任务 / 后台命令不再混在对话流里。
const plan: assistantThread.ThreadPlan = {
  items: [
    { title: '设计任务', status: 'done' },
    { title: '并行派出子代理', status: 'in_progress' },
    { title: '汇总结论', status: 'pending' },
  ],
}

describe('计划栏', () => {
  it('默认折叠：显示进度与当前步骤，不列出全部步骤', async () => {
    const html = await renderHtml(<PlanDock plan={plan} active />)
    expect(html).toContain('data-zk="dock-plan"')
    expect(html).toContain('已完成 1/3')
    expect(html).toContain('并行派出子代理')
    expect(html).not.toContain('汇总结论')
    expect(html).toContain('aria-expanded="false"')
  })
  it('空计划不渲染', async () => {
    expect(await renderHtml(<PlanDock plan={{ items: [] }} active />)).toBe('')
  })
})

describe('子任务列表', () => {
  const subtasks = [
    { id: 'a', title: '调研外部资讯', state: 'done', summary: '今日要闻 3 条' },
    { id: 'b', title: '盘点业务应用', state: 'running' },
    { id: 'c', title: '扫描工作区', state: 'failed', summary: '没有权限' },
  ]
  it('每个子任务一行：标题、状态、结论与查看过程链接', async () => {
    const html = await renderHtml(<SubtaskList subtasks={subtasks} />)
    expect(html).toContain('data-zk="chat-subtasks"')
    expect(html.match(/data-zk="chat-subtask"/g)?.length).toBe(3)
    expect(html).toContain('调研外部资讯')
    expect(html).toContain('今日要闻 3 条')
    expect(html).toContain('进行中')
    expect(html).toContain('/assistant/tasks/b')
  })
  const jobs = [{ execId: 'x', command: 'npm test', wait: false, status: 'running', startedAt: '', deadlineAt: '' }]
  it('顶栏按钮汇总子任务与后台命令的数量和进行中的个数', async () => {
    const html = await renderHtml(<WorkChip subtasks={subtasks} jobs={jobs} onOpen={() => {}} />)
    expect(html).toContain('data-action="assistant-open-work"')
    expect(html).toContain('子任务 3')
    expect(html).toContain('后台命令 1')
    expect(html).toContain('2 进行中')
    expect(await renderHtml(<WorkChip subtasks={[]} jobs={[]} onOpen={() => {}} />)).toBe('')
  })
  it('右侧面板分组列出子任务（含结论）与后台命令', async () => {
    const html = await renderHtml(<WorkPanel subtasks={subtasks} jobs={jobs} />)
    expect(html).toContain('data-zk="work-panel"')
    expect(html).toContain('今日要闻 3 条')
    expect(html).toContain('npm test')
  })
  it('输入框上方只放计划：没有计划时不渲染', async () => {
    expect(await renderHtml(<WorkDock plan={undefined} active />)).toBe('')
    expect(await renderHtml(<WorkDock plan={plan} active />)).toContain('data-zk="dock-plan"')
  })
})

describe('固定栏跟随最新任务', () => {
  const e = (x: Partial<ChatEntry>): ChatEntry => ({ id: x.id ?? 'e', kind: 'tool', taskId: 't1', ...x }) as ChatEntry
  it('取最后一个任务；计划取该任务的计划；派出过子任务时标记', () => {
    const entries = [
      e({ id: '1', kind: 'user', taskId: 't1' }),
      e({ id: '2', kind: 'plan', taskId: 't1', plan }),
      e({ id: '3', kind: 'user', taskId: 't2' }),
      e({ id: '4', kind: 'tool', taskId: 't2', capabilityId: 'spawn_subtasks' }),
    ]
    expect(latestDockTask(entries)).toEqual({ taskId: 't2', plan: undefined, spawned: true })
    expect(latestDockTask(entries.slice(0, 2))).toEqual({ taskId: 't1', plan, spawned: false })
    expect(latestDockTask([])).toBeUndefined()
  })
})

// issue #4：任务结束后输入框上方不再固定计划栏（第 21.3.4.4 节，ADR-501），对话流里留折叠的计划卡。
describe('任务结束后不显示计划栏', () => {
  const entries = [
    { id: '1', kind: 'user', taskId: 't1' },
    { id: '2', kind: 'plan', taskId: 't1', plan },
  ] as unknown as ChatEntry[]
  it('进行中显示，结束（完成 / 失败 / 取消）后不显示', async () => {
    expect(await renderHtml(<ConversationWorkDock entries={entries} tasks={{ t1: { state: 'running' } }} />)).toContain(
      'data-zk="dock-plan"',
    )
    for (const state of ['done', 'failed', 'cancelled'])
      expect(await renderHtml(<ConversationWorkDock entries={entries} tasks={{ t1: { state } }} />)).toBe('')
  })
})
