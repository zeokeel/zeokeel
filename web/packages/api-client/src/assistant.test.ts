import { describe, expect, it } from 'vitest'
import {
  type AssistantStreamEvent,
  answersInput,
  assistantMessageEvents,
  createAssistantApi,
  parseAssistantEvent,
  parseSse,
} from './assistant.ts'
import { createApiClient } from './client.ts'
import { ApiError } from './errors.ts'
import type { Transport } from './transport.ts'

async function* chunks(...parts: string[]): AsyncGenerator<string> {
  for (const p of parts) yield p
}

async function collect<T>(it: AsyncIterable<T>): Promise<T[]> {
  const out: T[] = []
  for await (const x of it) out.push(x)
  return out
}

function sseResponse(body: string, status = 200): Response {
  return new Response(body, { status, headers: { 'Content-Type': 'text/event-stream' } })
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

describe('parseSse', () => {
  it('按空行切分事件，支持跨块、多行 data、注释与 CRLF', async () => {
    const out = await collect(
      parseSse(
        chunks(
          ': keepalive\n\nevent: text_delta\nda',
          'ta: {"delta":"你"}\n\n',
          'event: text_delta\r\ndata: {"delta":\r\ndata: "好"}\r\n\r\n',
          'data: {"x":1}\n\n',
          'event: done\ndata: {}',
        ),
      ),
    )
    expect(out).toEqual([
      { event: 'text_delta', data: '{"delta":"你"}' },
      { event: 'text_delta', data: '{"delta":\n"好"}' },
      { event: 'message', data: '{"x":1}' },
      { event: 'done', data: '{}' },
    ])
  })
})

describe('parseAssistantEvent', () => {
  it('解析已知事件', () => {
    expect(parseAssistantEvent('text_delta', '{"delta":"a"}')).toEqual({ type: 'text_delta', delta: 'a' })
    expect(parseAssistantEvent('conversation', '{"conversationId":"c1","title":"t"}')).toEqual({
      type: 'conversation',
      conversationId: 'c1',
      title: 't',
    })
    expect(parseAssistantEvent('tool_call', '{"id":"t1","tool":"dsl.get","args":{}}')).toEqual({
      type: 'tool_call',
      id: 't1',
      tool: 'dsl.get',
      args: {},
    })
    expect(
      parseAssistantEvent(
        'tool_result',
        '{"id":"t1","ok":false,"error":{"code":"confirmation_required","message":"m"},"confirmation":{"confirmationId":"x","confirmUrl":"/confirm/x","expiresAt":"z"}}',
      ),
    ).toMatchObject({
      type: 'tool_result',
      id: 't1',
      ok: false,
      error: { code: 'confirmation_required', message: 'm', retryable: false },
      confirmation: { confirmationId: 'x' },
    })
    expect(parseAssistantEvent('done', '{"messageId":"m1"}')).toEqual({ type: 'done', messageId: 'm1' })
    expect(parseAssistantEvent('error', '{"code":"rate_limited","message":"超限"}')).toMatchObject({
      type: 'error',
      error: { code: 'rate_limited', message: '超限', retryable: true },
    })
  })

  it('未知事件、非 JSON、缺字段时返回 undefined', () => {
    expect(parseAssistantEvent('ping', '{}')).toBeUndefined()
    expect(parseAssistantEvent('text_delta', 'not json')).toBeUndefined()
    expect(parseAssistantEvent('text_delta', '{}')).toBeUndefined()
    expect(parseAssistantEvent('tool_call', '{"id":"t"}')).toBeUndefined()
  })

  it('proposal（v2）带 items、哈希、修复轮数与 publishCapability（后端 assistant.Proposal）', () => {
    const e = parseAssistantEvent(
      'proposal',
      JSON.stringify({
        proposal: {
          id: 'c1:6',
          summary: 's',
          baseContentHash: 'h0',
          candidateHash: 'h1',
          items: [
            {
              id: 'Object/a',
              kind: 'Object',
              name: 'a',
              resourceId: 'obj_1',
              title: 'A',
              group: 'model',
              change: 'modified',
              before: 'b',
              after: 'x',
              afterHash: 'hx',
              requires: [],
            },
            {
              id: 'View/v',
              kind: 'View',
              name: 'v',
              title: '',
              group: 'ui',
              change: 'added',
              after: 'y',
              requires: ['Object/a'],
            },
          ],
          validation: { errors: [{ resource: 'Object/a', line: 3, message: 'm' }], warnings: [] },
          plan: { risk: 'low', text: 't', executable: true, changes: [], plan: null, contentHash: 'h1' },
          fixRounds: 2,
          publishCapability: 'crm.dsl.publish',
        },
      }),
    )
    expect(e).toEqual({
      type: 'proposal',
      proposal: {
        id: 'c1:6',
        summary: 's',
        baseContentHash: 'h0',
        candidateHash: 'h1',
        items: [
          {
            id: 'Object/a',
            kind: 'Object',
            name: 'a',
            resourceId: 'obj_1',
            title: 'A',
            group: 'model',
            change: 'modified',
            before: 'b',
            after: 'x',
            afterHash: 'hx',
            requires: [],
          },
          {
            id: 'View/v',
            kind: 'View',
            name: 'v',
            title: '',
            group: 'ui',
            change: 'added',
            after: 'y',
            requires: ['Object/a'],
          },
        ],
        validation: { errors: [{ resource: 'Object/a', line: 3, message: 'm' }], warnings: [] },
        plan: { risk: 'low', text: 't', executable: true, changes: [], plan: null, contentHash: 'h1' },
        fixRounds: 2,
        publishCapability: 'crm.dsl.publish',
      },
    })
  })

  it('proposal 带中断原因与尚缺的部分（ADR-037）', () => {
    const e = parseAssistantEvent(
      'proposal',
      JSON.stringify({
        proposal: {
          id: 'c:3',
          items: [],
          incomplete: ['对象 a 没有 Form', 1],
          interrupted: { code: 'unavailable', message: '模型服务出错：HTTP 500', retryable: true },
        },
      }),
    )
    expect(e?.type).toBe('proposal')
    const p = (e as Extract<typeof e, { type: 'proposal' }>).proposal
    expect(p.incomplete).toEqual(['对象 a 没有 Form'])
    expect(p.interrupted).toEqual({ code: 'unavailable', message: '模型服务出错：HTTP 500', retryable: true })
    const plain = parseAssistantEvent('proposal', '{"proposal":{"id":"c:1","items":[]}}')
    expect(plain && 'proposal' in plain && 'interrupted' in plain.proposal).toBe(false)
    expect(plain && 'proposal' in plain && 'incomplete' in plain.proposal).toBe(false)
  })

  it('proposal 规整缺省字段，丢弃结构不符的项', () => {
    const e = parseAssistantEvent(
      'proposal',
      '{"proposal":{"summary":"s","items":[{"kind":"Object","name":"a","change":"added","after":"x"},{"kind":"Object","change":"bad"}]}}',
    )
    expect(e).toEqual({
      type: 'proposal',
      proposal: {
        id: '',
        summary: 's',
        baseContentHash: '',
        candidateHash: '',
        items: [
          {
            id: 'Object/a',
            kind: 'Object',
            name: 'a',
            title: '',
            group: 'model',
            change: 'added',
            after: 'x',
            requires: [],
          },
        ],
        validation: { errors: [], warnings: [] },
        plan: null,
        fixRounds: 0,
        publishCapability: '',
      },
    })
  })

  it('question 与 fix_round（v2）', () => {
    expect(
      parseAssistantEvent(
        'question',
        '{"questions":[{"id":"q1","text":"要审批吗？","options":["是","否"],"multiple":false,"allowOther":true},{"id":"x"}]}',
      ),
    ).toEqual({
      type: 'question',
      questions: [{ id: 'q1', text: '要审批吗？', options: ['是', '否'], allowOther: true }],
    })
    expect(parseAssistantEvent('fix_round', '{"round":2,"errors":3}')).toEqual({
      type: 'fix_round',
      round: 2,
      errors: 3,
    })
    expect(parseAssistantEvent('fix_round', '{}')).toBeUndefined()
    // 输出截断引起的修复轮（ADR-032）
    expect(parseAssistantEvent('fix_round', '{"round":1,"errors":0,"truncated":true}')).toEqual({
      type: 'fix_round',
      round: 1,
      errors: 0,
      truncated: true,
    })
  })

  it('batch 与 continue_round（ADR-035）', () => {
    expect(parseAssistantEvent('batch', '{"batch":2,"final":false,"errors":1,"pending":3}')).toEqual({
      type: 'batch',
      batch: 2,
      final: false,
      errors: 1,
      pending: 3,
    })
    expect(parseAssistantEvent('batch', '{}')).toBeUndefined()
    expect(parseAssistantEvent('continue_round', '{"round":1,"max":6,"reason":"incomplete"}')).toEqual({
      type: 'continue_round',
      round: 1,
      max: 6,
      reason: 'incomplete',
    })
    expect(parseAssistantEvent('continue_round', '{"round":1,"max":6,"reason":"other"}')).toBeUndefined()
  })
})

describe('answersInput', () => {
  it('把卡片的回答（选项与自填混合）转换为 chat 的 answers：选项进 choices，其余合并为 other', () => {
    expect(
      answersInput(
        [
          { id: 'q1', text: 'a', options: ['是', '否'] },
          { id: 'q2', text: 'b', options: ['甲', '乙'], multiple: true, allowOther: true },
          { id: 'q3', text: 'c' },
        ],
        { q1: ['是'], q2: ['甲', '丙'], q3: ['自由回答'] },
      ),
    ).toEqual([
      { questionId: 'q1', choices: ['是'] },
      { questionId: 'q2', choices: ['甲'], other: '丙' },
      { questionId: 'q3', choices: [], other: '自由回答' },
    ])
  })
})

const PROPOSAL = {
  id: 'c1:2',
  summary: 's',
  baseContentHash: 'h0',
  candidateHash: 'h1',
  items: [],
  validation: { errors: [], warnings: [] },
  plan: null,
  fixRounds: 0,
  publishCapability: '',
}

describe('assistantMessageEvents', () => {
  it('把完整的一轮回复转换为事件序列（非流式响应）', () => {
    const ev = assistantMessageEvents({
      conversationId: 'c1',
      message: {
        id: 'm1',
        role: 'assistant',
        createdAt: 'z',
        parts: [
          { type: 'text', text: 'hi' },
          { type: 'tool_call', id: 't1', tool: 'dsl.get', args: {}, ok: true, result: { a: 1 } },
          {
            type: 'proposal',
            proposal: PROPOSAL,
          },
          { type: 'question', questions: [{ id: 'q', text: '?' }] },
        ],
      },
    })
    expect(ev).toEqual<AssistantStreamEvent[]>([
      { type: 'conversation', conversationId: 'c1' },
      { type: 'text_delta', delta: 'hi' },
      { type: 'tool_call', id: 't1', tool: 'dsl.get', args: {} },
      { type: 'tool_result', id: 't1', ok: true, result: { a: 1 } },
      { type: 'proposal', proposal: PROPOSAL },
      { type: 'question', questions: [{ id: 'q', text: '?' }] },
      { type: 'done', messageId: 'm1' },
    ])
  })
})

describe('createAssistantApi', () => {
  function setup(respond: (url: string, init: RequestInit) => Response) {
    const calls: Array<{ url: string; init: RequestInit; body: unknown }> = []
    const transport: Transport = async (url, init) => {
      calls.push({ url, init, body: init.body ? JSON.parse(String(init.body)) : undefined })
      return respond(url, init)
    }
    const client = createApiClient({ transport })
    return { calls, api: createAssistantApi({ client, transport }) }
  }

  it('send 调用 <app>.assistant.chat（只发送一轮，不带 op）并按 SSE 解析', async () => {
    const { calls, api } = setup(() =>
      sseResponse(
        'event: conversation\ndata: {"conversationId":"c9"}\n\nevent: text_delta\ndata: {"delta":"好"}\n\nevent: done\ndata: {}\n\n',
      ),
    )
    const out = await collect(api.send('crm', { message: '加个字段' }))
    expect(calls[0]?.url).toBe('/api/call/crm.assistant.chat')
    expect(calls[0]?.init.method).toBe('POST')
    expect((calls[0]?.init.headers as Record<string, string> | undefined)?.Accept).toContain('text/event-stream')
    expect(calls[0]?.body).toEqual({ message: '加个字段' })
    expect(out).toEqual([
      { type: 'conversation', conversationId: 'c9' },
      { type: 'text_delta', delta: '好' },
      { type: 'done' },
    ])
  })

  it('send 透传 allowDataQuery', async () => {
    const { calls, api } = setup(() => sseResponse('event: done\ndata: {}\n\n'))
    await collect(api.send('crm', { message: '查一下', allowDataQuery: true }))
    expect(calls[0]?.body).toEqual({ message: '查一下', allowDataQuery: true })
  })

  it('send 透传 mode（数据问答，第 14.10 节）', async () => {
    const { calls, api } = setup(() => sseResponse('event: done\ndata: {}\n\n'))
    await collect(api.send('crm', { message: '上月签了多少合同', mode: 'data' }))
    expect(calls[0]?.body).toEqual({ message: '上月签了多少合同', mode: 'data' })
  })

  it('send 透传追问的回答与 allowTestWrites（v2）', async () => {
    const { calls, api } = setup(() => sseResponse('event: done\ndata: {}\n\n'))
    await collect(
      api.send('crm', {
        conversationId: 'c1',
        message: '',
        answers: [{ questionId: 'q1', choices: ['是'] }],
        allowTestWrites: true,
      }),
    )
    expect(calls[0]?.body).toEqual({
      conversationId: 'c1',
      message: '',
      answers: [{ questionId: 'q1', choices: ['是'] }],
      allowTestWrites: true,
    })
  })

  it('send 收到 JSON 响应时按完整回复转换', async () => {
    const { api } = setup(() =>
      jsonResponse({
        conversationId: 'c1',
        message: { id: 'm', role: 'assistant', createdAt: 'z', parts: [{ type: 'text', text: 'x' }] },
      }),
    )
    const out = await collect(api.send('crm', { conversationId: 'c1', message: 'q' }))
    expect(out.map((e) => e.type)).toEqual(['conversation', 'text_delta', 'done'])
  })

  it('send 的错误响应抛出 ApiError', async () => {
    const { api } = setup(() => jsonResponse({ code: 'unavailable', message: '助手未配置' }, 503))
    await expect(collect(api.send('crm', { message: 'q' }))).rejects.toBeInstanceOf(ApiError)
  })

  it('非法应用标识直接拒绝', async () => {
    const { api } = setup(() => jsonResponse({}))
    await expect(collect(api.send('Bad App', { message: 'q' }))).rejects.toBeInstanceOf(TypeError)
  })

  it('status / list / get / remove 调用各自的能力', async () => {
    const { calls, api } = setup((url) => {
      if (url.endsWith('.assistant.status')) return jsonResponse({ configured: false })
      if (url.endsWith('.conversation.list')) return jsonResponse({ items: [{ id: 'c1', title: 't', updatedAt: 'z' }] })
      if (url.endsWith('.conversation.get')) return jsonResponse({ id: 'c1', title: 't', messages: [] })
      return jsonResponse({})
    })
    expect(await api.status('crm')).toEqual({ configured: false })
    expect(await api.list('crm')).toEqual([{ id: 'c1', title: 't', updatedAt: 'z' }])
    expect(await api.get('crm', 'c1')).toEqual({ id: 'c1', title: 't', messages: [] })
    await api.remove('crm', 'c1')
    expect(calls.map((c) => [c.url, c.body])).toEqual([
      ['/api/call/crm.assistant.status', {}],
      ['/api/call/crm.assistant.conversation.list', {}],
      ['/api/call/crm.assistant.conversation.get', { conversationId: 'c1' }],
      ['/api/call/crm.assistant.conversation.delete', { conversationId: 'c1' }],
    ])
  })

  it('会话操作同样拒绝非法应用标识', async () => {
    const { api } = setup(() => jsonResponse({}))
    await expect(api.list('Bad App')).rejects.toBeInstanceOf(TypeError)
  })
})

describe('createAssistantApi 网络错误', () => {
  it('连接失败映射为 unavailable', async () => {
    const transport: Transport = async () => {
      throw new TypeError('network')
    }
    const api = createAssistantApi({ client: createApiClient({ transport }), transport })
    await expect(collect(api.send('crm', { message: 'q' }))).rejects.toMatchObject({ code: 'unavailable' })
  })
})
