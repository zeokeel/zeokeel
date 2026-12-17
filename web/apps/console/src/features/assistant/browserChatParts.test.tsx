import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { BrowserConnectPrompt, BrowserToolDetail, browserTaskIds } from './BrowserChatParts.tsx'
import { buildTaskTimeline, type ChatEntry, type ConversationState } from './personalAssistant.ts'

const tool = (over: Partial<ChatEntry>): ChatEntry => ({
  id: 'tool:t1:c1',
  kind: 'tool',
  taskId: 't1',
  callId: 'c1',
  ...over,
})

describe('对话中的浏览器部件（ADR-193）', () => {
  it('插件不在线：说明原因并给出「去连接浏览器」按钮（链接到 /me/browser）', async () => {
    const html = await renderHtml(
      <BrowserConnectPrompt entry={tool({ browser: { connect: true, reason: '需要读取 CRM 客户列表' } })} />,
    )
    expect(html).toContain('需要连接你的浏览器')
    expect(html).toContain('需要读取 CRM 客户列表')
    expect(html).toContain('去连接浏览器')
    expect(html).toContain('href="/me/browser"')
  })

  it('浏览器动作详情：网站、页面、目的（可展开），被拒绝时说明', async () => {
    const html = await renderHtml(
      <BrowserToolDetail
        entry={tool({
          browser: {
            site: 'crm.example.com',
            title: '客户列表',
            purpose: '读取客户列表',
            url: 'https://crm.example.com/list',
            outcome: 'domain_not_granted',
          },
        })}
      />,
    )
    expect(html).toContain('网站 crm.example.com')
    expect(html).toContain('你没有允许')
    expect(html).toContain('读取客户列表')
    expect(html).toContain('客户列表')
    expect(html).not.toContain('script')
  })

  it('只为进行中、用过浏览器工具的任务显示确认卡', () => {
    const chat = {
      entries: [
        tool({ browserTool: true }),
        tool({ id: 'tool:t2:c1', taskId: 't2', browserTool: true }),
        tool({ id: 'tool:t3:c1', taskId: 't3' }),
      ],
      tasks: { t1: { state: 'running' }, t2: { state: 'done' }, t3: { state: 'running' } },
    } as unknown as ConversationState
    expect(browserTaskIds(chat)).toEqual(['t1'])
  })

  it('任务时间线：浏览器动作带网站与页面', () => {
    const items = buildTaskTimeline([
      {
        taskId: 't1',
        seq: 1,
        at: '2026-12-15T00:00:00Z',
        type: 'tool_started',
        payload: { callId: 'c1', title: '在浏览器中读取客户列表' },
      },
      {
        taskId: 't1',
        seq: 2,
        at: '2026-12-15T00:00:01Z',
        type: 'tool_result',
        payload: { callId: 'c1', ok: true, browser: { site: 'crm.example.com', title: '客户列表' } },
      },
    ])
    expect(items[0]?.params).toEqual({ title: '在浏览器中读取客户列表' })
    expect(items[0]?.detail).toBe('crm.example.com · 客户列表')
  })
})
