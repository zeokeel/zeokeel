import { ApiError, type AssistantApi, type AssistantConversation, type AssistantStreamEvent } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import { latestOf } from './accept.ts'
import { createAssistantStore } from './store.ts'

function fakeApi(over: Partial<AssistantApi> = {}): AssistantApi {
  return {
    status: vi.fn(async () => ({ configured: true })),
    list: vi.fn(async () => [{ id: 'c1', title: '旧会话', updatedAt: 'z' }]),
    get: vi.fn(
      async (_app: string, id: string): Promise<AssistantConversation> => ({
        id,
        title: 't',
        messages: [{ id: 'm1', role: 'user', createdAt: 'z', parts: [{ type: 'text', text: 'hi' }] }],
      }),
    ),
    remove: vi.fn(async () => {}),
    send: vi.fn(async function* (): AsyncGenerator<AssistantStreamEvent> {
      yield { type: 'conversation', conversationId: 'c2', title: '加字段' }
      yield { type: 'text_delta', delta: '好的' }
      yield { type: 'done', messageId: 'srv-1' }
    }),
    ...over,
  }
}

let n = 0
const opts = { id: () => `local-${++n}`, now: () => '2026-12-11T00:00:00Z' }

describe('createAssistantStore', () => {
  it('数据问答（mode: data，第 14.10 节）：发送时带 mode，不加载会话历史', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', { ...opts, mode: 'data' })
    await s.getState().init()
    expect(s.getState().status).toBe('ready')
    expect(api.list).not.toHaveBeenCalled()
    await s.getState().send('上月签了多少合同')
    expect(api.send).toHaveBeenCalledWith('crm', { message: '上月签了多少合同', mode: 'data' }, expect.anything())
    expect(api.list).not.toHaveBeenCalled()
    expect(s.getState().conversationId).toBe('c2')
  })

  it('init：已配置时加载会话历史', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().init()
    expect(s.getState().status).toBe('ready')
    expect(s.getState().conversations).toEqual([{ id: 'c1', title: '旧会话', updatedAt: 'z' }])
    expect(s.getState().historyLoaded).toBe(true)
    expect(api.status).toHaveBeenCalledWith('crm')
  })

  it('init：模型未配置时显示 "助手未配置"（configured=false 或 unavailable）', async () => {
    const a = createAssistantStore(fakeApi({ status: async () => ({ configured: false }) }), 'crm', opts)
    await a.getState().init()
    expect(a.getState().status).toBe('not_configured')

    const b = createAssistantStore(
      fakeApi({
        status: async () => {
          throw new ApiError(503, { code: 'unavailable', message: '助手未配置', retryable: false })
        },
      }),
      'crm',
      opts,
    )
    await b.getState().init()
    expect(b.getState().status).toBe('not_configured')
  })

  it('init：助手模块未启用（assistant.enabled = false，<app>.assistant.* 能力不生成，status 返回 not_found）按未配置显示', async () => {
    const s = createAssistantStore(
      fakeApi({
        status: async () => {
          throw new ApiError(404, { code: 'not_found', message: '能力 crm.assistant.status 不存在', retryable: false })
        },
      }),
      'crm',
      opts,
    )
    await s.getState().init()
    expect(s.getState().status).toBe('not_configured')
  })

  it('init：其他错误显示不可用及原因', async () => {
    const s = createAssistantStore(
      fakeApi({
        status: async () => {
          throw new ApiError(403, { code: 'forbidden', message: '无权限', retryable: false })
        },
      }),
      'crm',
      opts,
    )
    await s.getState().init()
    expect(s.getState().status).toBe('unavailable')
    expect(s.getState().statusError?.message).toBe('无权限')
  })

  it('send：追加用户消息与流式的助手消息，记录新会话', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().init()
    let seen: unknown
    s.subscribe((st) => {
      if (st.conversationId === 'c2' && seen === undefined) seen = st.conversations[0]
    })
    await s.getState().send('  加一个字段  ')
    const st = s.getState()
    expect(api.send).toHaveBeenCalledWith('crm', { message: '加一个字段' }, expect.any(AbortSignal))
    expect(st.conversationId).toBe('c2')
    expect(st.running).toBe(false)
    expect(st.messages).toHaveLength(2)
    expect(st.messages[0]).toMatchObject({
      role: 'user',
      parts: [{ type: 'text', text: '加一个字段' }],
      status: 'complete',
    })
    expect(st.messages[1]).toMatchObject({
      id: 'srv-1',
      role: 'assistant',
      parts: [{ type: 'text', text: '好的' }],
      status: 'complete',
    })
    // 新会话先插入历史列表顶部，结束后再从后端刷新
    expect(seen).toMatchObject({ id: 'c2', title: '加字段' })
    expect(api.list).toHaveBeenCalledTimes(2)
  })

  it('send：已有会话时带 conversationId；空消息不发送', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().open('c1')
    await s.getState().send('   ')
    expect(api.send).not.toHaveBeenCalled()
    await s.getState().send('继续')
    expect(api.send).toHaveBeenCalledWith('crm', { conversationId: 'c1', message: '继续' }, expect.any(AbortSignal))
  })

  it('send：流中的 error 事件与抛出的错误都标在助手消息上', async () => {
    const a = createAssistantStore(
      fakeApi({
        send: async function* () {
          yield { type: 'text_delta', delta: '部分' } as AssistantStreamEvent
          yield {
            type: 'error',
            error: { code: 'rate_limited', message: '今日额度已用完', retryable: false },
          } as AssistantStreamEvent
        },
      }),
      'crm',
      opts,
    )
    await a.getState().send('x')
    expect(a.getState().messages[1]).toMatchObject({ status: 'error', error: { message: '今日额度已用完' } })

    const b = createAssistantStore(
      fakeApi({
        // biome-ignore lint/correctness/useYield: 测试流开始前即失败
        send: async function* () {
          throw new ApiError(503, { code: 'unavailable', message: '助手未配置', retryable: false })
        },
      }),
      'crm',
      opts,
    )
    await b.getState().send('x')
    expect(b.getState().messages[1]).toMatchObject({ status: 'error', error: { code: 'unavailable' } })
    expect(b.getState().running).toBe(false)
  })

  it('send（ADR-037）：提议之后的 error 事件保留提议，消息换成服务端 ID 并标为出错，提议仍是最新可操作的', async () => {
    const proposal = {
      id: 'srv-9',
      summary: '第一批',
      baseContentHash: 'h0',
      candidateHash: 'h1',
      items: [],
      validation: { errors: [], warnings: [] },
      plan: null,
      fixRounds: 0,
      publishCapability: 'crm.dsl.publish',
      interrupted: { code: 'unavailable', message: '模型服务出错', retryable: true },
    }
    const s = createAssistantStore(
      fakeApi({
        send: async function* () {
          yield { type: 'conversation', conversationId: 'c2' } as AssistantStreamEvent
          yield { type: 'batch', batch: 1, final: false, errors: 0, pending: 0 } as AssistantStreamEvent
          yield { type: 'proposal', proposal } as AssistantStreamEvent
          yield { type: 'done', messageId: 'srv-9' } as AssistantStreamEvent
          yield {
            type: 'error',
            error: { code: 'unavailable', message: '模型服务出错', retryable: true },
          } as AssistantStreamEvent
        },
      }),
      'crm',
      opts,
    )
    await s.getState().send('新建应用')
    const bot = s.getState().messages[1]
    expect(bot).toMatchObject({ id: 'srv-9', status: 'error', error: { code: 'unavailable' } })
    expect(bot?.parts).toEqual([{ type: 'proposal', proposal }])
    expect(bot && 'progress' in bot).toBe(false)
    expect(latestOf(s.getState().messages).proposal?.id).toBe('srv-9')
  })

  it('新会话在首个事件前 cancel：等到 conversation 事件（拿到会话 ID）再中止（ADR-481）', async () => {
    let first: () => void = () => {}
    const api = fakeApi({
      send: async function* (_app, _input, signal) {
        await new Promise<void>((r) => {
          first = r
        })
        yield { type: 'conversation', conversationId: 'c-new', title: '第一条' } as AssistantStreamEvent
        await new Promise<void>((r) => signal?.addEventListener('abort', () => r()))
        signal?.throwIfAborted()
        yield { type: 'text_delta', delta: '不应出现' } as AssistantStreamEvent
      },
    })
    const s = createAssistantStore(api, 'crm', opts)
    const p = s.getState().send('第一条')
    await vi.waitFor(() => expect(s.getState().running).toBe(true))
    s.getState().cancel()
    first()
    await p
    expect(s.getState().conversationId).toBe('c-new')
    expect(s.getState().messages[1]).toMatchObject({ status: 'incomplete' })
    expect(s.getState().running).toBe(false)
  })

  it('cancel：中止流，助手消息标为未完成', async () => {
    let release: () => void = () => {}
    const api = fakeApi({
      send: async function* (_app, _input, signal) {
        yield { type: 'text_delta', delta: '一半' } as AssistantStreamEvent
        await new Promise<void>((r) => {
          release = r
          signal?.addEventListener('abort', () => r())
        })
        signal?.throwIfAborted()
        yield { type: 'text_delta', delta: '不应出现' } as AssistantStreamEvent
      },
    })
    const s = createAssistantStore(api, 'crm', opts)
    const p = s.getState().send('x')
    await vi.waitFor(() => expect(s.getState().messages[1]?.parts).toHaveLength(1))
    expect(s.getState().running).toBe(true)
    s.getState().cancel()
    await p
    release()
    expect(s.getState().messages[1]).toMatchObject({ status: 'incomplete', parts: [{ type: 'text', text: '一半' }] })
    expect(s.getState().running).toBe(false)
  })

  it('open：加载会话消息；newChat 清空', async () => {
    const s = createAssistantStore(fakeApi(), 'crm', opts)
    await s.getState().open('c1')
    expect(s.getState().conversationId).toBe('c1')
    expect(s.getState().messages).toEqual([
      { id: 'm1', role: 'user', createdAt: 'z', parts: [{ type: 'text', text: 'hi' }], status: 'complete' },
    ])
    s.getState().newChat()
    expect(s.getState().conversationId).toBeUndefined()
    expect(s.getState().messages).toEqual([])
  })

  it('remove：删除会话，删除当前会话时回到新对话', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().init()
    await s.getState().open('c1')
    await s.getState().remove('c1')
    expect(api.remove).toHaveBeenCalledWith('crm', 'c1')
    expect(s.getState().conversations).toEqual([])
    expect(s.getState().conversationId).toBeUndefined()
  })

  it('resolveToolConfirmation：更新对应消息中的工具调用', async () => {
    const confirmation = { confirmationId: 'cf', confirmUrl: '/confirm/cf', expiresAt: 'z' }
    const s = createAssistantStore(
      fakeApi({
        send: async function* () {
          yield { type: 'tool_call', id: 't1', tool: 'dsl.draft.save', args: {} } as AssistantStreamEvent
          yield { type: 'tool_result', id: 't1', ok: false, confirmation } as AssistantStreamEvent
          yield { type: 'done', messageId: 'm2' } as AssistantStreamEvent
        },
      }),
      'crm',
      opts,
    )
    await s.getState().send('x')
    s.getState().resolveToolConfirmation('t1', { status: 'executed', result: { ok: 1 } })
    expect(s.getState().messages[1]?.parts[0]).toMatchObject({ ok: true, result: { ok: 1 } })
  })

  it('send（v2）：回答追问——answers 与可选的 allowTestWrites 透传，用户消息显示回答摘要', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().send('', {
      answers: [{ questionId: 'q1', choices: ['需要'] }],
      display: '需要审批',
      allowTestWrites: true,
    })
    expect(api.send).toHaveBeenCalledWith(
      'crm',
      { message: '', answers: [{ questionId: 'q1', choices: ['需要'] }], allowTestWrites: true },
      expect.anything(),
    )
    expect(s.getState().messages[0]?.parts).toEqual([{ type: 'text', text: '需要审批' }])
  })

  it('send（v2）：fix_round 记录在正在生成的助手消息上，question 成为消息片段', async () => {
    let seen: unknown
    const s = createAssistantStore(
      fakeApi({
        send: async function* () {
          yield { type: 'conversation', conversationId: 'c2' }
          yield { type: 'fix_round', round: 1, errors: 2 }
          seen = s.getState().messages.at(-1)
          yield { type: 'question', questions: [{ id: 'q', text: '?' }] }
          yield { type: 'done', messageId: 'srv' }
        },
      }),
      'crm',
      opts,
    )
    await s.getState().send('建一个请假系统')
    expect(seen).toMatchObject({ fixRound: { round: 1, errors: 2 } })
    const bot = s.getState().messages.at(-1)
    expect(bot?.parts).toEqual([{ type: 'question', questions: [{ id: 'q', text: '?' }] }])
    expect(bot?.fixRound).toBeUndefined()
  })

  it('send（v2）：输出截断引起的 fix_round 带 truncated', async () => {
    let seen: unknown
    const s = createAssistantStore(
      fakeApi({
        send: async function* () {
          yield { type: 'conversation', conversationId: 'c3' }
          yield { type: 'fix_round', round: 1, errors: 0, truncated: true }
          seen = s.getState().messages.at(-1)
          yield { type: 'done', messageId: 'srv' }
        },
      }),
      'crm',
      opts,
    )
    await s.getState().send('新建整套应用')
    expect(seen).toMatchObject({ fixRound: { round: 1, errors: 0, truncated: true } })
  })

  it('send（ADR-035）：batch 与 continue_round 记录为进度，修复轮次与进度互相替换，结束后清除', async () => {
    const seen: unknown[] = []
    const s = createAssistantStore(
      fakeApi({
        send: async function* () {
          yield { type: 'conversation', conversationId: 'c4' }
          yield { type: 'batch', batch: 1, final: false, errors: 0, pending: 2 }
          seen.push(s.getState().messages.at(-1))
          yield { type: 'fix_round', round: 1, errors: 1 }
          seen.push(s.getState().messages.at(-1))
          yield { type: 'continue_round', round: 1, max: 6, reason: 'incomplete' }
          seen.push(s.getState().messages.at(-1))
          yield { type: 'done', messageId: 'srv' }
        },
      }),
      'crm',
      opts,
    )
    await s.getState().send('新建整套应用')
    expect(seen[0]).toMatchObject({ progress: { kind: 'batch', batch: 1, pending: 2 } })
    expect(seen[1]).toMatchObject({ fixRound: { round: 1, errors: 1 } })
    expect((seen[1] as { progress?: unknown }).progress).toBeUndefined()
    expect(seen[2]).toMatchObject({ progress: { kind: 'continue', round: 1, max: 6, reason: 'incomplete' } })
    expect((seen[2] as { fixRound?: unknown }).fixRound).toBeUndefined()
    const bot = s.getState().messages.at(-1)
    expect(bot?.progress).toBeUndefined()
  })
})

describe('输入上下文（"让 AI 修改这里"：向导与工作室共享，显式传递，带目标资源）', () => {
  it('setInputContext 记录待填文字与目标资源；输入框填入后 markInputApplied，重新挂载不再重复填入', () => {
    const s = createAssistantStore(fakeApi(), 'crm', opts)
    expect(s.getState().inputContext).toBeUndefined()
    s.getState().setInputContext('请修改表单：', { kind: 'Form', name: 'deal_default', title: '商机表单' })
    const c = s.getState().inputContext
    expect(c).toMatchObject({ text: '请修改表单：', target: { kind: 'Form', name: 'deal_default' }, applied: false })
    s.getState().markInputApplied(c?.nonce ?? -1)
    expect(s.getState().inputContext?.applied).toBe(true)
    // 过期的 nonce 不影响新的上下文
    s.getState().setInputContext('再改一次：')
    s.getState().markInputApplied(c?.nonce ?? -1)
    expect(s.getState().inputContext?.applied).toBe(false)
  })
  it('发送时把目标资源写进消息并清除上下文；clearInputContext 取消', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', opts)
    s.getState().setInputContext('两列布局', { kind: 'Form', name: 'deal_default', title: '商机表单' })
    await s.getState().send('两列布局')
    const input = (api.send as unknown as { mock: { calls: unknown[][] } }).mock.calls[0]?.[1] as { message: string }
    expect(input.message).toBe('（针对 Form/deal_default「商机表单」）两列布局')
    expect(s.getState().inputContext).toBeUndefined()
    s.getState().setInputContext('x', { kind: 'View', name: 'v' })
    s.getState().clearInputContext()
    expect(s.getState().inputContext).toBeUndefined()
  })
})

describe('未保存的新会话（走查：停止或出错后 "会话不存在"）', () => {
  const errorEvent = {
    type: 'error',
    error: { code: 'unavailable', message: '模型服务出错', retryable: true },
  } as AssistantStreamEvent

  it('新会话首轮出错且未保存（没有 done）：回到新对话，历史中不留这条会话，下一条消息新建会话', async () => {
    const calls: unknown[] = []
    let first = true
    const api = fakeApi({
      send: async function* (_app, input) {
        calls.push(input)
        if (first) {
          first = false
          yield { type: 'conversation', conversationId: 'ghost', title: 'x' } as AssistantStreamEvent
          yield errorEvent
          return
        }
        yield { type: 'conversation', conversationId: 'real', title: 'y' } as AssistantStreamEvent
        yield { type: 'done', messageId: 'real:2' } as AssistantStreamEvent
      },
    })
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().init()
    await s.getState().send('第一条')
    expect(s.getState().conversationId).toBeUndefined()
    expect(s.getState().conversations.map((c) => c.id)).not.toContain('ghost')
    expect(s.getState().messages[1]).toMatchObject({ status: 'error' })
    await s.getState().send('第二条')
    expect(calls[1]).not.toHaveProperty('conversationId')
    expect(s.getState().conversationId).toBe('real')
  })

  it('新会话首轮出错但已保存（done 之后 error，ADR-037）：保留会话', async () => {
    const api = fakeApi({
      send: async function* () {
        yield { type: 'conversation', conversationId: 'c9' } as AssistantStreamEvent
        yield { type: 'done', messageId: 'c9:2' } as AssistantStreamEvent
        yield errorEvent
      },
    })
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().send('x')
    expect(s.getState().conversationId).toBe('c9')
    // 已保存的轮次不提供 "重试"（提议卡片上有 "继续生成"）
    expect(s.getState().canRetry).toBe(false)
  })

  it('新会话首轮被停止：保留会话 ID（服务端继续执行并保存）；之后服务端仍说会话不存在时，自动改为新建会话重发', async () => {
    const calls: Array<Record<string, unknown>> = []
    const api = fakeApi({
      send: async function* (_app, input, signal) {
        calls.push(input as unknown as Record<string, unknown>)
        if (calls.length === 1) {
          yield { type: 'conversation', conversationId: 'pending' } as AssistantStreamEvent
          await new Promise<void>((r) => signal?.addEventListener('abort', () => r()))
          signal?.throwIfAborted()
          return
        }
        if (input.conversationId === 'pending') {
          throw new ApiError(404, { code: 'not_found', message: '会话不存在（可能已被删除）', retryable: false })
        }
        yield { type: 'conversation', conversationId: 'fresh' } as AssistantStreamEvent
        yield { type: 'text_delta', delta: '好的' } as AssistantStreamEvent
        yield { type: 'done', messageId: 'fresh:2' } as AssistantStreamEvent
      },
    })
    const s = createAssistantStore(api, 'crm', opts)
    const p = s.getState().send('第一条')
    await vi.waitFor(() => expect(s.getState().conversationId).toBe('pending'))
    s.getState().cancel()
    await p
    expect(s.getState().conversationId).toBe('pending')
    await s.getState().send('第二条')
    expect(calls.map((c) => c.conversationId)).toEqual([undefined, 'pending', undefined])
    expect(s.getState().conversationId).toBe('fresh')
    const texts = s.getState().messages.map((m) => (m.parts[0]?.type === 'text' ? m.parts[0].text : ''))
    // 第二条只出现一次（不因重发重复）
    expect(texts.filter((x) => x === '第二条')).toHaveLength(1)
    expect(s.getState().messages.at(-1)).toMatchObject({ status: 'complete', parts: [{ type: 'text', text: '好的' }] })
  })

  it('已确认存在的会话（来自历史或已保存）返回不存在时照常报错，不自动新建', async () => {
    const api = fakeApi({
      // biome-ignore lint/correctness/useYield: 测试流开始前即失败
      send: vi.fn(async function* () {
        throw new ApiError(404, { code: 'not_found', message: '会话不存在（可能已被删除）', retryable: false })
      }),
    })
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().open('c1')
    await s.getState().send('x')
    expect(s.getState().conversationId).toBe('c1')
    expect(api.send).toHaveBeenCalledTimes(1)
    expect(s.getState().messages.at(-1)).toMatchObject({ status: 'error', error: { code: 'not_found' } })
  })

  it('停止与网络错误结束本轮时清除自动修复与分批进度', async () => {
    const api = fakeApi({
      send: async function* (_app, _input, signal) {
        yield { type: 'fix_round', round: 1, errors: 2 } as AssistantStreamEvent
        await new Promise<void>((r) => signal?.addEventListener('abort', () => r()))
        signal?.throwIfAborted()
      },
    })
    const s = createAssistantStore(api, 'crm', opts)
    const p = s.getState().send('x')
    await vi.waitFor(() => expect(s.getState().messages[1]?.fixRound).toBeDefined())
    s.getState().cancel()
    await p
    expect(s.getState().messages[1]?.fixRound).toBeUndefined()

    const b = createAssistantStore(
      fakeApi({
        send: async function* () {
          yield { type: 'batch', batch: 1, final: false, errors: 0, pending: 1 } as AssistantStreamEvent
          throw new TypeError('Failed to fetch')
        },
      }),
      'crm',
      opts,
    )
    await b.getState().send('x')
    expect(b.getState().messages[1]).toMatchObject({ status: 'error' })
    expect(b.getState().messages[1]?.progress).toBeUndefined()
  })

  it('停止之后下一轮成功：从服务端重新读取会话，补上后台完成的那一轮', async () => {
    let n = 0
    const api = fakeApi({
      send: async function* (_app, _input, signal) {
        n++
        if (n === 1) {
          yield { type: 'conversation', conversationId: 'c5' } as AssistantStreamEvent
          yield { type: 'done', messageId: 'c5:2' } as AssistantStreamEvent
          return
        }
        if (n === 2) {
          await new Promise<void>((r) => signal?.addEventListener('abort', () => r()))
          signal?.throwIfAborted()
          return
        }
        yield { type: 'conversation', conversationId: 'c5' } as AssistantStreamEvent
        yield { type: 'done', messageId: 'c5:6' } as AssistantStreamEvent
      },
      get: vi.fn(async () => ({
        id: 'c5',
        title: 't',
        messages: [
          { id: 'c5:1', role: 'user' as const, createdAt: 'z', parts: [{ type: 'text' as const, text: '一' }] },
          { id: 'c5:2', role: 'assistant' as const, createdAt: 'z', parts: [] },
          { id: 'c5:3', role: 'user' as const, createdAt: 'z', parts: [{ type: 'text' as const, text: '二' }] },
          {
            id: 'c5:4',
            role: 'assistant' as const,
            createdAt: 'z',
            parts: [{ type: 'text' as const, text: '后台完成' }],
          },
          { id: 'c5:5', role: 'user' as const, createdAt: 'z', parts: [{ type: 'text' as const, text: '三' }] },
          { id: 'c5:6', role: 'assistant' as const, createdAt: 'z', parts: [] },
        ],
      })),
    })
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().send('一')
    const p = s.getState().send('二')
    await vi.waitFor(() => expect(s.getState().running).toBe(true))
    s.getState().cancel()
    await p
    expect(s.getState().messages.some((m) => m.status === 'incomplete')).toBe(true)
    await s.getState().send('三')
    expect(api.get).toHaveBeenCalledWith('crm', 'c5')
    expect(s.getState().messages).toHaveLength(6)
    expect(s.getState().messages[3]).toMatchObject({ status: 'complete', parts: [{ text: '后台完成' }] })
  })
})

describe('retry（最后一轮出错后重试）', () => {
  it('去掉出错的那一轮（用户消息与助手的错误）再重发，界面不出现重复的用户消息', async () => {
    let n = 0
    const api = fakeApi({
      send: async function* () {
        n++
        if (n === 1) {
          yield {
            type: 'error',
            error: { code: 'unavailable', message: '模型服务出错', retryable: true },
          } as AssistantStreamEvent
          return
        }
        yield { type: 'conversation', conversationId: 'c1' } as AssistantStreamEvent
        yield { type: 'text_delta', delta: '好了' } as AssistantStreamEvent
        yield { type: 'done', messageId: 'c1:2' } as AssistantStreamEvent
      },
    })
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().send('加字段')
    expect(s.getState().messages.at(-1)?.status).toBe('error')
    expect(s.getState().canRetry).toBe(true)
    await s.getState().retry()
    expect(s.getState().canRetry).toBe(false)
    const msgs = s.getState().messages
    expect(msgs).toHaveLength(2)
    expect(msgs[0]).toMatchObject({ role: 'user', parts: [{ text: '加字段' }] })
    expect(msgs[1]).toMatchObject({ status: 'complete', parts: [{ text: '好了' }] })
  })

  it('最后一条不是出错的助手消息时什么都不做', async () => {
    const api = fakeApi()
    const s = createAssistantStore(api, 'crm', opts)
    await s.getState().send('x')
    await s.getState().retry()
    expect(api.send).toHaveBeenCalledTimes(1)
  })
})
