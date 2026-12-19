import { describe, expect, it } from 'vitest'
import type { createApiClient } from './client.ts'
import { ApiError } from './errors.ts'
import {
  answerAgentTask,
  cancelAgentTask,
  conversationDayGroups,
  deleteAssistantConversation,
  getAgentTask,
  getAgentTaskEvents,
  getAssistantConversation,
  getMyRuntime,
  listAgentTasks,
  listAssistantConversations,
  listAssistantFiles,
  personalChat,
  resolveAgentTaskEffect,
  resumeAgentTask,
  revokeAgentGrant,
  revokeCommandRule,
  streamTaskEvents,
  type TaskStreamEvent,
  uploadAssistantFile,
} from './personalAssistant.ts'
import type { Transport } from './transport.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

async function collect<T>(it: AsyncIterable<T>): Promise<T[]> {
  const out: T[] = []
  for await (const x of it) out.push(x)
  return out
}

function sseResponse(body: string, status = 200): Response {
  return new Response(body, { status, headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } })
}
function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

describe('个人助理能力调用（platform.assistant.personal.chat / platform.agent.task.*）', () => {
  it('personalChat：只发送有值的可选字段；透传幂等键与 signal', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.personal.chat': () => ({ conversationId: 'c1', taskId: 't1', stream: true }),
    })
    const ac = new AbortController()
    const out = await personalChat(
      client,
      {
        conversationId: 'c1',
        message: '帮我整理合同',
        pastedFrom: 'text/plain',
        scope: { caps: ['crm.customer.list'] },
        context: { app: 'crm' },
      },
      { idempotencyKey: 'k1', signal: ac.signal },
    )
    expect(out).toEqual({ conversationId: 'c1', taskId: 't1', stream: true })
    expect(calls[0]).toEqual({
      cap: 'platform.assistant.personal.chat',
      args: {
        conversationId: 'c1',
        message: '帮我整理合同',
        scope: { caps: ['crm.customer.list'] },
        context: { app: 'crm' },
        pastedFrom: 'text/plain',
      },
      opts: { idempotencyKey: 'k1', signal: ac.signal },
    })
    // 新对话 + 空 scope/context 不发送空字段
    await personalChat(client, { message: 'hi', scope: { caps: [] }, context: {} })
    expect(calls[1]).toEqual({
      cap: 'platform.assistant.personal.chat',
      args: { message: 'hi' },
      opts: {},
    })
  })

  it('personalChat 透传附件（ADR-431）：只发 path 与 name；空数组不发送', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.personal.chat': () => ({ conversationId: 'c1', taskId: 't1', stream: true }),
    })
    await personalChat(client, {
      message: '',
      attachments: [
        { path: 'uploads/a.png', name: 'a.png', size: 10, mediaType: 'image/png', kind: 'image' },
        { path: 'uploads/b.pdf', name: 'b.pdf' },
      ],
    })
    await personalChat(client, { message: 'hi', attachments: [] })
    expect(calls[0]?.args).toEqual({
      message: '',
      attachments: [
        { path: 'uploads/a.png', name: 'a.png' },
        { path: 'uploads/b.pdf', name: 'b.pdf' },
      ],
    })
    expect(calls[1]?.args).toEqual({ message: 'hi' })
  })

  it('personalChat 透传粘贴标记 pastedFrom（clipboard / clipboard:url），后端据此按 console_paste → autonomous 判定', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.personal.chat': () => ({ conversationId: 'c1', taskId: 't1', stream: true }),
    })
    await personalChat(client, { message: '粘贴的外部内容', pastedFrom: 'clipboard' })
    await personalChat(client, {
      conversationId: 'c1',
      message: '粘贴的外部链接',
      pastedFrom: 'clipboard:https://example.com/doc',
    })
    expect(calls.map((c) => c.args)).toEqual([
      { message: '粘贴的外部内容', pastedFrom: 'clipboard' },
      {
        conversationId: 'c1',
        message: '粘贴的外部链接',
        pastedFrom: 'clipboard:https://example.com/doc',
      },
    ])
  })

  it('resumeAgentTask：默认 acknowledgeEffects=true（B2 确认副作用后继续），透传幂等键；可显式 false', async () => {
    const { client, calls } = fakeClient({
      'platform.agent.task.resume': () => ({ taskId: 't1', state: 'running' }),
    })
    const ac = new AbortController()
    expect(await resumeAgentTask(client, 't1', { idempotencyKey: 'r1', signal: ac.signal })).toEqual({
      taskId: 't1',
      state: 'running',
    })
    await resumeAgentTask(client, 't1', { acknowledgeEffects: true, idempotencyKey: 'r2' })
    await resumeAgentTask(client, 't1', { acknowledgeEffects: false })
    expect(calls).toEqual([
      {
        cap: 'platform.agent.task.resume',
        args: { taskId: 't1', acknowledgeEffects: true },
        opts: { idempotencyKey: 'r1', signal: ac.signal },
      },
      {
        cap: 'platform.agent.task.resume',
        args: { taskId: 't1', acknowledgeEffects: true },
        opts: { idempotencyKey: 'r2' },
      },
      {
        cap: 'platform.agent.task.resume',
        args: { taskId: 't1', acknowledgeEffects: false },
        opts: {},
      },
    ])
  })

  it('任务 list/get/events(answer/cancel)：参数与 follow=false 快照', async () => {
    const { client, calls } = fakeClient({
      'platform.agent.task.list': () => ({ items: [], nextCursor: 'c2' }),
      'platform.agent.task.get': () => ({ id: 't1', turns: [], artifacts: null, egress: [] }),
      'platform.agent.task.events': () => ({ taskId: 't1', state: 'running', lastSeq: 0, events: [] }),
      'platform.agent.task.answer': () => ({ taskId: 't1', state: 'running' }),
      'platform.agent.task.cancel': () => ({ taskId: 't1', state: 'cancelled' }),
    })
    await listAgentTasks(client, { limit: 10, cursor: 'c1' })
    await getAgentTask(client, 't1')
    const snap = await getAgentTaskEvents(client, 't1')
    expect(snap.state).toBe('running')
    await answerAgentTask(client, 't1', { q1: 'Q4', q2: ['A', 'B'] }, { idempotencyKey: 'a1' })
    await cancelAgentTask(client, 't1', { idempotencyKey: 'x1' })
    expect(calls.map((c) => [c.cap, c.args, c.opts])).toEqual([
      ['platform.agent.task.list', { limit: 10, cursor: 'c1' }, {}],
      ['platform.agent.task.get', { taskId: 't1' }, {}],
      ['platform.agent.task.events', { taskId: 't1', follow: false }, {}],
      ['platform.agent.task.answer', { taskId: 't1', answers: { q1: 'Q4', q2: ['A', 'B'] } }, { idempotencyKey: 'a1' }],
      ['platform.agent.task.cancel', { taskId: 't1' }, { idempotencyKey: 'x1' }],
    ])
  })
})

describe('revokeAgentGrant（ADR-476、481）', () => {
  it('调用 platform.agent.grant.revoke，带幂等键', async () => {
    const { client, calls } = fakeClient({
      'platform.agent.grant.revoke': () => ({ taskId: 't1', revoked: true }),
    })
    const out = await revokeAgentGrant(client, 't1', { idempotencyKey: 'g1' })
    expect(out.revoked).toBe(true)
    expect(calls.map((c) => [c.cap, c.args, c.opts])).toEqual([
      ['platform.agent.grant.revoke', { taskId: 't1' }, { idempotencyKey: 'g1' }],
    ])
  })
})

describe('streamTaskEvents：SSE 事件解析与终态', () => {
  const ev = (seq: number, type: string, payload: Record<string, unknown> = {}) =>
    `event: task_event\ndata: ${JSON.stringify({ taskId: 't1', seq, at: `2026-12-14T09:00:0${seq}Z`, type, payload })}\n\n`

  it('按序产出 task_event，并以 result 结束；请求带 Accept: text/event-stream 与 follow=true', async () => {
    const seen: RequestInit[] = []
    const transport: Transport = async (_url, init) => {
      seen.push(init)
      return sseResponse(
        ': ping\n\n' +
          ev(1, 'turn_started', { seq: 1 }) +
          ev(2, 'assistant_message', { seq: 1, text: '好的' }) +
          'event: result\ndata: {"taskId":"t1","state":"done","lastSeq":2}\n\n',
      )
    }
    const out = await collect(streamTaskEvents('t1', { since: 0, transport }))
    expect(out.map((x: TaskStreamEvent) => x.type)).toEqual(['task_event', 'task_event', 'result'])
    expect(out[0]).toEqual({
      type: 'task_event',
      event: { taskId: 't1', seq: 1, at: '2026-12-14T09:00:01Z', type: 'turn_started', payload: { seq: 1 } },
    })
    expect(out[2]).toEqual({ type: 'result', result: { taskId: 't1', state: 'done', lastSeq: 2 } })
    const init = seen[0] as RequestInit
    expect(init.method).toBe('POST')
    expect(init.credentials).toBe('same-origin')
    expect((init.headers as Record<string, string>).Accept).toBe('text/event-stream')
    expect(JSON.parse(String(init.body))).toEqual({ taskId: 't1', since: 0, follow: true })
  })

  it('重连时透传 since；非流式快照 JSON 也能转为事件+result', async () => {
    const bodies: unknown[] = []
    const transport: Transport = async (_url, init) => {
      bodies.push(JSON.parse(String(init.body)))
      return jsonResponse({
        taskId: 't1',
        state: 'done',
        lastSeq: 3,
        events: [
          { taskId: 't1', seq: 2, at: '2026-12-14T09:00:02Z', type: 'assistant_message', payload: { text: 'hi' } },
          { taskId: 't1', seq: 3, at: '2026-12-14T09:00:03Z', type: 'state_change', payload: { to: 'done' } },
        ],
      })
    }
    const out = await collect(streamTaskEvents('t1', { since: 1, transport }))
    expect(bodies[0]).toEqual({ taskId: 't1', since: 1, follow: true })
    expect(out.map((x) => x.type)).toEqual(['task_event', 'task_event', 'result'])
    expect(out[2]).toEqual({ type: 'result', result: { taskId: 't1', state: 'done', lastSeq: 3 } })
  })

  it('流开始前 4xx 返回 ApiError（not_found）；流中 event: error 抛 ApiError；网络错误抛 retryable unavailable', async () => {
    const notFound: Transport = async () =>
      jsonResponse({ code: 'not_found', message: '任务不存在', retryable: false }, 404)
    await expect(collect(streamTaskEvents('t1', { transport: notFound }))).rejects.toMatchObject({
      name: 'ApiError',
      status: 404,
      code: 'not_found',
    })

    const midError: Transport = async () =>
      sseResponse(
        ev(1, 'turn_started') +
          'event: error\ndata: {"code":"unavailable","message":"事件流中断","retryable":true}\n\n',
      )
    await expect(collect(streamTaskEvents('t1', { transport: midError }))).rejects.toMatchObject({
      code: 'unavailable',
      body: { retryable: true },
    })

    const offline: Transport = async () => {
      throw new TypeError('fetch failed')
    }
    const err = await collect(streamTaskEvents('t1', { transport: offline })).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).status).toBe(0)
    expect((err as ApiError).code).toBe('unavailable')
    expect((err as ApiError).body.retryable).toBe(true)
  })
})

describe('工作台新能力的封装（会话、文件、本人运行环境）', () => {
  it('参数透传：conversation.get / file.list(taskId) / file.upload 幂等键 / runtime.mine', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.conversation.get': () => ({ id: 'c1', messages: [], tasks: [] }),
      'platform.assistant.file.list': () => ({ workspace: { available: true }, items: [], truncated: false }),
      'platform.assistant.file.upload': () => ({ path: 'uploads/a.txt' }),
      'platform.runtime.mine': () => ({
        enabled: true,
        workspace: { usedMB: 10, limitMB: 100, full: false },
        runtimes: [],
      }),
    })
    await getAssistantConversation(client, 'c1')
    await listAssistantFiles(client, { taskId: 't1' })
    await listAssistantFiles(client, { all: true })
    await uploadAssistantFile(client, { name: 'a.txt', contentBase64: 'YQ==' }, { idempotencyKey: 'k1' })
    const mine = await getMyRuntime(client)
    expect(mine.workspace.limitMB).toBe(100)
    expect(calls.map((c) => [c.cap, c.args])).toEqual([
      ['platform.assistant.conversation.get', { conversationId: 'c1' }],
      ['platform.assistant.file.list', { taskId: 't1' }],
      ['platform.assistant.file.list', { all: true }],
      ['platform.assistant.file.upload', { name: 'a.txt', contentBase64: 'YQ==' }],
      ['platform.runtime.mine', {}],
    ])
    expect(calls[3]?.opts).toMatchObject({ idempotencyKey: 'k1' })
  })
})

describe('对话列表：搜索与按日期分组（r8rail，ADR-424）', () => {
  it('q 去掉首尾空白后透传；空白不传', async () => {
    const { client, calls } = fakeClient({ 'platform.assistant.conversation.list': () => ({ items: [] }) })
    await listAssistantConversations(client)
    await listAssistantConversations(client, { q: ' 合同 ', limit: 50 })
    await listAssistantConversations(client, { q: '   ' })
    expect(calls.map((c) => c.args)).toEqual([{ limit: 30 }, { limit: 50, q: '合同' }, { limit: 30 }])
  })

  it('今天 / 昨天 / 更早三组（本地日期），组内保持服务端顺序，空组省略；时间无效的归入更早', () => {
    const now = new Date(2026, 11, 15, 15, 0)
    const c = (id: string, d: Date | string) => ({ id, updatedAt: typeof d === 'string' ? d : d.toISOString() })
    const items = [
      c('a', new Date(2026, 11, 15, 9, 0)),
      c('b', new Date(2026, 11, 14, 22, 0)),
      c('c', new Date(2026, 11, 10, 8, 0)),
      c('d', 'bad'),
      c('e', new Date(2026, 11, 15, 0, 0)),
    ]
    const g = conversationDayGroups(items, now)
    expect(g.map((x) => [x.key, x.items.map((i) => i.id)])).toEqual([
      ['today', ['a', 'e']],
      ['yesterday', ['b']],
      ['earlier', ['c', 'd']],
    ])
    expect(conversationDayGroups([items[2] as (typeof items)[number]], now).map((x) => x.key)).toEqual(['earlier'])
    expect(conversationDayGroups([], now)).toEqual([])
  })
})

describe('会话级命令许可（ADR-242）', () => {
  it('command_rule.revoke {conversationId} 带幂等键；conversation.get 透出 commandRule', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.command_rule.revoke': () => ({ conversationId: 'c1', revoked: true }),
      'platform.assistant.conversation.get': () => ({
        id: 'c1',
        messages: [],
        tasks: [],
        commandRule: { allowCommands: true, grantedAt: '2026-12-15T08:00:00Z' },
      }),
    })
    const conv = await getAssistantConversation(client, 'c1')
    expect(conv.commandRule?.allowCommands).toBe(true)
    expect(await revokeCommandRule(client, 'c1', { idempotencyKey: 'k' })).toEqual({
      conversationId: 'c1',
      revoked: true,
    })
    expect(calls[1]).toMatchObject({
      cap: 'platform.assistant.command_rule.revoke',
      args: { conversationId: 'c1' },
      opts: { idempotencyKey: 'k' },
    })
  })
})

describe('中断命令处理与删除会话', () => {
  it('resolve_effect {taskId, action} 与 conversation.delete {conversationId} 带幂等键', async () => {
    const { client, calls } = fakeClient({
      'platform.agent.task.resolve_effect': () => ({ taskId: 't1', state: 'running' }),
      'platform.assistant.conversation.delete': () => ({ conversationId: 'c1', deleted: true }),
    })
    expect(await resolveAgentTaskEffect(client, 't1', 'skip', { idempotencyKey: 'k' })).toEqual({
      taskId: 't1',
      state: 'running',
    })
    await deleteAssistantConversation(client, 'c1', { idempotencyKey: 'k2' })
    expect(calls.map((c) => [c.cap, c.args, c.opts?.idempotencyKey])).toEqual([
      ['platform.agent.task.resolve_effect', { taskId: 't1', action: 'skip' }, 'k'],
      ['platform.assistant.conversation.delete', { conversationId: 'c1' }, 'k2'],
    ])
  })
})
