import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { AppItemV2 } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { APPS_QUERY_KEY } from '../../shared/apps.ts'
import { renderHtml } from '../../shared/testing.tsx'
import type { ChatEntry } from './personalAssistant.ts'
import { CommandOutput, PlanCard, StepGroup } from './StepTimeline.tsx'

// 步骤时间线与计划卡（第 21.3.4.3、21.3.4.4 节，ADR-327～330）

const never = { call: () => new Promise(() => {}) } as never
function wrap(node: React.ReactNode) {
  const qc = new QueryClient()
  qc.setQueryData(APPS_QUERY_KEY, [
    { key: 'crm', name: '客户关系管理', hasDraft: false, myAccess: { prod: true } } as unknown as AppItemV2,
    { key: 'hr', name: '人事', hasDraft: false, myAccess: { prod: true } } as unknown as AppItemV2,
  ])
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}
const tool = (id: string, over: Partial<ChatEntry> = {}): ChatEntry => ({
  id,
  kind: 'tool',
  taskId: 't1',
  callId: id,
  toolStatus: 'ok',
  ...over,
})
const html = (node: React.ReactNode) => renderHtml(wrap(node))

describe('步骤摘要以任务状态为准（B1）', () => {
  const steps = [tool('a', { title: '查询客户', capabilityId: 'crm.customer.query' }), tool('b')]
  it('任务还在运行、组内步骤都已结束：按步骤自身结果显示已完成，不再一直 "正在处理"（B5，ADR-367）', async () => {
    const h = await html(<StepGroup steps={steps} taskState="running" />)
    expect(h).toContain('已完成 2 步')
    expect(h).toContain('data-status="done"')
    expect(h).not.toContain('正在处理')
  })
  it('任务完成才显示已完成', async () => {
    expect(await html(<StepGroup steps={steps} taskState="done" />)).toContain('已完成 2 步')
  })
  it('进行中步骤：正在〈步骤〉', async () => {
    const h = await html(
      <StepGroup steps={[tool('a', { toolStatus: 'started', title: '查询客户' })]} taskState="running" />,
    )
    expect(h).toContain('正在查询客户 · 已执行 1 步')
  })
})

describe('单步行业务化（P3、P4）', () => {
  it('界面元数据换成应用名的页面结构，合并同类，不出现能力 ID 与彩色状态标签', async () => {
    const h = await html(
      <StepGroup
        defaultOpen
        taskState="done"
        steps={[
          tool('1', { capabilityId: 'crm.ui.manifest', title: '界面元数据' }),
          tool('2', { capabilityId: 'hr.ui.manifest', title: '界面元数据' }),
          tool('2b', { capabilityId: 'it.ui.manifest', title: '界面元数据' }),
          tool('3', { capabilityId: 'search_capabilities', title: '查找可用操作', query: '客户' }),
        ]}
      />,
    )
    expect(h).toContain('查看了 3 个应用的页面结构')
    expect(h).toContain('查找可做的操作：客户')
    expect(h).not.toContain('界面元数据')
    expect(h).not.toContain('crm.ui.manifest')
    expect(h).not.toContain('search_capabilities')
    expect(h).not.toContain('ant-tag')
  })

  it('应用能力标题后附应用名', async () => {
    const h = await html(
      <StepGroup
        defaultOpen
        taskState="done"
        steps={[tool('1', { capabilityId: 'crm.customer.query', title: '查询客户' })]}
      />,
    )
    expect(h).toContain('查询客户')
    expect(h).toContain('客户关系管理')
  })

  it('命令步骤：标题是业务概括（不显示命令原文），展开后终端块显示命令与输出前 8 行和 "展开全部"', async () => {
    const stdout = Array.from({ length: 12 }, (_, i) => `line${i + 1}`).join('\n')
    const e = tool('1', {
      capabilityId: 'bash',
      title: '执行命令',
      command: 'free -m',
      output: { stdout, exitCode: 0 },
    })
    const h = await html(<StepGroup defaultOpen taskState="done" steps={[e]} />)
    expect(h).toContain('查看电脑的资源情况')
    expect(h).not.toContain('free -m')
    const out = await html(<CommandOutput entry={e} />)
    expect(out).toContain('data-zk="step-command"')
    expect(out).toContain('$ free -m')
    expect(out).toContain('line8')
    expect(out).not.toContain('line9')
    expect(out).toContain('展开全部（共 12 行）')
  })

  it('命令失败：退出码红字；输出被截断时说明并给出完整输出路径', async () => {
    const e = tool('1', {
      capabilityId: 'bash',
      toolStatus: 'error',
      command: 'no-such',
      output: { stderr: 'not found', exitCode: 127, truncated: true, fullOutput: 'outputs/x.txt' },
    })
    const out = await html(<CommandOutput entry={e} />)
    expect(out).toContain('退出码 127')
    expect(out).toContain('not found')
    expect(out).toContain('outputs/x.txt')
  })

  it('任务被停止后仍在进行的步骤显示已中断', async () => {
    const h = await html(
      <StepGroup defaultOpen taskState="cancelled" steps={[tool('1', { toolStatus: 'started', title: '查询客户' })]} />,
    )
    expect(h).toContain('已中断')
    expect(h).toContain('data-step-state="stopped"')
  })
})

describe('文件与网页详情直接可展开（自带折叠，不需要再点一次步骤）', () => {
  it('文件改动差异的折叠块直接出现在步骤下', async () => {
    const h = await html(
      <StepGroup
        defaultOpen
        taskState="done"
        steps={[
          tool('1', {
            capabilityId: 'edit_file',
            file: { op: 'edit', name: 'a.md', added: 1, removed: 0, diff: '+新' },
          }),
        ]}
      />,
    )
    expect(h).toContain('data-zk="chat-file-diff"')
  })
})

describe('计划卡（ADR-328）', () => {
  const plan = {
    items: [
      { title: '查看内存', status: 'done' as const },
      { title: '整理结论', status: 'in_progress' as const },
      { title: '发给我', status: 'pending' as const },
    ],
  }
  it('进行中默认展开：进度 x/y 与各项状态', async () => {
    const h = await html(<PlanCard plan={plan} active />)
    expect(h).toContain('计划')
    expect(h).toContain('已完成 1/3')
    expect(h).toContain('整理结论')
    expect(h).toContain('data-item-status="in_progress"')
  })
  it('任务结束后默认折叠，只显示进度', async () => {
    const h = await html(<PlanCard plan={plan} active={false} />)
    expect(h).toContain('已完成 1/3')
    expect(h).not.toContain('整理结论')
  })
  it('空计划不显示', async () => {
    expect(await html(<PlanCard plan={{ items: [] }} active />)).toBe('')
  })
  it('任务已结束但计划没有全部标为完成：如实显示进度并说明（issue #4）', async () => {
    const h = await html(<PlanCard plan={plan} active={false} />)
    expect(h).toContain('任务已结束，助理没有把所有步骤标为完成')
    const done = { items: plan.items.map((it) => ({ ...it, status: 'done' as const })) }
    expect(await html(<PlanCard plan={done} active={false} />)).not.toContain('任务已结束')
    expect(await html(<PlanCard plan={plan} active />)).not.toContain('任务已结束')
  })
})
