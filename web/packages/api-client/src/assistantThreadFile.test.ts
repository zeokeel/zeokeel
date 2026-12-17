import { describe, expect, it } from 'vitest'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './assistantThread.ts'
import { fileToolTitle, parseThreadFile } from './assistantThreadFile.ts'
import { stepKind } from './assistantThreadSteps.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const ev = (taskId: string, seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId,
  seq,
  at: `2026-12-15T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)

describe('文件工具（ADR-311～314）', () => {
  it('read_file / edit_file 的结果带业务化摘要', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '分析上传的文件')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'r1', capabilityId: 'read_file', title: '读取 源码.yaml' }),
      ev('t1', 2, 'tool_result', {
        callId: 'r1',
        capabilityId: 'read_file',
        ok: true,
        file: {
          op: 'read',
          path: 'uploads/源码.yaml',
          name: '源码.yaml',
          kind: 'text',
          startLine: 1,
          endLine: 2000,
          totalLines: 2368,
        },
      }),
      ev('t1', 3, 'tool_started', { callId: 'e1', capabilityId: 'edit_file', title: '修改 报告.md' }),
      ev('t1', 4, 'tool_result', {
        callId: 'e1',
        capabilityId: 'edit_file',
        ok: true,
        file: {
          op: 'edit',
          path: 'reports/报告.md',
          name: '报告.md',
          added: 3,
          removed: 1,
          diff: '--- a\n+++ b\n-旧\n+新',
        },
      }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.file).toEqual({
      op: 'read',
      path: 'uploads/源码.yaml',
      name: '源码.yaml',
      kind: 'text',
      startLine: 1,
      endLine: 2000,
      totalLines: 2368,
    })
    expect(tools[0]?.title).toBe('读取 源码.yaml')
    expect(tools[1]?.file?.added).toBe(3)
    expect(tools[1]?.file?.diff).toContain('+新')
  })

  it('只接受已知操作与合法字段', () => {
    expect(parseThreadFile({ op: 'rm' })).toBeUndefined()
    expect(parseThreadFile('x')).toBeUndefined()
    const f = parseThreadFile({
      op: 'search',
      query: '合同编号',
      count: 12,
      files: [{ path: 'a.yaml', count: 2, line: 3 }, { path: 5 }, { count: 1 }],
      startLine: 'x',
    })
    expect(f).toEqual({ op: 'search', query: '合同编号', count: 12, files: [{ path: 'a.yaml', count: 2, line: 3 }] })
  })
})

describe('present_files：把文件交给员工（ADR-361）', () => {
  it('解析 present 并给出业务化标题；步骤类型按"写文件"显示', () => {
    const f = parseThreadFile({
      op: 'present',
      name: '月度汇总.xlsx、说明.md',
      files: [{ path: 'outputs/月度汇总.xlsx' }, { path: 'outputs/说明.md' }],
    })
    expect(f?.op).toBe('present')
    expect(f?.files?.map((x) => x.path)).toEqual(['outputs/月度汇总.xlsx', 'outputs/说明.md'])
    expect(fileToolTitle(f)).toEqual({
      key: 'workspaceTidy.presented',
      params: { name: '月度汇总.xlsx、说明.md', count: 2 },
    })
    expect(stepKind({ id: 'p', kind: 'tool', capabilityId: 'present_files', ...(f ? { file: f } : {}) } as never)).toBe(
      'file_write',
    )
  })
})
