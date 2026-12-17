import type { AssistantMessage } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { applyEvent, setToolOutcome } from './reduce.ts'

const empty = (): AssistantMessage => ({ id: 'local', role: 'assistant', createdAt: 'z', parts: [] })
const proposal = {
  id: 'c:1',
  summary: 's',
  baseContentHash: '',
  candidateHash: '',
  items: [],
  validation: { errors: [], warnings: [] },
  plan: null,
  fixRounds: 0,
  publishCapability: '',
}

describe('applyEvent', () => {
  it('text_delta 追加到最后一个文本片段，工具调用之后另起片段', () => {
    let m = empty()
    m = applyEvent(m, { type: 'text_delta', delta: '你' })
    m = applyEvent(m, { type: 'text_delta', delta: '好' })
    m = applyEvent(m, { type: 'tool_call', id: 't1', tool: 'dsl.get', args: {} })
    m = applyEvent(m, { type: 'text_delta', delta: '完成' })
    expect(m.parts).toEqual([
      { type: 'text', text: '你好' },
      { type: 'tool_call', id: 't1', tool: 'dsl.get', args: {} },
      { type: 'text', text: '完成' },
    ])
  })

  it('不修改原消息', () => {
    const m = empty()
    applyEvent(m, { type: 'text_delta', delta: 'x' })
    expect(m.parts).toEqual([])
  })

  it('tool_result 合并到同 id 的工具调用', () => {
    let m = applyEvent(empty(), { type: 'tool_call', id: 't1', tool: 'dsl.draft.save', args: { a: 1 } })
    const confirmation = { confirmationId: 'c', confirmUrl: '/confirm/c', expiresAt: 'z' }
    m = applyEvent(m, {
      type: 'tool_result',
      id: 't1',
      ok: false,
      error: { code: 'confirmation_required', message: 'm', retryable: false },
      confirmation,
    })
    expect(m.parts[0]).toEqual({
      type: 'tool_call',
      id: 't1',
      tool: 'dsl.draft.save',
      args: { a: 1 },
      ok: false,
      error: { code: 'confirmation_required', message: 'm', retryable: false },
      confirmation,
    })
  })

  it('未知 id 的 tool_result 忽略', () => {
    const m = applyEvent(empty(), { type: 'tool_result', id: 'x', ok: true })
    expect(m.parts).toEqual([])
  })

  it('proposal 追加片段；done 写入服务端消息 ID', () => {
    let m = applyEvent(empty(), { type: 'proposal', proposal })
    m = applyEvent(m, { type: 'done', messageId: 'm9' })
    expect(m).toMatchObject({ id: 'm9', parts: [{ type: 'proposal', proposal }] })
    expect(applyEvent(m, { type: 'done' }).id).toBe('m9')
  })

  it('question 追加片段（v2）', () => {
    const m = applyEvent(empty(), { type: 'question', questions: [{ id: 'q', text: '?' }] })
    expect(m.parts).toEqual([{ type: 'question', questions: [{ id: 'q', text: '?' }] }])
  })

  it('conversation 与 error 不改变消息', () => {
    const m = empty()
    expect(applyEvent(m, { type: 'conversation', conversationId: 'c' })).toBe(m)
    expect(applyEvent(m, { type: 'error', error: { code: 'internal', message: 'x', retryable: false } })).toBe(m)
  })
})

describe('setToolOutcome', () => {
  const confirmation = { confirmationId: 'c', confirmUrl: '/confirm/c', expiresAt: 'z' }
  const base: AssistantMessage = {
    ...empty(),
    parts: [{ type: 'tool_call', id: 't1', tool: 'x.y', args: {}, ok: false, confirmation }],
  }

  it('确认后执行：写入结果并清除确认指引', () => {
    const m = setToolOutcome(base, 't1', { status: 'executed', result: { v: 1 } })
    expect(m.parts[0]).toEqual({ type: 'tool_call', id: 't1', tool: 'x.y', args: {}, ok: true, result: { v: 1 } })
  })

  it('拒绝 / 过期：保留失败并记录原因，清除确认指引', () => {
    const m = setToolOutcome(base, 't1', { status: 'rejected' })
    expect(m.parts[0]).toMatchObject({ ok: false, error: { code: 'confirmation_unavailable' } })
    expect(m.parts[0]).not.toHaveProperty('confirmation')
  })

  it('关闭对话框（cancelled）不改变', () => {
    expect(setToolOutcome(base, 't1', { status: 'cancelled' })).toBe(base)
  })
})
