// SSE（Server-Sent Events）解析与流式能力调用的共享实现（第 10.11 节）：构建助手对话、个人助理任务事件、企业机器人试用共用。
import { ApiError, errorFromResponse } from './errors.ts'
import type { Transport } from './transport.ts'

/** 一条 SSE 事件：event 名（缺省 message）与 data（多行 data 字段以 \n 连接）。 */
export interface SseEvent {
  event: string
  data: string
}

/** 把 SSE 文本流解析为 {event, data}（WHATWG Server-Sent Events 的子集：忽略 id、retry 与注释）。 */
export async function* parseSse(chunks: AsyncIterable<string>): AsyncGenerator<SseEvent> {
  let buf = ''
  let event = ''
  let data: string[] = []
  const flush = function* () {
    if (data.length > 0) yield { event: event || 'message', data: data.join('\n') }
    event = ''
    data = []
  }
  const line = function* (l: string) {
    if (l === '') {
      yield* flush()
      return
    }
    if (l.startsWith(':')) return
    const i = l.indexOf(':')
    const field = i < 0 ? l : l.slice(0, i)
    let value = i < 0 ? '' : l.slice(i + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    if (field === 'event') event = value
    else if (field === 'data') data.push(value)
  }
  for await (const chunk of chunks) {
    buf += chunk
    let nl = buf.search(/\r\n|\r|\n/)
    while (nl >= 0) {
      const sep = buf.startsWith('\r\n', nl) ? 2 : 1
      // 块恰好以 \r 结尾时等待下一块，避免把 \r\n 拆成两个行尾
      if (buf[nl] === '\r' && sep === 1 && nl === buf.length - 1) break
      yield* line(buf.slice(0, nl))
      buf = buf.slice(nl + sep)
      nl = buf.search(/\r\n|\r|\n/)
    }
  }
  if (buf !== '') yield* line(buf)
  yield* flush()
}

/** decodeSseBody：把 fetch 响应体（字节流）按 UTF-8 流式解码为文本块（保留跨块的多字节字符）。 */
export async function* decodeSseBody(body: ReadableStream<Uint8Array>): AsyncGenerator<string> {
  const reader = body.getReader()
  const dec = new TextDecoder()
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) {
        const tail = dec.decode()
        if (tail) yield tail
        return
      }
      yield dec.decode(value, { stream: true })
    }
  } finally {
    reader.releaseLock()
  }
}

/** parseJsonText：把 SSE data 或响应文本解析为 JSON；空串或非法 JSON 返回 undefined。 */
export function parseJsonText(text: string): unknown {
  try {
    return text === '' ? undefined : JSON.parse(text)
  } catch {
    return undefined
  }
}

/** 流式调用的结果：SSE 流（body 可能为空），或 2xx 的非 SSE 完整 JSON 响应。 */
export type StreamCallResult =
  | { type: 'sse'; body: ReadableStream<Uint8Array> | null; requestId: string | null }
  | { type: 'json'; json: unknown; requestId: string | null }

/**
 * streamCall 发起一次流式能力调用（POST /api/call/<capability> 由调用方拼 url 与 init）：
 * - 网络错误 → ApiError(0, unavailable, retryable=true)；调用方 abort（AbortError）原样抛出；
 * - HTTP 非 2xx，或响应不是 text/event-stream → 按 JSON 解析响应体，抛 errorFromResponse(status, json, requestId)；
 * - 2xx 且为 SSE → 返回 { type: 'sse', body }，调用方用 parseSse(decodeSseBody(body)) 读取事件（流中途的 event: error 由调用方抛）；
 * - 2xx 但非 SSE（服务端在流开始前以普通 JSON 返回完整结果）→ 返回 { type: 'json', json }，由调用方兼容处理。
 * requestId 取自响应头 X-Request-Id。
 */
export async function streamCall(transport: Transport, url: string, init: RequestInit): Promise<StreamCallResult> {
  let res: Response
  try {
    res = await transport(url, init)
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') throw e
    throw new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })
  }
  const requestId = res.headers.get('X-Request-Id')
  const type = res.headers.get('Content-Type') ?? ''
  if (!res.ok || !type.includes('text/event-stream')) {
    const json = parseJsonText(await res.text())
    if (!res.ok) throw errorFromResponse(res.status, json, requestId)
    return { type: 'json', json, requestId }
  }
  return { type: 'sse', body: res.body ?? null, requestId }
}
