import type { AgentTaskDetail } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { TaskRelations, TaskSubtasks } from './TaskSubtasks.tsx'

// 多智能体（ADR-469）：任务详情列出派出的子任务、状态与结论。
describe('子任务列表', () => {
  it('列出标题、状态与已结束子任务的结论；没有子任务时不渲染', async () => {
    const html = await renderHtml(
      <TaskSubtasks
        subtasks={[
          { id: 'a', title: '查 A', state: 'done', summary: 'A 公司回款 120 万' },
          { id: 'b', title: '查 B', state: 'running' },
        ]}
      />,
    )
    expect(html).toContain('子任务')
    expect(html).toContain('查 A')
    expect(html).toContain('A 公司回款 120 万')
    expect(html).toContain('查 B')
    expect(await renderHtml(<TaskSubtasks subtasks={[]} />)).toBe('')
  })
})

// 任务卡（ADR-481）：spawn_task 派出关系、后台命令运行状态、wait_until 定时等待、撤销授权。
describe('任务卡的派出关系、后台命令与定时等待', () => {
  const base: AgentTaskDetail = {
    id: 't1',
    conversationId: 'c1',
    goal: '整理回款',
    state: 'running',
    origin: 'user_directive',
    createdAt: '2026-12-19T01:00:00Z',
    updatedAt: '2026-12-19T01:00:00Z',
    turns: [],
    artifacts: null,
    egress: [],
  }

  it('派出方链接、派出的后台任务与状态', async () => {
    const html = await renderHtml(
      <TaskRelations
        detail={{
          ...base,
          spawnedBy: 'p1',
          spawnedTasks: [{ id: 's1', title: '整理上周回款', state: 'queued' }],
        }}
      />,
    )
    expect(html).toContain('data-zk="task-spawned-by"')
    expect(html).toContain('href="/assistant/tasks/p1"')
    expect(html).toContain('data-zk="task-spawned"')
    expect(html).toContain('整理上周回款')
    expect(html).toContain('href="/assistant/tasks/s1"')
  })

  it('后台命令：命令、说明与运行状态；定时等待显示到点时间', async () => {
    const html = await renderHtml(
      <TaskRelations
        detail={{
          ...base,
          state: 'waiting_external',
          waitingFor: { type: 'external', id: 'timer', expiresAt: '2026-12-20T01:00:00Z' },
          shellJobs: [
            {
              execId: 'e1',
              command: 'make test',
              description: '跑测试',
              wait: true,
              status: 'running',
              startedAt: '2026-12-19T01:00:00Z',
              deadlineAt: '2026-12-19T01:30:00Z',
            },
            {
              execId: 'e2',
              command: 'ls',
              wait: false,
              status: 'killed',
              startedAt: '2026-12-19T01:00:00Z',
              deadlineAt: '2026-12-19T01:30:00Z',
              endedAt: '2026-12-19T01:01:00Z',
            },
          ],
        }}
      />,
    )
    expect(html).toContain('data-zk="task-timer-wait"')
    expect(html).toContain('定时等待')
    expect(html).toContain('2026')
    expect(html).toContain('data-zk="task-shell-jobs"')
    expect(html).toContain('make test')
    expect(html).toContain('跑测试')
    expect(html).toContain('data-status="running"')
    expect(html).toContain('data-status="killed"')
  })

  it('等待后台命令结束时给出提示', async () => {
    const html = await renderHtml(
      <TaskRelations
        detail={{
          ...base,
          state: 'waiting_external',
          waitingFor: { type: 'external', id: 'shell:e1', expiresAt: '2026-12-19T02:00:00Z' },
        }}
      />,
    )
    expect(html).toContain('data-zk="task-shell-wait"')
  })

  it('员工指令任务有有效授权且未结束时显示 "撤销授权"；已撤销、已结束或没有授权时不显示', async () => {
    const grant = { active: true, expiresAt: '2026-12-20T01:00:00Z' }
    const on = await renderHtml(<TaskRelations detail={{ ...base, grant }} onRevoke={async () => {}} />)
    expect(on).toContain('data-action="task-grant-revoke"')
    expect(on).toContain('撤销授权')
    const revoked = await renderHtml(
      <TaskRelations
        detail={{ ...base, grant: { ...grant, active: false, revokedAt: '2026-12-19T02:00:00Z' } }}
        onRevoke={async () => {}}
      />,
    )
    expect(revoked).not.toContain('data-action="task-grant-revoke"')
    expect(revoked).toContain('data-zk="task-grant-revoked"')
    const done = await renderHtml(
      <TaskRelations detail={{ ...base, state: 'done', grant }} onRevoke={async () => {}} />,
    )
    expect(done).not.toContain('data-action="task-grant-revoke"')
    expect(await renderHtml(<TaskRelations detail={{ ...base }} />)).toBe('')
  })
})
