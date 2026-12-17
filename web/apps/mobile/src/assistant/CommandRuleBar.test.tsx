import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { CommandRuleBar, commandRuleKey } from './CommandRuleBar.tsx'
import { lastTaskEntryIndex } from './focusTask.ts'

const wrap = (qc: QueryClient, node: React.ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

// 移动端对等补齐（ADR-290）
describe('会话级命令许可：移动端可撤销', () => {
  it('本对话已允许直接执行命令：一行说明 + 撤销', async () => {
    const qc = new QueryClient()
    qc.setQueryData(commandRuleKey('c1'), true)
    const html = await renderHtml(wrap(qc, <CommandRuleBar conversationId="c1" />))
    expect(html).toContain('data-zk="m-command-rule"')
    expect(html).toContain('本对话已允许助理直接执行命令')
    expect(html).toContain('data-action="m-command-rule-revoke"')
  })

  it('没有许可或新对话时不显示', async () => {
    const qc = new QueryClient()
    qc.setQueryData(commandRuleKey('c2'), false)
    expect(await renderHtml(wrap(qc, <CommandRuleBar conversationId="c2" />))).not.toContain('m-command-rule')
    expect(await renderHtml(wrap(qc, <CommandRuleBar conversationId={undefined} />))).not.toContain('m-command-rule')
  })
})

describe('通知直达任务卡片（?task=）', () => {
  it('定位到该任务的最后一个区块；不在已加载消息中时为 -1', () => {
    const entries = [{ taskId: 't1' }, { taskId: 't2' }, { taskId: 't1' }, { taskId: 't3' }]
    expect(lastTaskEntryIndex(entries, 't1')).toBe(2)
    expect(lastTaskEntryIndex(entries, 't3')).toBe(3)
    expect(lastTaskEntryIndex(entries, 'tx')).toBe(-1)
    expect(lastTaskEntryIndex(entries, '')).toBe(-1)
  })
})
