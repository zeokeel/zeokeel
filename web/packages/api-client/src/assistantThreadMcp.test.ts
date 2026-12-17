import { describe, expect, it } from 'vitest'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './assistantThread.ts'
import { parseThreadMcp } from './assistantThreadMcp.ts'
import { stepKind, stepLabel } from './assistantThreadSteps.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const ev = (taskId: string, seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId,
  seq,
  at: `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)

describe('我的 MCP 连接的步骤（ADR-341）', () => {
  it('parseThreadMcp 只接受带连接名的对象', () => {
    expect(parseThreadMcp(null)).toBeUndefined()
    expect(parseThreadMcp({ tool: 'x' })).toBeUndefined()
    expect(
      parseThreadMcp({ connection: '工单系统', tool: 'close_issue', toolTitle: '关闭工单', error: ' 失败 ' }),
    ).toEqual({
      connection: '工单系统',
      tool: 'close_issue',
      toolTitle: '关闭工单',
      error: '失败',
    })
  })

  it('步骤显示业务标题与连接，不显示内部工具名；失败带原因', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '关闭工单')
    s = run(s, [
      ev('t1', 1, 'tool_started', {
        callId: 'm1',
        capabilityId: 'mcp__jira__close_issue',
        title: '工单系统 · 关闭工单',
        mcp: { connection: '工单系统', tool: 'close_issue', toolTitle: '关闭工单' },
      }),
      ev('t1', 2, 'tool_result', {
        callId: 'm1',
        capabilityId: 'mcp__jira__close_issue',
        ok: false,
        mcp: { connection: '工单系统', tool: 'close_issue', error: '无法连接到该地址' },
      }),
    ])
    const e = s.entries.find((x) => x.kind === 'tool')
    expect(e?.title).toBe('工单系统 · 关闭工单')
    expect(e?.mcp?.error).toBe('无法连接到该地址')
    expect(e?.mcp?.toolTitle).toBe('关闭工单')
    if (!e) throw new Error('缺少步骤')
    expect(stepKind(e)).toBe('mcp')
    expect(stepLabel(e).key).toBeUndefined()
  })

  it('在电脑环境里运行的连接冷启动：先显示正在启动，结果到达后换成工具标题（ADR-416）', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '读文件')
    s = run(s, [
      ev('t1', 1, 'tool_started', {
        callId: 'm1',
        capabilityId: 'mcp__files__read',
        title: '正在启动「文件助手」…',
        mcp: { connection: '文件助手', tool: 'read', toolTitle: '读取文件' },
      }),
    ])
    expect(s.entries.find((x) => x.kind === 'tool')?.title).toBe('正在启动「文件助手」…')
    s = run(s, [
      ev('t1', 2, 'tool_result', {
        callId: 'm1',
        capabilityId: 'mcp__files__read',
        ok: true,
        title: '文件助手 · 读取文件',
        mcp: { connection: '文件助手', tool: 'read' },
      }),
    ])
    expect(s.entries.find((x) => x.kind === 'tool')?.title).toBe('文件助手 · 读取文件')
  })

  it('目录模式的 mcp_tool_call 没有标题时用通用话术', () => {
    const e = { id: 'x', taskId: 't1', kind: 'tool' as const, capabilityId: 'mcp_tool_call' }
    expect(stepKind(e)).toBe('mcp')
    expect(stepLabel(e).key).toBe('assistantSteps.label.mcp')
  })
})
