import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { AgentTaskEvent } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { APPS_QUERY_KEY } from '../../shared/apps.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { TaskTimeline } from './PersonalAssistantTaskParts.tsx'

// 任务详情时间线业务化（ADR-330，P10）与计数口径（B3）

const never = { call: () => new Promise(() => {}) } as never
const ev = (seq: number, sec: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: `2026-12-16T09:00:${String(sec).padStart(2, '0')}Z`,
  type,
  payload,
})
function render(events: AgentTaskEvent[], taskState = 'done') {
  const qc = new QueryClient()
  qc.setQueryData(APPS_QUERY_KEY, [])
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <TaskTimeline events={events} turns={[]} taskState={taskState} />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

const events = [
  ev(1, 0, 'state_change', { to: 'running' }),
  ev(2, 0, 'turn_started', { seq: 1 }),
  ev(3, 1, 'tool_result', {
    callId: 'p1',
    capabilityId: 'update_plan',
    ok: true,
    plan: {
      items: [
        { title: '查看内存', status: 'done' },
        { title: '整理结论', status: 'done' },
      ],
    },
  }),
  ev(4, 2, 'tool_started', { callId: 'c1', capabilityId: 'bash', title: '执行命令', command: 'free -m' }),
  ev(5, 4, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true, output: { stdout: 'Mem: 1', exitCode: 0 } }),
  ev(6, 5, 'turn_started', { seq: 2 }),
  ev(7, 6, 'tool_started', { callId: 'c2', capabilityId: 'crm.ui.manifest', title: '界面元数据' }),
  ev(8, 6, 'tool_result', { callId: 'c2', capabilityId: 'crm.ui.manifest', ok: true }),
  ev(9, 7, 'assistant_message', { text: '内存充足。' }),
  ev(10, 8, 'state_change', { to: 'done' }),
]

describe('任务详情时间线（P10）', () => {
  it('计划卡在上；步骤为业务化的展开列表；相对时间；不重复 "开始处理"、不出现能力 ID', async () => {
    const h = await render(events)
    expect(h).toContain('data-zk="chat-plan"')
    expect(h).toContain('已完成 2/2')
    expect(h).toContain('查看电脑的资源情况')
    expect(h).toContain('查看应用的页面结构')
    expect(h).not.toContain('界面元数据')
    expect(h).not.toContain('crm.ui.manifest')
    expect(h).toContain('+2 秒')
    expect((h.match(/开始处理/g) ?? []).length).toBeLessThanOrEqual(1)
    expect(h).toContain('内存充足。')
    expect(h.indexOf('data-zk="chat-plan"')).toBeLessThan(h.indexOf('查看电脑的资源情况'))
  })

  it('最终回答按 Markdown 渲染，不显示原文（B13，ADR-367）', async () => {
    const md = [
      ...events.slice(0, 8),
      ev(9, 7, 'assistant_message', { text: '## 结论\n\n**内存充足**，共 `1` 项' }),
      events[9] as AgentTaskEvent,
    ]
    const h = await render(md)
    expect(h).toContain('<strong>内存充足</strong>')
    expect(h).toMatch(/<h3[^>]*>结论<\/h3>/)
    expect(h).not.toContain('**内存充足**')
    expect(h).not.toContain('## 结论')
  })

  it('任务失败：给出业务原因', async () => {
    const h = await render(
      [...events.slice(0, 5), ev(11, 9, 'state_change', { to: 'failed', error: { message: '模型调用失败' } })],
      'failed',
    )
    expect(h).toContain('模型调用失败')
  })

  it('没有事件时提示为空', async () => {
    expect(await render([], 'queued')).toContain('还没有时间线记录')
  })
})
