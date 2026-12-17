import { describe, expect, it } from 'vitest'
import { ApiError } from './errors.ts'
import { decodeSseBody, parseJsonText, parseSse, type StreamCallResult, streamCall } from './sse.ts'
import type { Transport } from './transport.ts'

async function* chunks(...parts: string[]): AsyncGenerator<string> {
  for (const p of parts) yield p
}

async function collect<T>(it: AsyncIterable<T>): Promise<T[]> {
  const out: T[] = []
  for await (const x of it) out.push(x)
  return out
}

describe('parseSse', () => {
  it('解析 event / data、多行 data、注释与缺省 event 名', async () => {
    const events = await collect(
      parseSse(
        chunks(
          'event: delta\ndata: {"text":"a"}\n\n',
          ': ping\n\n',
          'data: 第一行\ndata: 第二行\n\n',
          'id: 1\nretry: 500\nevent: done\ndata: {}\n\n',
        ),
      ),
    )
    expect(events).toEqual([
      { event: 'delta', data: '{"text":"a"}' },
      { event: 'message', data: '第一行\n第二行' },
      { event: 'done', data: '{}' },
    ])
  })

  it('跨块拆分 CRLF / 行尾 / 多字节文本也能正确解析', async () => {
    const events = await collect(parseSse(chunks('event: delta\r', '\ndata: {"text":"你', '好"}\r', '\n\r', '\n')))
    expect(events).toEqual([{ event: 'delta', data: '{"text":"你好"}' }])
  })

  it('末尾没有空行时也 flush 未完成的事件', async () => {
    const events = await collect(parseSse(chunks('event: x\ndata: 1')))
    expect(events).toEqual([{ event: 'x', data: '1' }])
  })
})

describe('decodeSseBody', () => {
  it('按 UTF-8 流式解码（多字节字符跨块不丢）', async () => {
    const bytes = new TextEncoder().encode('event: delta\ndata: {"text":"你好"}\n\n')
    const stream = new ReadableStream<Uint8Array>({
      start(c) {
        // 在 "你" 的 3 字节中间切开
        c.enqueue(bytes.slice(0, 26))
        c.enqueue(bytes.slice(26))
        c.close()
      },
    })
    const text = (await collect(decodeSseBody(stream))).join('')
    expect(text).toBe('event: delta\ndata: {"text":"你好"}\n\n')
    expect(await collect(parseSse(chunks(text)))).toEqual([{ event: 'delta', data: '{"text":"你好"}' }])
  })

  it('空响应体不产出文本', async () => {
    const stream = new ReadableStream<Uint8Array>({ start: (c) => c.close() })
    expect(await collect(decodeSseBody(stream))).toEqual([])
  })
})

describe('parseJsonText', () => {
  it('合法 JSON 解析；空串与非法 JSON 返回 undefined', () => {
    expect(parseJsonText('{"a":1}')).toEqual({ a: 1 })
    expect(parseJsonText('null')).toBeNull()
    expect(parseJsonText('')).toBeUndefined()
    expect(parseJsonText('not json')).toBeUndefined()
  })
})

describe('streamCall', () => {
  const init: RequestInit = {
    method: 'POST',
    headers: { Accept: 'text/event-stream', 'Content-Type': 'application/json' },
    body: '{"x":1}',
  }

  it('SSE 响应返回流与 requestId，可继续用 parseSse + decodeSseBody 读出事件', async () => {
    let seen: { url: string; init: RequestInit } | undefined
    const transport: Transport = async (url, i) => {
      seen = { url, init: i }
      const stream = new ReadableStream<Uint8Array>({
        start(c) {
          c.enqueue(new TextEncoder().encode('event: done\ndata: {}\n\n'))
          c.close()
        },
      })
      return new Response(stream, {
        status: 200,
        headers: { 'Content-Type': 'text/event-stream; charset=utf-8', 'X-Request-Id': 'req-1' },
      })
    }
    const res = await streamCall(transport, '/api/call/x.events', init)
    expect(seen).toEqual({ url: '/api/call/x.events', init })
    expect(res.type).toBe('sse')
    if (res.type !== 'sse') throw new Error('expected sse')
    expect(res.requestId).toBe('req-1')
    expect(res.body).not.toBeNull()
    const events = await collect(parseSse(decodeSseBody(res.body as ReadableStream<Uint8Array>)))
    expect(events).toEqual([{ event: 'done', data: '{}' }])
  })

  it('2xx 但非 SSE（JSON）返回 { type: json }', async () => {
    const transport: Transport = async () =>
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json', 'X-Request-Id': 'req-2' },
      })
    const res: StreamCallResult = await streamCall(transport, '/api/call/x', init)
    expect(res).toEqual({ type: 'json', json: { ok: true }, requestId: 'req-2' })
  })

  it('非 2xx 按 JSON 错误解析为 ApiError，并带上 X-Request-Id', async () => {
    const transport: Transport = async () =>
      new Response(JSON.stringify({ code: 'forbidden', message: '无权访问', retryable: false }), {
        status: 403,
        headers: { 'Content-Type': 'application/json', 'X-Request-Id': 'req-3' },
      })
    const err = await streamCall(transport, '/api/call/x', init).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 403, code: 'forbidden', message: '无权访问', requestId: 'req-3' })
  })

  it('非 2xx 且响应体不是 JSON 时仍得到 ApiError（按状态码回退）', async () => {
    const transport: Transport = async () => new Response('<html>502</html>', { status: 502 })
    const err = await streamCall(transport, '/api/call/x', init).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 502, code: 'unavailable', retryable: true })
  })

  it('网络错误映射为 ApiError(0, unavailable, retryable)', async () => {
    const transport: Transport = async () => {
      throw new TypeError('fetch failed')
    }
    const err = await streamCall(transport, '/api/call/x', init).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 0, code: 'unavailable', retryable: true })
  })

  it('调用方 abort 时原样抛出 AbortError', async () => {
    const abort = new DOMException('aborted', 'AbortError')
    const transport: Transport = async () => {
      throw abort
    }
    const err = await streamCall(transport, '/api/call/x', init).catch((e: unknown) => e)
    expect(err).toBe(abort)
  })
})
