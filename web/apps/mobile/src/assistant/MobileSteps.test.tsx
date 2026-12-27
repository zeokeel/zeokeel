import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { assistantThread } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobilePlanCard, MobileStepGroup } from './MobileSteps.tsx'

// 手机端步骤折叠与计划卡（ADR-330，修 B4）

type ChatEntry = assistantThread.ChatEntry
const never = { call: () => new Promise(() => {}) } as never
function wrap(node: React.ReactNode) {
  const qc = new QueryClient()
  qc.setQueryData(['platform.app.list'], [{ key: 'crm', name: '客户关系管理' }])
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
const many = Array.from({ length: 10 }, (_, i) =>
  tool(`u${i}`, { capabilityId: 'crm.ui.manifest', title: '界面元数据' }),
)

describe('手机端步骤折叠（B4）', () => {
  it('连续步骤折叠为一行摘要，不逐条平铺；组内都已结束时按步骤结果显示已完成（B5，ADR-367）', async () => {
    const h = await renderHtml(wrap(<MobileStepGroup steps={many} taskState="running" />))
    expect(h).toContain('data-zk="m-chat-steps"')
    expect(h).toContain('已完成 10 步')
    expect(h).not.toContain('正在处理')
    expect(h).not.toContain('界面元数据')
  })

  it('展开后合并同类、业务化标题，命令显示命令与输出', async () => {
    const h = await renderHtml(
      wrap(
        <MobileStepGroup
          defaultOpen
          taskState="done"
          steps={[
            ...many,
            tool('b', {
              capabilityId: 'bash',
              command: 'free -m',
              output: { stdout: Array.from({ length: 12 }, (_, i) => `l${i + 1}`).join('\n'), exitCode: 0 },
            }),
          ]}
        />,
      ),
    )
    expect(h).toContain('已完成 11 步')
    expect(h).toContain('查看了 10 个应用的页面结构')
    expect(h).toContain('查看电脑的资源情况')
    expect(h).toContain('$ free -m')
    expect(h).toContain('l8')
    expect(h).not.toContain('l9<')
    expect(h).not.toContain('crm.ui.manifest')
  })
})

describe('手机端计划卡（ADR-328）', () => {
  it('进度与各项', async () => {
    const h = await renderHtml(
      <MobilePlanCard
        active
        plan={{
          items: [
            { title: '查看内存', status: 'done' },
            { title: '整理结论', status: 'in_progress' },
          ],
        }}
      />,
    )
    expect(h).toContain('已完成 1/2')
    expect(h).toContain('整理结论')
    expect(await renderHtml(<MobilePlanCard active plan={{ items: [] }} />)).toBe('')
  })
  it('任务已结束但计划没有全部标为完成时说明（issue #4）', async () => {
    const plan = { items: [{ title: '查看内存', status: 'pending' as const }] }
    expect(await renderHtml(<MobilePlanCard active={false} plan={plan} />)).toContain(
      '任务已结束，助理没有把所有步骤标为完成',
    )
    expect(await renderHtml(<MobilePlanCard active plan={plan} />)).not.toContain('任务已结束')
  })
})
