import { describe, expect, it } from 'vitest'
import {
  type BotTrialEvent,
  botGapDraft,
  botTrial,
  convertBotGap,
  createBot,
  listBotGaps,
  saveBotChannel,
} from './bots.ts'
import type { createApiClient } from './client.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined }

function fakeClient(result: unknown = {}) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>) {
      calls.push({ cap, args })
      return result
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

function sseResponse(body: string, status = 200): Response {
  const enc = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(c) {
      // 拆成两段，验证跨块解析
      const half = Math.floor(body.length / 2)
      c.enqueue(enc.encode(body.slice(0, half)))
      c.enqueue(enc.encode(body.slice(half)))
      c.close()
    },
  })
  return new Response(stream, { status, headers: { 'Content-Type': 'text/event-stream' } })
}

async function collect(it: AsyncIterable<BotTrialEvent>): Promise<BotTrialEvent[]> {
  const out: BotTrialEvent[] = []
  for await (const e of it) out.push(e)
  return out
}

describe('企业机器人 api-client（第 23 章 6.2，ADR-391～396）', () => {
  it('新建：参数原样传给 platform.bot.create', async () => {
    const { client, calls } = fakeClient({ id: 'b1' })
    await createBot(client, { name: '人事小助手', kbIds: ['k1'], audience: 'internal' })
    expect(calls[0]).toEqual({
      cap: 'platform.bot.create',
      args: { name: '人事小助手', kbIds: ['k1'], audience: 'internal' },
    })
  })

  it('渠道保存：机密为空串的项不发送（保持原值）', async () => {
    const { client, calls } = fakeClient({})
    await saveBotChannel(client, { botId: 'b1', kind: 'mp', enabled: true, secrets: { token: '', aesKey: 'k' } })
    expect(calls[0]?.args).toEqual({ botId: 'b1', kind: 'mp', enabled: true, secrets: { aesKey: 'k' } })
  })

  it('没答上来的问题：按机器人或按知识库查询', async () => {
    const { client, calls } = fakeClient({ items: [] })
    await listBotGaps(client, { kbId: 'k1' })
    await listBotGaps(client, { botId: 'b1', status: 'converted' })
    expect(calls.map((c) => c.args)).toEqual([{ kbId: 'k1' }, { botId: 'b1', status: 'converted' }])
    await convertBotGap(client, { id: 'g1', kbId: 'k1', title: 't', text: 'x' })
    expect(calls[2]?.cap).toBe('platform.bot.gap.convert')
  })

  it('补进知识库的草稿：标题取问题（最长 60 字），正文为问答格式，答案留给管理员填写', () => {
    expect(botGapDraft('  加班费怎么算？ ')).toEqual({ title: '加班费怎么算？', text: '问：加班费怎么算？\n答：' })
    expect(botGapDraft('长'.repeat(80)).title).toHaveLength(60)
  })

  it('试用：流式 delta 后返回结果', async () => {
    const body =
      'event: delta\ndata: {"text":"满 1 年"}\n\n' +
      ': ping\n\n' +
      'event: delta\ndata: {"text":" 5 天。"}\n\n' +
      'event: result\ndata: {"messageId":"m1","text":"满 1 年 5 天。","citations":[{"kbId":"k","path":"a","title":"年假","link":"/x"}],"answered":true}\n\n'
    let sent: RequestInit | undefined
    const events = await collect(
      botTrial(
        { botId: 'b1', sessionId: 's', text: '年假' },
        {
          transport: async (_url, init) => {
            sent = init
            return sseResponse(body)
          },
        },
      ),
    )
    expect(events).toEqual([
      { type: 'delta', text: '满 1 年' },
      { type: 'delta', text: ' 5 天。' },
      {
        type: 'result',
        result: {
          messageId: 'm1',
          text: '满 1 年 5 天。',
          citations: [{ kbId: 'k', path: 'a', title: '年假', link: '/x' }],
          answered: true,
        },
      },
    ])
    expect(JSON.parse(String(sent?.body))).toMatchObject({ botId: 'b1', sessionId: 's', text: '年假' })
    expect((sent?.headers ?? {}) as Record<string, string>).toHaveProperty('Accept')
    expect(((sent?.headers ?? {}) as Record<string, string>).Accept).toContain('text/event-stream')
  })

  it('试用：服务端直接返回 JSON（没有流）时也给出结果；错误响应抛出 ApiError', async () => {
    const json = { messageId: 'm2', text: '没查到', citations: [], answered: false }
    const events = await collect(
      botTrial(
        { botId: 'b1', sessionId: 's', text: 'x' },
        {
          transport: async () =>
            new Response(JSON.stringify(json), { status: 200, headers: { 'Content-Type': 'application/json' } }),
        },
      ),
    )
    expect(events).toEqual([{ type: 'result', result: json }])
    await expect(
      collect(
        botTrial(
          { botId: 'b1', sessionId: 's', text: 'x' },
          {
            transport: async () =>
              new Response(JSON.stringify({ code: 'forbidden', message: '只有平台管理员可以管理企业机器人' }), {
                status: 403,
                headers: { 'Content-Type': 'application/json' },
              }),
          },
        ),
      ),
    ).rejects.toMatchObject({ code: 'forbidden' })
  })

  it('试用：流中途的 error 事件抛出', async () => {
    const body = 'event: delta\ndata: {"text":"a"}\n\nevent: error\ndata: {"code":"internal","message":"出错了"}\n\n'
    await expect(
      collect(botTrial({ botId: 'b', sessionId: 's', text: 'x' }, { transport: async () => sseResponse(body) })),
    ).rejects.toMatchObject({
      code: 'internal',
    })
  })
})
