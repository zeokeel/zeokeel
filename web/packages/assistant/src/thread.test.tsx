import type { AssistantApi, DslProposal } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  AssistantActionsProvider,
  AssistantThread,
  ProposalPartView,
  QuestionPartView,
  ThreadStateProvider,
  ToolPartView,
} from './AssistantThread.tsx'
import { createAssistantStore, type MessageView } from './store.ts'
import { renderHtml, withState } from './testing.tsx'

const api = {} as AssistantApi
const proposal: DslProposal = {
  id: 'c:1',
  summary: '新增行业字段',
  baseContentHash: 'h0',
  candidateHash: 'h',
  items: [
    {
      id: 'Object/customer',
      kind: 'Object',
      name: 'customer',
      title: '客户',
      group: 'model',
      change: 'modified',
      before: 'a',
      after: 'b',
      requires: [],
    },
  ],
  validation: { errors: [], warnings: [] },
  plan: null,
  fixRounds: 0,
  publishCapability: 'crm.dsl.publish',
}

describe('AssistantThread', () => {
  it('空会话显示欢迎语与输入框', async () => {
    const store = createAssistantStore(api, 'crm')
    const html = await renderHtml(<AssistantThread store={store} />)
    expect(html).toContain('我可以帮你修改应用的配置')
    expect(html).toContain('textarea')
    expect(html).toContain('描述你想怎样修改这个应用')
  })

  it('宿主可替换欢迎语与输入框提示（数据问答）', async () => {
    const store = createAssistantStore(api, 'crm', { mode: 'data' })
    const html = await renderHtml(
      <AssistantThread store={store} welcome="问我本应用的数据" placeholder="例如：上月签了多少合同" />,
    )
    expect(html).toContain('问我本应用的数据')
    expect(html).toContain('例如：上月签了多少合同')
    expect(html).not.toContain('我可以帮你修改应用的配置')
  })

  it('宿主可提供引导性的空对话内容（AI 构建页，ADR-134）', async () => {
    const store = createAssistantStore(api, 'crm')
    const html = await renderHtml(<AssistantThread store={store} empty={<div data-zk="build-empty">试试这样说</div>} />)
    expect(html).toContain('data-zk="build-empty"')
    expect(html).not.toContain('我可以帮你修改应用的配置')
  })

  it('回答中的 Markdown 表格渲染为表格（第 14.10 节）', async () => {
    const store = withState(createAssistantStore(api, 'crm'), {
      messages: [
        {
          id: 'a1',
          role: 'assistant',
          createdAt: 'z',
          status: 'complete',
          parts: [{ type: 'text', text: '按区域统计：\n\n| 区域 | 合同数 |\n| --- | ---: |\n| 华东区 | 3 |' }],
        },
      ],
    })
    const html = await renderHtml(<AssistantThread store={store} />)
    expect(html).toContain('按区域统计：')
    expect(html).toContain('<table')
    expect(html).toContain('华东区')
    expect(html).not.toContain('| 华东区 |')
  })

  it('回答按受限 Markdown 渲染：标题、粗体、代码块；HTML 按文字（ADR-267）', async () => {
    const store = withState(createAssistantStore(api, 'crm'), {
      messages: [
        {
          id: 'a1',
          role: 'assistant',
          createdAt: 'z',
          status: 'complete',
          parts: [
            { type: 'text', text: '## 修改说明\n\n新增 **行业** 字段：\n\n```yaml\nindustry: string\n```\n\n<b>x</b>' },
          ],
        },
      ],
    })
    const html = await renderHtml(<AssistantThread store={store} />)
    expect(html).toContain('data-zk="markdown"')
    expect(html).toMatch(/<h3[^>]*>修改说明<\/h3>/)
    expect(html).toContain('<strong>行业</strong>')
    expect(html).toContain('data-zk="md-code"')
    expect(html).not.toContain('<b>x</b>')
    expect(html).toContain('&lt;b&gt;x&lt;/b&gt;')
  })

  it('渲染用户消息、文本、工具调用、变更提议、运行中与错误', async () => {
    const store = withState(createAssistantStore(api, 'crm'), {
      messages: [
        { id: 'u1', role: 'user', createdAt: 'z', status: 'complete', parts: [{ type: 'text', text: '加个行业字段' }] },
        {
          id: 'a1',
          role: 'assistant',
          createdAt: 'z',
          status: 'error',
          error: { code: 'rate_limited', message: '今日额度已用完', retryable: false },
          parts: [
            { type: 'text', text: '好的，我先读取 DSL' },
            { type: 'tool_call', id: 't1', tool: 'dsl.get', args: {}, ok: true, result: {} },
            { type: 'proposal', proposal },
          ],
        },
        { id: 'a2', role: 'assistant', createdAt: 'z', status: 'running', parts: [] },
      ],
      running: true,
    })
    const html = await renderHtml(<AssistantThread store={store} actions={{}} />)
    expect(html).toContain('加个行业字段')
    expect(html).toContain('好的，我先读取 DSL')
    expect(html).toContain('读取已发布的配置')
    expect(html).toContain('新增行业字段')
    expect(html).toContain('今日额度已用完')
    expect(html).toContain('正在思考')
    expect(html).toContain('停止')
    expect(html).not.toContain('我可以帮你修改应用的配置')
  })

  it('已停止的助手消息显示说明（服务端仍在完成本轮，第 14.5.3 节）', async () => {
    const store = withState(createAssistantStore(api, 'crm'), {
      status: 'ready',
      messages: [
        { id: 'u1', role: 'user', createdAt: 'z', status: 'complete', parts: [{ type: 'text', text: '慢一点' }] },
        { id: 'a1', role: 'assistant', createdAt: 'z', status: 'incomplete', parts: [] },
      ],
    })
    const html = await renderHtml(<AssistantThread store={store} actions={{}} />)
    expect(html).toContain('data-zk="assistant-stopped"')
    expect(html).toContain('已停止接收')
  })

  it('最后一轮出错且未保存（模型报错、网络中断）时提供 "重试"；更早的错误不提供', async () => {
    const err = { code: 'unavailable' as const, message: '模型服务返回 HTTP 500', retryable: true }
    const store = withState(createAssistantStore(api, 'crm'), {
      status: 'ready',
      messages: [
        { id: 'u1', role: 'user', createdAt: 'z', status: 'complete', parts: [{ type: 'text', text: '第一次' }] },
        { id: 'a1', role: 'assistant', createdAt: 'z', status: 'error', error: err, parts: [] },
        { id: 'u2', role: 'user', createdAt: 'z', status: 'complete', parts: [{ type: 'text', text: '第二次' }] },
        { id: 'a2', role: 'assistant', createdAt: 'z', status: 'error', error: err, parts: [] },
      ],
      canRetry: true,
    })
    const html = await renderHtml(<AssistantThread store={store} actions={{}} />)
    expect(html.match(/data-action="retry"/g)).toHaveLength(1)
    expect(html.indexOf('data-action="retry"')).toBeGreaterThan(html.lastIndexOf('第二次'))
  })

  it('工具调用片段：带确认指引且宿主提供确认操作时显示 "去确认"', async () => {
    const part = {
      type: 'tool_call' as const,
      id: 't1',
      tool: 'dsl.draft.save',
      args: {},
      ok: false,
      confirmation: { confirmationId: 'c', confirmUrl: '/confirm/c', expiresAt: 'z' },
    }
    const html = await renderHtml(
      <AssistantActionsProvider value={{ onConfirmTool: () => {} }}>
        <ToolPartView artifact={part} />
      </AssistantActionsProvider>,
    )
    expect(html).toContain('去确认')
    expect(await renderHtml(<ToolPartView artifact={part} />)).not.toContain('去确认')
  })

  it('提议 + 错误（ADR-037）：提议卡片在前，错误提示在其下方', async () => {
    const interrupted = {
      ...proposal,
      id: 'a1',
      interrupted: { code: 'unavailable' as const, message: '模型服务出错：HTTP 500', retryable: true },
    }
    const store = withState(createAssistantStore(api, 'crm'), {
      messages: [
        { id: 'u1', role: 'user', createdAt: 'z', status: 'complete', parts: [{ type: 'text', text: '新建应用' }] },
        {
          id: 'a1',
          role: 'assistant',
          createdAt: 'z',
          status: 'error',
          error: { code: 'unavailable', message: '模型调用失败（上游 500）', retryable: true },
          parts: [{ type: 'proposal', proposal: interrupted }],
        },
      ],
    })
    const html = await renderHtml(<AssistantThread store={store} actions={{}} />)
    const card = html.indexOf('data-part="proposal"')
    const err = html.indexOf('模型调用失败（上游 500）')
    expect(card).toBeGreaterThan(-1)
    expect(err).toBeGreaterThan(card)
    expect(html).toContain('生成未完成')
  })

  it('变更提议片段：只有最新的提议、且宿主提供草稿时可操作', async () => {
    const actions = {
      draft: { contentHash: 'h0', byKey: new Map() },
      saveDraft: async () => ({ valid: true }),
    }
    const latest = await renderHtml(
      <AssistantActionsProvider value={actions}>
        <ThreadStateProvider value={{ latestProposalId: 'c:1', send: () => {} }}>
          <ProposalPartView data={proposal} />
        </ThreadStateProvider>
      </AssistantActionsProvider>,
    )
    expect(latest).toContain('新增行业字段')
    // 草稿哈希异步推导，首次渲染不显示操作
    expect(latest).toContain('data-part="proposal"')
    const old = await renderHtml(
      <AssistantActionsProvider value={actions}>
        <ThreadStateProvider value={{ latestProposalId: 'c:9', send: () => {} }}>
          <ProposalPartView data={proposal} />
        </ThreadStateProvider>
      </AssistantActionsProvider>,
    )
    expect(old).not.toContain('data-action="accept"')
  })

  it('追问片段：最新一轮可作答，旧的只读', async () => {
    const q = { messageId: 'm2', questions: [{ id: 'q1', text: '请假是否需要审批？', options: ['需要', '不需要'] }] }
    const html = await renderHtml(
      <ThreadStateProvider value={{ latestQuestionId: 'm2', send: () => {} }}>
        <QuestionPartView data={q} />
      </ThreadStateProvider>,
    )
    expect(html).toContain('请假是否需要审批？')
    expect(html).toContain('需要')
    expect(html).toContain('data-state="open"')
    const old = await renderHtml(
      <ThreadStateProvider value={{ send: () => {} }}>
        <QuestionPartView data={q} />
      </ThreadStateProvider>,
    )
    expect(old).toMatch(/<fieldset[^>]*disabled/)
  })

  it('自动修复进行中显示轮次', async () => {
    const store = withState(createAssistantStore(api, 'crm'), {
      messages: [
        {
          id: 'a2',
          role: 'assistant',
          createdAt: 'z',
          status: 'running',
          parts: [],
          fixRound: { round: 2, errors: 3 },
        },
      ],
      running: true,
    })
    const html = await renderHtml(<AssistantThread store={store} />)
    expect(html).toContain('正在修复第 2 轮（3 个问题）')
  })

  it('输出截断引起的修复轮：说明正在分批重新生成', async () => {
    const store = withState(createAssistantStore(api, 'crm'), {
      messages: [
        {
          id: 'a3',
          role: 'assistant',
          createdAt: 'z',
          status: 'running',
          parts: [],
          fixRound: { round: 1, errors: 0, truncated: true },
        },
      ],
      running: true,
    })
    const html = await renderHtml(<AssistantThread store={store} />)
    expect(html).toContain('输出超过单次上限，正在分批重新生成（第 1 轮）')
    expect(html).not.toContain('0 个问题')
  })

  it('分批生成与自动续写的进度（ADR-035）', async () => {
    const msg = (progress: MessageView['progress']) =>
      withState(createAssistantStore(api, 'crm'), {
        messages: [{ id: 'a4', role: 'assistant', createdAt: 'z', status: 'running', parts: [], progress }],
        running: true,
      })
    expect(await renderHtml(<AssistantThread store={msg({ kind: 'batch', batch: 2, pending: 0 })} />)).toContain(
      '分批生成中：已提交第 2 批',
    )
    expect(await renderHtml(<AssistantThread store={msg({ kind: 'batch', batch: 1, pending: 3 })} />)).toContain(
      '3 项引用待后续批次提交',
    )
    expect(
      await renderHtml(<AssistantThread store={msg({ kind: 'continue', round: 1, max: 6, reason: 'incomplete' })} />),
    ).toContain('应用尚不完整，继续生成缺少的部分（第 1/6 次）')
    expect(
      await renderHtml(<AssistantThread store={msg({ kind: 'continue', round: 2, max: 6, reason: 'truncated' })} />),
    ).toContain('输出超过单次上限，正在分批重新生成（第 2/6 次）')
  })
})
