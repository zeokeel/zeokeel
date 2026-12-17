import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileAnswer, MobileAssistantPage, MobileChatPage } from './AssistantPages.tsx'

const wrap = (qc: QueryClient, node: React.ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

describe('移动端助理（/m/assistant，ADR-208）', () => {
  it('最近对话：标题、进行中的状态、新对话入口', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.conversation.list'], {
      items: [
        { id: 'c1', title: '本周商机', createdAt: '2026-12-14T09:00:00Z', updatedAt: '2026-12-14T09:01:00Z' },
        {
          id: 'c2',
          title: '新建客户',
          createdAt: '2026-12-14T08:00:00Z',
          updatedAt: '2026-12-14T08:01:00Z',
          lastTask: { id: 't2', state: 'waiting_approval', goal: '新建客户' },
        },
      ],
    })
    const html = await renderHtml(wrap(qc, <MobileAssistantPage />))
    expect((html.match(/data-zk="m-assistant-conversation"/g) ?? []).length).toBe(2)
    expect(html).toContain('本周商机')
    expect(html).toContain('data-action="m-assistant-new"')
  })

  it('r8rail（ADR-424）：最近对话与桌面一致，按 今天 / 昨天 / 更早 分组', async () => {
    const qc = new QueryClient()
    const now = Date.now()
    const at = (days: number) => new Date(now - days * 86_400_000).toISOString()
    qc.setQueryData(['platform.assistant.conversation.list'], {
      items: [
        { id: 'c1', title: '今天的', createdAt: at(0), updatedAt: at(0) },
        { id: 'c2', title: '很久以前', createdAt: at(30), updatedAt: at(30) },
      ],
    })
    const html = await renderHtml(wrap(qc, <MobileAssistantPage />))
    const heads = [...html.matchAll(/data-zk="m-assistant-group" data-group="([a-z]+)"/g)].map((m) => m[1])
    expect(heads).toEqual(['today', 'earlier'])
    expect(html).toContain('今天')
    expect(html).toContain('更早')
    expect(html.indexOf('今天的')).toBeLessThan(html.indexOf('很久以前'))
  })

  it('B7：进行中的状态显示业务文字，不出现 waiting_user 等状态码（ADR-369）', async () => {
    const qc = new QueryClient()
    const states = ['queued', 'running', 'waiting_user', 'waiting_approval', 'waiting_external', 'blocked', 'weird']
    qc.setQueryData(['platform.assistant.conversation.list'], {
      items: states.map((state, i) => ({
        id: `c${i}`,
        title: `对话${i}`,
        createdAt: '2026-12-14T09:00:00Z',
        updatedAt: '2026-12-14T09:01:00Z',
        lastTask: { id: `t${i}`, state, goal: 'x' },
      })),
    })
    const html = await renderHtml(wrap(qc, <MobileAssistantPage />))
    for (const s of states) expect(html).not.toContain(`>${s}<`)
    expect(html).not.toMatch(/>[a-z]+_[a-z_]+</)
    expect(html).toContain('等你回答')
    expect(html).toContain('等你确认')
    expect(html).toContain('排队中')
  })

  it('AI 工作台首页（ADR-224）：问候、点按进入新对话的输入入口、"可以让我做" 示例带入 ?q=', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.conversation.list'], { items: [] })
    const html = await renderHtml(wrap(qc, <MobileAssistantPage />))
    expect(html).toContain('data-zk="m-assistant-hero"')
    expect(html).toContain('今天想让我帮你做什么？')
    expect(html).toContain('data-action="m-assistant-start"')
    expect((html.match(/data-action="m-assistant-example"/g) ?? []).length).toBe(3)
    expect(html).toContain('汇总本周我的待办')
  })

  it('新对话页：空态、输入框与发送按钮', async () => {
    const html = await renderHtml(wrap(new QueryClient(), <MobileChatPage />))
    expect(html).toContain('data-zk="m-assistant-chat"')
    expect(html).toContain('data-zk="m-assistant-input"')
    expect(html).toContain('data-action="m-assistant-send"')
  })

  it('输入区是胶囊输入框 + 行内圆形发送键（P13，ADR-352）；占位文案与桌面一致', async () => {
    const html = await renderHtml(wrap(new QueryClient(), <MobileChatPage />))
    const row = /class="m-assistant-composer-row"(.*)/s.exec(html)?.[1] ?? ''
    expect(row).toContain('data-action="m-assistant-send"')
    expect(html).toMatch(/data-action="m-assistant-send"[^>]*aria-label="发送"/)
    expect(html).toContain('交代一件事…')
  })

  it('命令审批（ADR-243）：按钮卡——原因一句话、命令只显示一次、允许执行 / 不执行 / 本次对话内都允许，无表单字样', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <MobileAnswer
          entry={{
            id: 'q:t1',
            kind: 'question',
            taskId: 't1',
            questions: [
              {
                id: 'approve_bash_ab',
                text: '命令访问过网络，内容可能来自外部网站，请确认后再继续。',
                options: ['允许执行', '本次对话内都允许', '不执行'],
                kind: 'command_approval',
                command: 'cat sum.txt',
              },
            ],
          }}
          onAnswered={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-zk="m-command-approval"')
    expect(html).toContain('助理想执行一条命令')
    expect(html).toContain('命令访问过网络')
    expect(html.split('cat sum.txt').length - 1).toBe(1)
    expect(html).toContain('data-action="m-command-allow"')
    expect(html).toContain('data-action="m-command-deny"')
    expect(html).toContain('data-action="m-command-allow-session"')
    for (const w of ['提交回答', 'data-action="m-answer-submit"', 'adm-selector']) expect(html).not.toContain(w)
  })

  it('需要连接钉钉（ADR-404）：授权按钮 + 这次不用，没有表单', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <MobileAnswer
          entry={{
            id: 'q:t1',
            kind: 'question',
            taskId: 't1',
            questions: [
              {
                id: 'connect_dingtalk',
                text: '助理要用你的钉钉，需要你先授权一次。',
                options: ['已连接，继续', '这次不用'],
                kind: 'connector_connect',
                connector: 'dingtalk',
                connectorTitle: '钉钉',
              },
            ],
          }}
          onAnswered={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-zk="m-connect-card"')
    expect(html).toContain('需要连接钉钉')
    expect(html).toContain('data-action="m-connect-authorize"')
    expect(html).toContain('授权钉钉')
    expect(html).toContain('data-action="m-connect-skip"')
    for (const w of ['data-action="m-answer-submit"', 'adm-selector', 'CLI', 'token']) expect(html).not.toContain(w)
  })

  it('普通提问保持表单，按钮为 "发送回答"', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <MobileAnswer
          entry={{
            id: 'q:t1',
            kind: 'question',
            taskId: 't1',
            questions: [{ id: 'q1', text: '哪个季度？', options: ['Q3', 'Q4'] }],
          }}
          onAnswered={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-action="m-answer-submit"')
    expect(html).toContain('发送回答')
    expect(html).not.toContain('提交回答')
  })
})
