// 本地假 Messages 端点（Anthropic Messages 协议的 SSE 流），只监听回环地址。
//
// 用途：让真实浏览器旅程里真的走完「用户 prompt → 模型流式回答 → 工具调用 → 工具结果 →
// 收尾回答」的一轮，而完全不访问外网、也不使用任何真实凭据。线格式与
// `packages/test-support/llm-mock-server` 的 `success` / `tool_call_success` 行为一致
// （`event: <type>\ndata: <json>\n\n`，`message_start` / `content_block_start|delta|stop`
// / `message_delta` / `message_stop`）。
//
//   const mock = await startMessagesMock({ toolFilePath: '/abs/path/hello.txt' })
//   mock.baseURL            // http://127.0.0.1:<port>，交给 DEEPSEEK_BASE_URL
//   mock.requests           // 收到的每个请求（path / headers / body / at）
//   await mock.close()
//
// 应答脚本按请求内容分流（同一轮里 agent 与标题生成会并发请求，固定 sequence 不可靠）：
//   • 请求带 tools、消息里没有 tool_result → 第一轮：先流式文本，再 tool_use 调 read；
//   • 请求消息里有 tool_result        → 第二轮：只流式文本，end_turn；
//   • 其他（标题生成等旁路请求）        → 一段短文本，end_turn。
import http from 'node:http'

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

// splitText 按 Unicode 码点切块（与 mock server 的 chunkSize 语义一致）。
function splitText(text, size) {
  const points = [...text]
  const chunks = []
  for (let index = 0; index < points.length; index += size) {
    chunks.push(points.slice(index, index + size).join(''))
  }
  return chunks
}

function sse(res, name, payload) {
  res.write(`event: ${name}\ndata: ${JSON.stringify(payload)}\n\n`)
}

// requestHasToolResult 判断这次请求是否已经带着上一轮工具调用的结果。
function requestHasToolResult(body) {
  const messages = Array.isArray(body?.messages) ? body.messages : []
  return messages.some(message =>
    Array.isArray(message?.content)
      ? message.content.some(block => block?.type === 'tool_result')
      : false,
  )
}

// combinedSystem 把 system 字段（字符串或文本块数组）摊平成一段文本。
function combinedSystem(body) {
  const system = body?.system
  if (typeof system === 'string') return system
  if (Array.isArray(system)) {
    return system.map(block => (typeof block === 'string' ? block : block?.text ?? '')).join('\n')
  }
  return ''
}

// defaultScript 按请求形状给出这一轮的应答计划。
// 计划项：{ text } 文本增量块；{ toolUse } 工具调用块。
function defaultScript(body, options) {
  const system = combinedSystem(body)
  const hasTools = Array.isArray(body?.tools) && body.tools.length > 0
  if (/Create a concise title/i.test(system)) {
    return { index: 0, chunks: [{ text: options.titleText }], stopReason: 'end_turn' }
  }
  if (!hasTools) {
    return { index: 0, chunks: [{ text: options.fallbackText }], stopReason: 'end_turn' }
  }
  if (requestHasToolResult(body)) {
    return { index: 0, chunks: [{ text: options.finalText }], stopReason: 'end_turn' }
  }
  return {
    index: 0,
    chunks: [{ text: options.firstText }, { toolUse: { name: 'read', input: { file_path: options.toolFilePath } } }],
    stopReason: 'tool_use',
  }
}

/**
 * 起一个假 Messages 端点。
 * @param {object} [options]
 * @param {string} [options.host] 监听地址（默认 127.0.0.1，只接受回环）
 * @param {number} [options.port] 端口（默认 0 = 系统分配）
 * @param {number} [options.chunkSize] 每块文本的码点数（默认 4，便于肉眼/断言看到逐块上屏）
 * @param {number} [options.chunkDelayMs] 块间延迟（默认 40ms）
 * @param {string} [options.toolFilePath] tool_use 的 read 目标绝对路径
 * @param {string} [options.firstText] 第一轮（带工具）的流式文本
 * @param {string} [options.finalText] 工具结果之后的收尾文本
 * @param {string} [options.titleText] 标题生成请求的回答
 * @param {string} [options.fallbackText] 其他旁路请求的回答
 * @param {Function} [options.script] 覆盖分流：body → { chunks, stopReason }
 */
export async function startMessagesMock(options = {}) {
  const settings = {
    host: '127.0.0.1',
    port: 0,
    chunkSize: 4,
    chunkDelayMs: 40,
    toolFilePath: '/tmp/zeokeel-e2e-hello.txt',
    firstText: '先看一眼工作区里的 hello.txt。',
    finalText: '已经读到 hello.txt 的内容了。',
    titleText: 'E2E 会话标题',
    fallbackText: '旁路请求已完成。',
    script: null,
    ...options,
  }
  const requests = []
  const server = http.createServer((req, res) => {
    const chunks = []
    req.on('data', chunk => chunks.push(chunk))
    req.on('error', () => {})
    req.on('end', async () => {
      const raw = Buffer.concat(chunks).toString('utf8')
      let body
      try {
        body = raw ? JSON.parse(raw) : undefined
      } catch {
        body = undefined
      }
      const record = {
        method: req.method,
        path: req.url,
        headers: req.headers,
        body,
        raw,
        at: Date.now(),
      }
      requests.push(record)
      if (req.method !== 'POST' || !/\/messages$/.test(req.url ?? '')) {
        res.writeHead(404, { 'content-type': 'application/json' })
        res.end(JSON.stringify({ error: { type: 'not_found_error', message: 'not found' } }))
        return
      }
      const plan = (settings.script ?? defaultScript)(body, settings)
      // 调用方可能中途取走结果并取消（中断路径）：写失败不能把假端点带崩。
      res.on('error', () => {})
      const write = (name, payload) => {
        if (res.writableEnded || res.destroyed) return
        try {
          sse(res, name, payload)
        } catch {
          // 连接已断
        }
      }
      res.writeHead(200, {
        'content-type': 'text/event-stream; charset=utf-8',
        'cache-control': 'no-cache',
        connection: 'keep-alive',
      })
      if (typeof res.flushHeaders === 'function') res.flushHeaders()
      write('message_start', {
        type: 'message_start',
        message: {
          id: `e2e-message-${requests.length}`,
          type: 'message',
          role: 'assistant',
          model: body?.model ?? 'e2e-model',
          content: [],
          usage: { input_tokens: 12, output_tokens: 0 },
        },
      })
      let index = plan.index ?? 0
      let outputTokens = 0
      for (const item of plan.chunks) {
        if (item.text !== undefined) {
          write('content_block_start', {
            type: 'content_block_start',
            index,
            content_block: { type: 'text', text: '' },
          })
          for (const piece of splitText(item.text, settings.chunkSize)) {
            write('content_block_delta', {
              type: 'content_block_delta',
              index,
              delta: { type: 'text_delta', text: piece },
            })
            if (settings.chunkDelayMs > 0) await sleep(settings.chunkDelayMs)
          }
          write('content_block_stop', { type: 'content_block_stop', index })
          index += 1
          outputTokens += [...item.text].length
        } else if (item.toolUse !== undefined) {
          const partial = JSON.stringify(item.toolUse.input ?? {})
          const midpoint = Math.max(1, Math.floor(partial.length / 2))
          write('content_block_start', {
            type: 'content_block_start',
            index,
            content_block: {
              type: 'tool_use',
              id: `e2e-call-${requests.length}`,
              name: item.toolUse.name,
              input: {},
            },
          })
          for (const piece of [partial.slice(0, midpoint), partial.slice(midpoint)]) {
            write('content_block_delta', {
              type: 'content_block_delta',
              index,
              delta: { type: 'input_json_delta', partial_json: piece },
            })
            if (settings.chunkDelayMs > 0) await sleep(settings.chunkDelayMs)
          }
          write('content_block_stop', { type: 'content_block_stop', index })
          index += 1
          outputTokens += 8
        }
      }
      write('message_delta', {
        type: 'message_delta',
        delta: { stop_reason: plan.stopReason ?? 'end_turn', stop_sequence: null },
        usage: { output_tokens: outputTokens },
      })
      write('message_stop', { type: 'message_stop' })
      res.end()
      record.finishedAt = Date.now()
    })
  })
  await new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(settings.port, settings.host, resolve)
  })
  const { port } = server.address()
  return {
    baseURL: `http://${settings.host}:${port}`,
    port,
    requests,
    // configure 合并新的应答设置（例如工作区建好之后才知道的 toolFilePath）。
    configure: patch => Object.assign(settings, patch),
    close: () => new Promise(resolve => server.close(() => resolve())),
  }
}