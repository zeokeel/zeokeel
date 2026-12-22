import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, assistantThread } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ProcessGroupView } from './ProcessGroup.tsx'
import type { ChatEntry } from './personalAssistant.ts'
import { StepTitle } from './StepTimeline.tsx'

// 工具名按界面语言显示（ADR-503）：后端标题就是工具名（write_file）时换成业务名；界面不是中文、后端标题是中文时
// 换成该语言的业务名；两步之间（模型在想下一步）这一行写出刚完成的步骤。

type ProcessGroup = assistantThread.ProcessGroup
const { appendUserMessage, applyAgentEvent, groupProcess, initialConversationState } = assistantThread

const never = { call: () => new Promise(() => {}) } as never
const html = (node: React.ReactNode, lng = 'zh-CN') =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
    lng,
  )
const tool = (capabilityId: string, title?: string): ChatEntry =>
  ({
    id: 'e1',
    kind: 'tool',
    taskId: 't1',
    callId: 'c1',
    toolStatus: 'started',
    capabilityId,
    ...(title ? { title } : {}),
  }) as ChatEntry

describe('工具名按界面语言显示', () => {
  it('中文界面：标题就是工具名时换成业务名；后端给了中文标题就用它', async () => {
    expect(await html(<StepTitle entry={tool('write_file', 'write_file')} />)).toContain('写入文件')
    expect(await html(<StepTitle entry={tool('kb_search')} />)).toContain('搜索知识库')
    expect(await html(<StepTitle entry={tool('write_file', '写入 长文本测试.md')} />)).toContain('写入 长文本测试.md')
  })
  it('英文界面：中文标题换成英文业务名；应用能力的业务名与模型写的英文原样', async () => {
    const h = await html(<StepTitle entry={tool('write_file', '写入 长文本测试.md')} />, 'en-US')
    expect(h).toContain('Write a file')
    expect(h).not.toContain('写入')
    expect(await html(<StepTitle entry={tool('browser_open', 'Open the pricing page')} />, 'en-US')).toContain(
      'Open the pricing page',
    )
    expect(await html(<StepTitle entry={tool('update_plan', '更新计划')} />, 'en-US')).toContain('Update the plan')
  })
})

describe('两步之间写出刚完成的步骤', () => {
  const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
    taskId: 't1',
    seq,
    at: `2026-12-22T09:00:0${seq}Z`,
    type,
    payload,
  })
  const s = [
    ev(1, 'state_change', { to: 'running' }),
    ev(2, 'tool_started', { callId: 'c1', capabilityId: 'write_file', title: 'write_file' }),
    ev(3, 'tool_result', { callId: 'c1', capabilityId: 'write_file', ok: true }),
  ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '写个文件'))
  const group = groupProcess(s.entries).find((i): i is ProcessGroup => i.kind === 'process') as ProcessGroup
  it('中文', async () => {
    const h = await html(<ProcessGroupView group={group} taskState="running" />)
    expect(h).toContain('正在想下一步… · 刚完成：写入文件')
  })
  it('英文', async () => {
    const h = await html(<ProcessGroupView group={group} taskState="running" />, 'en-US')
    expect(h).toContain('just did: Write a file')
  })
})
