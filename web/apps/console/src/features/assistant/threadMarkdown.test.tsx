import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './personalAssistant.ts'
import { ThreadEntries } from './ThreadView.tsx'

// 助理回答与任务结果按受限 Markdown 渲染（第 21.3.4 节，ADR-267）
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: `2026-12-14T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})

const entries = (state: ConversationState) =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>
        <ThreadEntries chat={state} onAnswered={() => {}} onRetry={() => {}} />
      </RendererProvider>
    </QueryClientProvider>,
  )

const MD = '## 本周商机\n\n- **华东**：3 条\n- 详情见 [商机列表](/a/crm/objects/opportunity)\n\n```sql\nselect 1\n```'

describe('ThreadEntries Markdown 渲染', () => {
  it('助理回复（流式）：渲染 Markdown，光标接在末尾', async () => {
    const s = [ev(1, 'assistant_delta', { turnSeq: 1, delta: '## 本周商机\n\n共 **3** 条' })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '看看商机'),
    )
    const html = await entries(s)
    expect(html).toMatch(/data-zk="chat-assistant"[^>]*>.*data-zk="markdown"/s)
    expect(html).toMatch(/<h3[^>]*>本周商机<\/h3>/)
    expect(html).toContain('<strong>3</strong>')
    expect(html).toMatch(/条<span data-zk="chat-assistant-caret"/)
  })

  it('完整回复：列表、站内链接、代码块', async () => {
    const s = [ev(1, 'assistant_message', { seq: 1, text: MD })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '看看商机'),
    )
    const html = await entries(s)
    expect(html).toContain('<strong>华东</strong>')
    expect(html).toMatch(/<a[^>]*href="\/a\/crm\/objects\/opportunity"[^>]*>商机列表<\/a>/)
    expect(html).toContain('data-zk="md-code"')
    expect(html).not.toContain('## 本周商机')
  })

  it('回复引用的来源在回答顶部以「有 N 个来源」提示', async () => {
    const s = [
      ev(1, 'assistant_message', {
        seq: 1,
        text: '结论',
        citations: [
          { title: '来源 A', url: 'https://a.example/x' },
          { title: '来源 B', url: 'https://b.example/y' },
        ],
      }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '查一下'))
    const html = await entries(s)
    expect(html).toContain('data-zk="chat-citations"')
    expect(html).toContain('有 2 个来源')
    expect(html.indexOf('chat-citations')).toBeLessThan(html.indexOf('data-zk="markdown"'))
  })

  it('任务结果：渲染 Markdown，HTML 按文字', async () => {
    const s = [
      ev(11, 'state_change', { to: 'done', result: { summary: '已完成 **12** 份 <script>x</script>' } }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '整理合同'))
    const html = await entries(s)
    expect(html).toMatch(/data-zk="chat-result"[^>]*>.*data-zk="markdown"/s)
    expect(html).toContain('data-zk="chat-result-label"')
    expect(html).toContain('任务结果')
    expect(html).toContain('<strong>12</strong>')
    expect(html).not.toContain('<script>')
  })
})
