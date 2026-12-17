import type { DraftPlanOutput, DslProposal } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { canPublishProposal, toolCapability, toThreadMessage } from './convert.ts'
import type { MessageView } from './store.ts'

const plan: DraftPlanOutput = {
  risk: 'low',
  text: '',
  executable: true,
  changes: [],
  plan: { app: 'crm', risk: 'low', steps: [], notes: null, blocked: null },
  contentHash: 'h',
}
const proposal: DslProposal = {
  id: 'c:1',
  summary: 's',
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
  plan: plan,
  fixRounds: 0,
  publishCapability: 'crm.dsl.publish',
}

describe('toThreadMessage', () => {
  it('转换文本、工具调用与变更提议片段', () => {
    const m: MessageView = {
      id: 'm1',
      role: 'assistant',
      createdAt: '2026-12-11T00:00:00Z',
      status: 'running',
      parts: [
        { type: 'text', text: 'hi' },
        { type: 'tool_call', id: 't1', tool: 'dsl.get', args: { a: 1 } },
        {
          type: 'tool_call',
          id: 't2',
          tool: 'dsl.draft.validate',
          args: {},
          ok: false,
          error: { code: 'internal', message: 'x', retryable: false },
        },
        { type: 'proposal', proposal },
      ],
    }
    const t = toThreadMessage(m)
    expect(t).toMatchObject({
      id: 'm1',
      role: 'assistant',
      status: { type: 'running' },
      content: [
        { type: 'text', text: 'hi' },
        { type: 'tool-call', toolCallId: 't1', toolName: 'dsl.get', args: { a: 1 } },
        { type: 'tool-call', toolCallId: 't2', toolName: 'dsl.draft.validate', isError: true },
        { type: 'data-proposal', data: proposal },
      ],
    })
    expect(t.createdAt).toEqual(new Date('2026-12-11T00:00:00Z'))
    // 工具调用片段携带原始片段，供展示确认指引
    const tool = (t.content as unknown as Array<{ artifact?: unknown }>)[1]
    expect(tool?.artifact).toMatchObject({ id: 't1', tool: 'dsl.get' })
  })

  it('消息状态映射', () => {
    const base: MessageView = { id: 'm', role: 'assistant', createdAt: 'z', parts: [], status: 'complete' }
    expect(toThreadMessage(base).status).toEqual({ type: 'complete', reason: 'stop' })
    expect(toThreadMessage({ ...base, status: 'incomplete' }).status).toEqual({
      type: 'incomplete',
      reason: 'cancelled',
    })
    expect(
      toThreadMessage({ ...base, status: 'error', error: { code: 'internal', message: 'x', retryable: false } }).status,
    ).toEqual({
      type: 'incomplete',
      reason: 'error',
      error: 'x',
    })
    // 用户消息不带状态
    expect(toThreadMessage({ ...base, role: 'user' }).status).toBeUndefined()
  })

  it('非对象参数包装为 {value}', () => {
    const t = toThreadMessage({
      id: 'm',
      role: 'assistant',
      createdAt: 'z',
      status: 'complete',
      parts: [{ type: 'tool_call', id: 't', tool: 'x', args: 'raw' }],
    })
    expect((t.content as unknown as Array<{ args?: unknown }>)[0]?.args).toEqual({ value: 'raw' })
  })
})

describe('toThreadMessage（v2 追问）', () => {
  it('question 片段转换为 data-question', () => {
    const m: MessageView = {
      id: 'm2',
      role: 'assistant',
      createdAt: 'z',
      status: 'complete',
      parts: [{ type: 'question', questions: [{ id: 'q', text: '?' }] }],
    }
    expect(toThreadMessage(m).content).toEqual([
      { type: 'data-question', data: { messageId: 'm2', questions: [{ id: 'q', text: '?' }] } },
    ])
  })
})

describe('canPublishProposal', () => {
  it('校验通过、计划可执行且无阻止项时可以发布', () => {
    expect(canPublishProposal(proposal)).toBe(true)
  })
  it('校验失败、没有计划、计划不可执行或有阻止项时不能发布', () => {
    expect(canPublishProposal({ ...proposal, validation: { errors: [{ message: 'x' }], warnings: [] } })).toBe(false)
    expect(canPublishProposal({ ...proposal, plan: null })).toBe(false)
    expect(canPublishProposal({ ...proposal, plan: { ...plan, executable: false } })).toBe(false)
    expect(
      canPublishProposal({
        ...proposal,
        plan: { ...plan, plan: { app: 'crm', risk: 'low', steps: [], notes: null, blocked: ['b'] } },
      }),
    ).toBe(false)
  })
})

describe('toolCapability', () => {
  it('工具名加上应用前缀得到能力 ID（第 10.2 节）', () => {
    expect(toolCapability('crm', 'dsl.draft.save')).toBe('crm.dsl.draft.save')
  })
})
