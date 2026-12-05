// Records pi-ai's wire behaviour for packages/llm/llm-pi-ai
// (pi_ai_wire_test.go): for every API protocol the Go build serves, the
// request the published @earendil-works/pi-ai build (frontend/node_modules)
// sends and the assistant-message events it produces from one canned
// response.
//
// Runs only the PUBLISHED pi-ai npm package (dist/**) with its vendored SDKs
// and a fake `fetch`; nothing from the DSH source checkout is executed and no
// network request leaves the process. The Bedrock protocol does not go through
// `fetch`, so its transport is stubbed at the Smithy handler instead (the
// published @smithy/node-http-handler prototype), which captures the serialized
// request and plays back a hand-built binary event stream. The Codex protocol is
// recorded with `globalThis.process` hidden so pi-ai takes its documented
// non-Node fallback: uncompressed JSON bodies, no WebSocket.
//
// Usage (from the repo root): node tools/dshgolden/pi-ai-wire.mjs
//
// Writes packages/llm/llm-pi-ai/testdata/pi-ai-wire.json:
//   { piAiVersion, scenarios: [{ api, name, model, context, options,
//       requests: [{ url, method, headers, body }],
//       events: [{ type, contentIndex, delta, content, toolCall }],
//       final: { message, error } }] }
// Model objects come from pi-ai's own builtin catalog, so the golden also
// pins the catalog entry (id/api/baseUrl/compat/...) the Go catalog must
// reproduce.

import { createHash } from 'node:crypto'
import * as nodeZlib from 'node:zlib'
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir as nodeTmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const piAiDir = join(root, 'frontend/node_modules/@earendil-works/pi-ai')
const load = (p) => import(pathToFileURL(join(piAiDir, 'dist', p)).href)
const piAiVersion = JSON.parse(
  await (await import('node:fs/promises')).readFile(join(piAiDir, 'package.json'), 'utf8'),
).version

const all = await load('providers/all.js')
const { normalizeContext } = await load('utils/transcript.js')
const apis = {
  'openai-completions': await load('api/openai-completions.js'),
  'openai-responses': await load('api/openai-responses.js'),
  'anthropic-messages': await load('api/anthropic-messages.js'),
  'google-generative-ai': await load('api/google-generative-ai.js'),
  'azure-openai-responses': await load('api/azure-openai-responses.js'),
  'google-vertex': await load('api/google-vertex.js'),
  'mistral-conversations': await load('api/mistral-conversations.js'),
  'bedrock-converse-stream': await load('api/bedrock-converse-stream.js'),
  'openai-codex-responses': await load('api/openai-codex-responses.js'),
  'pi-messages': await load('api/pi-messages.js'),
}

// ---------------------------------------------------------------------------
// Remote-transport stubs
// ---------------------------------------------------------------------------
// Everything below replaces the transport only. pi-ai, its SDKs and the canned
// bytes stay the published behaviour under test.

// A Smithy http-handler prototype stub: captures the serialized request and
// answers from `reply`.
function smithyStub(handlerModule) {
  const state = { requests: [], reply: null }
  const handle = async function (request) {
    const body = request.body
    const bytes = body === undefined || body === null
      ? Buffer.alloc(0)
      : typeof body === 'string'
        ? Buffer.from(body)
        : Buffer.isBuffer(body)
          ? body
          : Buffer.from(body.buffer ? body : Array.from(body))
    const query = request.query ?? {}
    state.requests.push({
      method: String(request.method).toUpperCase(),
      url: `${request.protocol}//${request.hostname}${request.port ? ':' + request.port : ''}${request.path}${Object.keys(query).length ? '?' + new URLSearchParams(query).toString() : ''}`,
      headers: Object.fromEntries(Object.entries(request.headers ?? {}).map(([k, v]) => [k.toLowerCase(), String(v)])),
      bodyBase64: bytes.toString('base64'),
      bodyText: bytes.toString('utf8'),
    })
    const reply = state.reply ?? { status: 200, headers: {}, body: Buffer.alloc(0) }
    return {
      response: {
        statusCode: reply.status,
        headers: reply.headers,
        body: (await import('node:stream')).Readable.from([Buffer.from(reply.body)]),
      },
    }
  }
  handlerModule.NodeHttpHandler.prototype.handle = handle
  if (handlerModule.NodeHttp2Handler) handlerModule.NodeHttp2Handler.prototype.handle = handle
  return state
}

// AWS event-stream framing (application/vnd.amazon.eventstream), CRC-validated
// by the SDK's decoder before any event reaches pi-ai.
const crcTable = (() => {
  const table = new Uint32Array(256)
  for (let i = 0; i < 256; i++) {
    let value = i
    for (let bit = 0; bit < 8; bit++) value = value & 1 ? 0xedb88320 ^ (value >>> 1) : value >>> 1
    table[i] = value >>> 0
  }
  return table
})()
function crc32(bytes) {
  let value = 0xffffffff
  for (const byte of bytes) value = crcTable[(value ^ byte) & 0xff] ^ (value >>> 8)
  return (value ^ 0xffffffff) >>> 0
}
function eventStreamHeader(name, value) {
  const key = Buffer.from(name)
  const data = Buffer.from(value)
  return Buffer.concat([Buffer.from([key.length]), key, Buffer.from([7]), Buffer.from([(data.length >> 8) & 0xff, data.length & 0xff]), data])
}
function eventStreamFrame(headers, payload) {
  const encoded = Buffer.concat(Object.entries(headers).map(([name, value]) => eventStreamHeader(name, value)))
  const total = 12 + encoded.length + payload.length + 4
  const prelude = Buffer.alloc(8)
  prelude.writeUInt32BE(total, 0)
  prelude.writeUInt32BE(encoded.length, 4)
  const preludeCrc = Buffer.alloc(4)
  preludeCrc.writeUInt32BE(crc32(prelude), 0)
  const head = Buffer.concat([prelude, preludeCrc, encoded, payload])
  const messageCrc = Buffer.alloc(4)
  messageCrc.writeUInt32BE(crc32(head), 0)
  return Buffer.concat([head, messageCrc])
}
function bedrockEvent(type, payload) {
  return eventStreamFrame(
    { ':message-type': 'event', ':event-type': type, ':content-type': 'application/json' },
    Buffer.from(JSON.stringify(payload)),
  )
}
function bedrockException(name, payload, code = name.replace(/Exception$/, '')) {
  return eventStreamFrame(
    {
      ':message-type': 'exception',
      ':exception-type': name,
      ':content-type': 'application/json',
      ':error-code': code,
      ':error-message': String(payload.message ?? name),
    },
    Buffer.from(JSON.stringify(payload)),
  )
}

// A JWT whose payload carries ChatGPT's account claim, as the Codex SSE path
// reads it (it never validates the signature).
function codexToken(accountId = 'acct-test') {
  const encode = (value) => Buffer.from(JSON.stringify(value)).toString('base64url')
  return `${encode({ alg: 'none', typ: 'JWT' })}.${encode({ 'https://api.openai.com/auth': { chatgpt_account_id: accountId } })}.sig`
}

// pi-messages streams serialized assistant-message events.
const piMessagesSse = (frames) => frames.map((frame) => `data: ${typeof frame === 'string' ? frame : JSON.stringify(frame)}\n\n`).join('')

const piMessagesTextBody = () => piMessagesSse([
  { type: 'start' },
  { type: 'text_start', contentIndex: 0 },
  { type: 'text_delta', contentIndex: 0, delta: 'Hello' },
  { type: 'text_delta', contentIndex: 0, delta: ' there' },
  { type: 'text_end', contentIndex: 0, content: 'Hello there' },
  { type: 'done', reason: 'stop', usage: { input: 12, output: 4, cacheRead: 2, cacheWrite: 0, totalTokens: 16, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } }, responseId: 'resp-pi-1' },
])

const piMessagesToolBody = () => piMessagesSse([
  { type: 'start' },
  { type: 'thinking_start', contentIndex: 0 },
  { type: 'thinking_delta', contentIndex: 0, delta: 'need the weather' },
  { type: 'thinking_end', contentIndex: 0, content: 'need the weather', contentSignature: 'sig-pi' },
  { type: 'toolcall_start', contentIndex: 1, id: 'call_9', toolName: 'weather' },
  { type: 'toolcall_delta', contentIndex: 1, delta: '{"city":' },
  { type: 'toolcall_delta', contentIndex: 1, delta: '"Paris"}' },
  { type: 'done', reason: 'toolUse', usage: { input: 20, output: 9, cacheRead: 0, cacheWrite: 0, totalTokens: 29, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } } },
])

const mistralTextChunks = (model) => sse([
  { id: 'cmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { role: 'assistant', content: '' }, finish_reason: null }] },
  { id: 'cmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { content: 'Hello' }, finish_reason: null }] },
  { id: 'cmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { content: ' there' }, finish_reason: 'stop' }], usage: { prompt_tokens: 9, completion_tokens: 3, total_tokens: 12 } },
  '[DONE]',
])

// The model a scenario names, straight from pi-ai's builtin catalog.
function catalogModel(provider, id) {
  const models = all.getBuiltinModels(provider) ?? []
  const model = models.find((m) => m.id === id)
  if (!model) throw new Error(`no catalog model ${provider}/${id}`)
  // Plain data only: the record is JSON, not a live catalog object.
  return JSON.parse(JSON.stringify(model))
}

const userText = (text) => ({ role: 'user', content: [{ type: 'text', text }], timestamp: 0 })

const weatherTool = {
  name: 'weather',
  description: 'Weather',
  parameters: { type: 'object', properties: { city: { type: 'string' } }, required: ['city'] },
}
const readTool = {
  name: 'read',
  description: 'Read a file',
  parameters: { type: 'object', properties: { path: { type: 'string' } }, required: ['path'] },
}

// A conversation with a completed tool call and its result.
function toolHistory(model) {
  return {
    systemPrompt: 'be helpful',
    tools: [weatherTool, readTool],
    messages: [
      userText('what is the weather in Paris?'),
      {
        role: 'assistant',
        content: [
          { type: 'thinking', thinking: 'I should call the tool.' },
          { type: 'text', text: 'Let me check.' },
          {
            type: 'toolCall',
            id: 'call_1',
            name: 'weather',
            arguments: { city: 'Paris' },
          },
        ],
        api: model.api,
        provider: model.provider,
        model: model.id,
        usage: { input: 10, output: 5, cacheRead: 0, cacheWrite: 0, totalTokens: 15, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } },
        stopReason: 'toolUse',
        timestamp: 1,
      },
      {
        role: 'toolResult',
        toolCallId: 'call_1',
        toolName: 'weather',
        content: [{ type: 'text', text: '{"temperature":18}' }],
        isError: false,
        timestamp: 2,
      },
      userText('and tomorrow?'),
    ],
  }
}

function imageContext() {
  return {
    systemPrompt: 'look',
    messages: [
      {
        role: 'user',
        content: [
          { type: 'text', text: 'describe' },
          { type: 'image', data: 'iVBORw0KGgo=', mimeType: 'image/png' },
        ],
        timestamp: 0,
      },
    ],
  }
}

const sse = (frames) => frames.map((f) => `data: ${typeof f === 'string' ? f : JSON.stringify(f)}\n\n`).join('')

function openaiTextBody(model, usage = { prompt_tokens: 12, completion_tokens: 4, total_tokens: 16 }) {
  return sse([
    { id: 'chatcmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { role: 'assistant', content: '' } }] },
    { id: 'chatcmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { content: 'Hello' } }] },
    { id: 'chatcmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { content: ' there' } }] },
    { id: 'chatcmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] },
    { id: 'chatcmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [], usage },
    '[DONE]',
  ])
}

function openaiToolBody(model) {
  return sse([
    { id: 'c2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { role: 'assistant', reasoning_content: 'thinking...' } }] },
    { id: 'c2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { tool_calls: [{ index: 0, id: 'call_9', type: 'function', function: { name: 'weather', arguments: '' } }] } }] },
    { id: 'c2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { tool_calls: [{ index: 0, function: { arguments: '{"city":' } }] } }] },
    { id: 'c2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { tool_calls: [{ index: 0, function: { arguments: '"Paris"}' } }] } }] },
    { id: 'c2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: {}, finish_reason: 'tool_calls' }], usage: { prompt_tokens: 30, completion_tokens: 9, total_tokens: 39 } },
    '[DONE]',
  ])
}

function responsesTextBody(model) {
  return sse([
    { type: 'response.created', response: { id: 'resp_1', status: 'in_progress' } },
    { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_1', role: 'assistant', content: [] } },
    { type: 'response.output_text.delta', output_index: 0, item_id: 'msg_1', delta: 'Hello' },
    { type: 'response.output_text.delta', output_index: 0, item_id: 'msg_1', delta: ' there' },
    { type: 'response.output_item.done', output_index: 0, item: { type: 'message', id: 'msg_1', role: 'assistant', status: 'completed', content: [{ type: 'output_text', text: 'Hello there' }] } },
    { type: 'response.completed', response: { id: 'resp_1', status: 'completed', output: [], usage: { input_tokens: 20, output_tokens: 6, input_tokens_details: { cached_tokens: 4 }, output_tokens_details: { reasoning_tokens: 0 }, total_tokens: 26 } } },
  ])
}

function responsesToolBody(model) {
  return sse([
    { type: 'response.created', response: { id: 'resp_2', status: 'in_progress' } },
    { type: 'response.output_item.added', output_index: 0, item: { type: 'reasoning', id: 'rs_1', summary: [] } },
    { type: 'response.reasoning_summary_text.delta', output_index: 0, item_id: 'rs_1', delta: 'need the weather' },
    { type: 'response.output_item.done', output_index: 0, item: { type: 'reasoning', id: 'rs_1', summary: [{ type: 'summary_text', text: 'need the weather' }] } },
    { type: 'response.output_item.added', output_index: 1, item: { type: 'function_call', id: 'fc_1', call_id: 'call_9', name: 'weather', arguments: '' } },
    { type: 'response.function_call_arguments.delta', output_index: 1, item_id: 'fc_1', delta: '{"city":' },
    { type: 'response.function_call_arguments.delta', output_index: 1, item_id: 'fc_1', delta: '"Paris"}' },
    { type: 'response.output_item.done', output_index: 1, item: { type: 'function_call', id: 'fc_1', call_id: 'call_9', name: 'weather', arguments: '{"city":"Paris"}' } },
    { type: 'response.completed', response: { id: 'resp_2', status: 'completed', output: [], usage: { input_tokens: 40, output_tokens: 12, input_tokens_details: { cached_tokens: 0 }, output_tokens_details: { reasoning_tokens: 3 }, total_tokens: 52 } } },
  ])
}

const anthropicSse = (frames) =>
  frames.map(([event, data]) => `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`).join('')

function anthropicTextBody(model) {
  return anthropicSse([
    ['message_start', { type: 'message_start', message: { id: 'msg_1', type: 'message', role: 'assistant', model: model.id, content: [], stop_reason: null, usage: { input_tokens: 20, cache_read_input_tokens: 4, cache_creation_input_tokens: 2, output_tokens: 1 } } }],
    ['content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'text', text: '' } }],
    ['content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'text_delta', text: 'Hello' } }],
    ['content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'text_delta', text: ' there' } }],
    ['content_block_stop', { type: 'content_block_stop', index: 0 }],
    ['message_delta', { type: 'message_delta', delta: { stop_reason: 'end_turn' }, usage: { output_tokens: 6 } }],
    ['message_stop', { type: 'message_stop' }],
  ])
}

function anthropicThinkingToolBody(model) {
  return anthropicSse([
    ['message_start', { type: 'message_start', message: { id: 'msg_2', type: 'message', role: 'assistant', model: model.id, content: [], stop_reason: null, usage: { input_tokens: 50, cache_read_input_tokens: 0, cache_creation_input_tokens: 0, output_tokens: 1 } } }],
    ['content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'thinking', thinking: '', signature: '' } }],
    ['content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'thinking_delta', thinking: 'let me look' } }],
    ['content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'signature_delta', signature: 'sig-123' } }],
    ['content_block_stop', { type: 'content_block_stop', index: 0 }],
    ['content_block_start', { type: 'content_block_start', index: 1, content_block: { type: 'tool_use', id: 'toolu_1', name: 'weather', input: {} } }],
    ['content_block_delta', { type: 'content_block_delta', index: 1, delta: { type: 'input_json_delta', partial_json: '{"city":' } }],
    ['content_block_delta', { type: 'content_block_delta', index: 1, delta: { type: 'input_json_delta', partial_json: '"Paris"}' } }],
    ['content_block_stop', { type: 'content_block_stop', index: 1 }],
    ['message_delta', { type: 'message_delta', delta: { stop_reason: 'tool_use' }, usage: { output_tokens: 31 } }],
    ['message_stop', { type: 'message_stop' }],
  ])
}

// The OAuth reply names the tool the way a Claude Code server would ("Read");
// pi-ai maps it back to the declared tool's own spelling ("read").
function anthropicOAuthToolBody(model) {
  return anthropicSse([
    ['message_start', { type: 'message_start', message: { id: 'msg_3', type: 'message', role: 'assistant', model: model.id, content: [], stop_reason: null, usage: { input_tokens: 30, cache_read_input_tokens: 0, cache_creation_input_tokens: 0, output_tokens: 1 } } }],
    ['content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'tool_use', id: 'toolu_2', name: 'Read', input: {} } }],
    ['content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'input_json_delta', partial_json: '{"path":"a.txt"}' } }],
    ['content_block_stop', { type: 'content_block_stop', index: 0 }],
    ['message_delta', { type: 'message_delta', delta: { stop_reason: 'tool_use' }, usage: { output_tokens: 9 } }],
    ['message_stop', { type: 'message_stop' }],
  ])
}

function googleTextBody(model) {
  return sse([
    { candidates: [{ content: { role: 'model', parts: [{ text: 'Hello' }] }, index: 0 }], usageMetadata: { promptTokenCount: 10, candidatesTokenCount: 2, totalTokenCount: 12 } },
    { candidates: [{ content: { role: 'model', parts: [{ text: ' there' }] }, index: 0 }], usageMetadata: { promptTokenCount: 10, candidatesTokenCount: 4, totalTokenCount: 14 } },
    { candidates: [{ content: { role: 'model', parts: [{ text: '' }] }, finishReason: 'STOP', index: 0 }], usageMetadata: { promptTokenCount: 10, candidatesTokenCount: 4, cachedContentTokenCount: 2, totalTokenCount: 14 }, responseId: 'resp-g-1' },
  ])
}

function googleToolBody(model) {
  return sse([
    { candidates: [{ content: { role: 'model', parts: [{ text: 'checking', thought: true }] }, index: 0 }], usageMetadata: { promptTokenCount: 20, candidatesTokenCount: 3, thoughtsTokenCount: 2, totalTokenCount: 25 } },
    { candidates: [{ content: { role: 'model', parts: [{ functionCall: { id: 'g-1', name: 'weather', args: { city: 'Paris' } } }] }, finishReason: 'STOP', index: 0 }], usageMetadata: { promptTokenCount: 20, candidatesTokenCount: 9, thoughtsTokenCount: 2, totalTokenCount: 31 } },
  ])
}

// One scenario: model from the catalog, context, options, canned response.
function scenario({ api, name, provider, model, context, options = {}, respond, status = 200, responseHeaders, patchModel, unported = false, transportStub, hideProcess = false, volatileHeaders, keepHeaders, absentHeaders, noApiKey = false, fixtures, zstdBody = false }) {
  return { api, name, provider, modelId: model, context, options, respond, status, responseHeaders, patchModel, unported, transportStub, hideProcess, volatileHeaders, keepHeaders, absentHeaders, noApiKey, fixtures, zstdBody }
}

const scenarios = [
  // openai-completions across the compat matrix.
  scenario({ api: 'openai-completions', name: 'deepseek-text', provider: 'deepseek', model: 'deepseek-flash',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    options: { sessionId: 'sess-1' }, respond: openaiTextBody }),
  scenario({ api: 'openai-completions', name: 'deepseek-tools-reasoning', provider: 'deepseek', model: 'deepseek-flash',
    context: (m) => toolHistory(m), options: { sessionId: 'sess-1', reasoning: 'high' }, respond: openaiToolBody }),
  scenario({ api: 'openai-completions', name: 'openai-tools', provider: 'openai', model: 'gpt-4.1',
    context: (m) => toolHistory(m), options: { sessionId: 'sess-2' }, respond: openaiToolBody }),
  scenario({ api: 'openai-completions', name: 'openrouter-tools', provider: 'openrouter', model: 'deepseek/deepseek-v3.2',
    context: (m) => toolHistory(m), options: { sessionId: 'sess-3' }, respond: openaiToolBody }),
  scenario({ api: 'openai-completions', name: 'groq-text', provider: 'groq', model: 'openai/gpt-oss-120b',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: {}, respond: openaiTextBody }),

  // openai-responses.
  scenario({ api: 'openai-responses', name: 'openai-text', provider: 'openai', model: 'gpt-5.4',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { sessionId: 'sess-4' }, respond: responsesTextBody }),
  scenario({ api: 'openai-responses', name: 'openai-tools-reasoning', provider: 'openai', model: 'gpt-5.4',
    context: (m) => toolHistory(m), options: { sessionId: 'sess-4', reasoning: 'medium' }, respond: responsesToolBody }),

  // anthropic-messages.
  scenario({ api: 'anthropic-messages', name: 'anthropic-text', provider: 'anthropic', model: 'claude-fable-5',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: {}, respond: anthropicTextBody }),
  scenario({ api: 'anthropic-messages', name: 'anthropic-thinking-tools', provider: 'anthropic', model: 'claude-fable-5',
    context: (m) => toolHistory(m), options: { reasoning: 'high' }, respond: anthropicThinkingToolBody }),
  // Claude Code OAuth tokens (`sk-ant-oat…`): bearer auth with the claude-cli
  // identity headers instead of x-api-key, the Claude Code beta flags, the
  // identity system block and Claude Code tool-name casing.
  scenario({ api: 'anthropic-messages', name: 'anthropic-oauth-text', provider: 'anthropic', model: 'claude-fable-5',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    options: { apiKey: 'sk-ant-oat01-test-token' }, respond: anthropicTextBody,
    keepHeaders: ['authorization', 'user-agent', 'x-app'], absentHeaders: ['x-api-key'] }),
  scenario({ api: 'anthropic-messages', name: 'anthropic-oauth-tools', provider: 'anthropic', model: 'claude-fable-5',
    context: (m) => toolHistory(m), options: { apiKey: 'sk-ant-oat01-test-token' }, respond: anthropicOAuthToolBody,
    keepHeaders: ['authorization'], absentHeaders: ['x-api-key'] }),
  // Workload identity federation: with the three ANTHROPIC_* variables set and
  // no api key, the identity token file is exchanged at POST /v1/oauth/token
  // (JWT-bearer grant) and the access token authenticates the request.
  scenario({ api: 'anthropic-messages', name: 'anthropic-federation', provider: 'anthropic', model: 'claude-fable-5',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, noApiKey: true,
    fixtures: { 'identity-token.jwt': 'header.payload.signature\n' },
    options: { env: {
      ANTHROPIC_FEDERATION_RULE_ID: 'rule-1', ANTHROPIC_ORGANIZATION_ID: 'org-1',
      ANTHROPIC_WORKSPACE_ID: 'ws-1', ANTHROPIC_SERVICE_ACCOUNT_ID: 'sa-1',
      ANTHROPIC_IDENTITY_TOKEN_FILE: '{dir}/identity-token.jwt',
    } },
    respond: (model) => [
      { body: JSON.stringify({ access_token: 'sk-ant-oat01-federated', expires_in: 3600, token_type: 'Bearer' }), headers: { 'content-type': 'application/json' } },
      anthropicTextBody(model),
    ],
    keepHeaders: ['authorization'], absentHeaders: ['x-api-key'] }),

  // openai-completions: the four thinking formats and their effort gates.
  scenario({ api: 'openai-completions', name: 'zai-thinking-zai-format', provider: 'zai', model: 'glm-4.7',
    context: (m) => toolHistory(m), options: { reasoning: 'high' }, respond: openaiToolBody }),
  scenario({ api: 'openai-completions', name: 'zai-thinking-effort', provider: 'zai', model: 'glm-5.2',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { reasoning: 'medium' }, respond: openaiTextBody }),
  scenario({ api: 'openai-completions', name: 'together-thinking', provider: 'together', model: 'deepseek-ai/DeepSeek-V4.1-Flash',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { reasoning: 'high' }, respond: openaiTextBody }),
  scenario({ api: 'openai-completions', name: 'kimi-coding-thinking-openai', provider: 'kimi-coding', model: 'k3',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { reasoning: 'low' }, respond: openaiTextBody }),
  scenario({ api: 'openai-completions', name: 'xiaomi-thinking', provider: 'xiaomi', model: 'mimo-v2.6-pro',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { reasoning: 'high' }, respond: openaiTextBody }),
  scenario({ api: 'openai-completions', name: 'moonshot-mid-convo-system', provider: 'moonshotai', model: 'kimi-k2.6',
    context: {
      messages: [
        { role: 'system', content: 'be helpful', timestamp: 0 },
        userText('hi'),
        { role: 'system', content: 'now be terse', timestamp: 3 },
        userText('again'),
      ],
    }, options: {}, respond: openaiTextBody }),
  scenario({ api: 'openai-completions', name: 'deepseek-image-temperature', provider: 'deepseek', model: 'deepseek-flash',
    context: () => imageContext(), options: { temperature: 0.3, maxTokens: 128, cacheRetention: 'none' }, respond: openaiTextBody }),
  scenario({ api: 'openai-completions', name: 'groq-length-stop', provider: 'groq', model: 'openai/gpt-oss-120b',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    respond: (model) => sse([
      { id: 'c3', model: model.id, choices: [{ index: 0, delta: { content: 'trunc' } }] },
      { id: 'c3', model: model.id, choices: [{ index: 0, delta: {}, finish_reason: 'length' }], usage: { prompt_tokens: 3, completion_tokens: 1, total_tokens: 4 } },
      '[DONE]',
    ]) }),

  // errors across the protocols.
  scenario({ api: 'openai-completions', name: 'openai-completions-401', provider: 'deepseek', model: 'deepseek-flash',
    context: { messages: [userText('hi')] }, status: 401,
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { message: 'Authentication Fails', type: 'authentication_error', code: 'invalid_api_key' } }) }),
  scenario({ api: 'openai-completions', name: 'openai-completions-429', provider: 'groq', model: 'openai/gpt-oss-120b',
    context: { messages: [userText('hi')] }, status: 429,
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { message: 'Rate limit reached', type: 'rate_limit_exceeded', code: 'rate_limit_exceeded' } }) }),
  scenario({ api: 'openai-completions', name: 'openai-completions-stream-error', provider: 'deepseek', model: 'deepseek-flash',
    context: { messages: [userText('hi')] },
    respond: () => sse([{ error: { message: 'upstream boom', type: 'server_error', code: 'server_error' } }]) }),
  scenario({ api: 'openai-responses', name: 'openai-responses-500', provider: 'openai', model: 'gpt-5.4',
    context: { messages: [userText('hi')] }, status: 500,
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { message: 'The server had an error', type: 'server_error', code: 'server_error' } }) }),
  scenario({ api: 'openai-responses', name: 'openai-responses-failed-event', provider: 'openai', model: 'gpt-5.4',
    context: { messages: [userText('hi')] },
    respond: (model) => sse([
      { type: 'response.created', response: { id: 'resp_3', status: 'in_progress' } },
      { type: 'response.failed', response: { id: 'resp_3', status: 'failed', error: { code: 'rate_limit_exceeded', message: 'go slower' } } },
    ]) }),
  scenario({ api: 'anthropic-messages', name: 'anthropic-429', provider: 'anthropic', model: 'claude-fable-5',
    context: { messages: [userText('hi')] }, status: 429,
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ type: 'error', error: { type: 'rate_limit_error', message: 'Number of requests has exceeded your rate limit' } }) }),
  scenario({ api: 'google-generative-ai', name: 'google-400', provider: 'google', model: 'gemini-2.5-flash',
    context: { messages: [userText('hi')] }, status: 400,
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { code: 400, message: 'API key not valid. Please pass a valid API key.', status: 'INVALID_ARGUMENT' } }) }),
  scenario({ api: 'google-generative-ai', name: 'google-prompt-block', provider: 'google', model: 'gemini-2.5-flash',
    context: { messages: [userText('hi')] },
    respond: () => sse([
      { promptFeedback: { blockReason: 'SAFETY' }, usageMetadata: { promptTokenCount: 4, totalTokenCount: 4 } },
    ]) }),

  // google-generative-ai.
  scenario({ api: 'google-generative-ai', name: 'google-text', provider: 'google', model: 'gemini-2.5-flash',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: {}, respond: googleTextBody }),
  scenario({ api: 'google-generative-ai', name: 'google-tools', provider: 'google', model: 'gemini-2.5-flash',
    context: (m) => toolHistory(m), options: {}, respond: googleToolBody }),
  scenario({ api: 'google-generative-ai', name: 'google-thinking-image', provider: 'google', model: 'gemini-2.5-pro',
    context: () => imageContext(), options: { reasoning: 'high', temperature: 0.2 }, respond: googleTextBody }),
  scenario({ api: 'anthropic-messages', name: 'anthropic-image-cache', provider: 'anthropic', model: 'claude-fable-5',
    context: () => imageContext(), options: { cacheRetention: 'long' }, respond: anthropicTextBody }),
  scenario({ api: 'openai-responses', name: 'openai-responses-image', provider: 'openai', model: 'gpt-5.4',
    context: () => imageContext(), options: {}, respond: responsesTextBody }),
  scenario({ api: 'openai-responses', name: 'xai-reasoning', provider: 'xai', model: 'grok-4.5',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { reasoning: 'high' }, respond: responsesTextBody }),

  // streaming shapes: parallel tool calls, redacted thinking, incomplete
  // responses, refusal, synthesized tool-call ids, truncation.
  scenario({ api: 'openai-completions', name: 'parallel-tool-calls', provider: 'deepseek', model: 'deepseek-flash',
    context: (m) => toolHistory(m), respond: (model) => sse([
      { id: 'c4', model: model.id, choices: [{ index: 0, delta: { tool_calls: [
        { index: 0, id: 'call_a', type: 'function', function: { name: 'weather', arguments: '{"city":' } },
        { index: 1, id: 'call_b', type: 'function', function: { name: 'read', arguments: '{"path":"' } },
      ] } }] },
      { id: 'c4', model: model.id, choices: [{ index: 0, delta: { tool_calls: [
        { index: 1, function: { arguments: '/tmp/x"}' } },
        { index: 0, function: { arguments: '"Rome"}' } },
      ] } }] },
      { id: 'c4', model: model.id, choices: [{ index: 0, delta: {}, finish_reason: 'tool_calls' }], usage: { prompt_tokens: 11, completion_tokens: 7, total_tokens: 18 } },
      '[DONE]',
    ]) }),
  scenario({ api: 'anthropic-messages', name: 'anthropic-redacted-and-truncated', provider: 'anthropic', model: 'claude-fable-5',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, respond: (model) => anthropicSse([
      ['message_start', { type: 'message_start', message: { id: 'msg_3', type: 'message', role: 'assistant', model: model.id, content: [], stop_reason: null, usage: { input_tokens: 30, cache_read_input_tokens: 0, cache_creation_input_tokens: 0, output_tokens: 1 } } }],
      ['content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'redacted_thinking', data: 'opaque-blob' } }],
      ['content_block_stop', { type: 'content_block_stop', index: 0 }],
      ['content_block_start', { type: 'content_block_start', index: 1, content_block: { type: 'text', text: '' } }],
      ['content_block_delta', { type: 'content_block_delta', index: 1, delta: { type: 'text_delta', text: 'partial answer' } }],
      ['content_block_stop', { type: 'content_block_stop', index: 1 }],
      ['message_delta', { type: 'message_delta', delta: { stop_reason: 'max_tokens' }, usage: { output_tokens: 17 } }],
      ['message_stop', { type: 'message_stop' }],
    ]) }),
  scenario({ api: 'openai-responses', name: 'responses-incomplete-refusal', provider: 'openai', model: 'gpt-5.4',
    context: { messages: [userText('hi')] }, respond: (model) => sse([
      { type: 'response.created', response: { id: 'resp_4', status: 'in_progress' } },
      { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_4', role: 'assistant', content: [] } },
      { type: 'response.refusal.delta', output_index: 0, item_id: 'msg_4', delta: 'I cannot' },
      { type: 'response.output_item.done', output_index: 0, item: { type: 'message', id: 'msg_4', role: 'assistant', status: 'incomplete', content: [{ type: 'refusal', refusal: 'I cannot' }] } },
      { type: 'response.incomplete', response: { id: 'resp_4', status: 'incomplete', incomplete_details: { reason: 'max_output_tokens' }, output: [], usage: { input_tokens: 9, output_tokens: 2, input_tokens_details: { cached_tokens: 0 }, output_tokens_details: { reasoning_tokens: 0 }, total_tokens: 11 } } },
    ]) }),
  scenario({ api: 'google-generative-ai', name: 'google-toolcall-no-id-truncated', provider: 'google', model: 'gemini-3.1-pro-preview',
    context: (m) => toolHistory(m), respond: () => sse([
      { candidates: [{ content: { role: 'model', parts: [{ functionCall: { name: 'weather', args: { city: 'Paris' } } }] }, finishReason: 'MAX_TOKENS', index: 0 }], usageMetadata: { promptTokenCount: 30, candidatesTokenCount: 5, totalTokenCount: 35 } },
    ]) }),

  // azure-openai-responses: same body as openai-responses, Azure deployment URL.
  scenario({ api: 'azure-openai-responses', name: 'azure-text', provider: 'azure', model: 'gpt-4.1',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { sessionId: 'sess-az' },
    patchModel: { baseUrl: 'https://res.openai.azure.com' }, respond: responsesTextBody }),
  scenario({ api: 'azure-openai-responses', name: 'azure-tools-reasoning', provider: 'azure', model: 'gpt-5.4',
    context: (m) => toolHistory(m), options: { sessionId: 'sess-az', reasoning: 'medium' },
    patchModel: { baseUrl: 'https://res.cognitiveservices.azure.com/openai' }, respond: responsesToolBody }),
  scenario({ api: 'azure-openai-responses', name: 'azure-error', provider: 'azure', model: 'gpt-4.1',
    context: { messages: [userText('hi')] }, status: 401,
    patchModel: { baseUrl: 'https://res.openai.azure.com' },
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { message: 'Access denied due to invalid subscription key.', type: 'invalid_request_error', code: '401' } }) }),

  // google-vertex: Gemini body on the Vertex endpoint, key in x-goog-api-key.
  scenario({ api: 'azure-openai-responses', name: 'azure-custom-gateway', provider: 'azure', model: 'gpt-4o',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    options: { env: { AZURE_OPENAI_BASE_URL: 'https://gateway.example.com/azure', AZURE_OPENAI_API_VERSION: '2026-01-01', AZURE_OPENAI_DEPLOYMENT_NAME_MAP: 'gpt-4o=prod-gpt4o' } },
    respond: responsesTextBody }),
  scenario({ api: 'google-vertex', name: 'vertex-text', provider: 'google-vertex', model: 'gemini-2.5-flash',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { env: { GOOGLE_CLOUD_PROJECT: 'proj-1', GOOGLE_CLOUD_LOCATION: 'us-central1' } }, respond: googleTextBody }),
  scenario({ api: 'google-vertex', name: 'vertex-tools-thinking', provider: 'google-vertex', model: 'gemini-2.5-pro',
    context: (m) => toolHistory(m), options: { reasoning: 'high', env: { GOOGLE_CLOUD_PROJECT: 'proj-1', GOOGLE_CLOUD_LOCATION: 'us-central1' } }, respond: googleToolBody }),
  scenario({ api: 'google-vertex', name: 'vertex-404', provider: 'google-vertex', model: 'gemini-2.5-flash',
    context: { messages: [userText('hi')] }, status: 404,
    options: { env: { GOOGLE_CLOUD_PROJECT: 'proj-1', GOOGLE_CLOUD_LOCATION: 'us-central1' } },
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { code: 404, message: 'Publisher Model not found.', status: 'NOT_FOUND' } }) }),

  // mistral-conversations.
  scenario({ api: 'mistral-conversations', name: 'mistral-tools', provider: 'mistral', model: 'mistral-large-latest',
    context: (m) => toolHistory(m), options: { temperature: 0.1, maxTokens: 512 }, respond: (model) => sse([
      { id: 'cmpl-2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { role: 'assistant', content: [] } }] },
      { id: 'cmpl-2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { content: 'checking' } }] },
      { id: 'cmpl-2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { tool_calls: [{ index: 0, id: 'tc_1', function: { name: 'weather', arguments: '{"city":' } }] } }] },
      { id: 'cmpl-2', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { tool_calls: [{ index: 0, function: { arguments: '"Paris"}' } }] }, finish_reason: 'tool_calls' }], usage: { prompt_tokens: 40, completion_tokens: 8, total_tokens: 48 } },
      '[DONE]',
    ]) }),
  scenario({ api: 'mistral-conversations', name: 'mistral-error', provider: 'mistral', model: 'mistral-large-latest',
    context: { messages: [userText('hi')] }, status: 422, responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ message: 'Invalid model: nope', object: 'error' }) }),
  scenario({ api: 'mistral-conversations', name: 'mistral-text', provider: 'mistral', model: 'mistral-large-latest',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: {}, respond: (model) => sse([
      { id: 'cmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { role: 'assistant', content: '' }, finish_reason: null }] },
      { id: 'cmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { content: 'Hello' }, finish_reason: null }] },
      { id: 'cmpl-1', object: 'chat.completion.chunk', model: model.id, choices: [{ index: 0, delta: { content: ' there' }, finish_reason: 'stop' }], usage: { prompt_tokens: 9, completion_tokens: 3, total_tokens: 12 } },
      '[DONE]',
    ]) }),

  // pi-messages: pi's own event protocol, as the Radius gateway speaks it.
  scenario({ api: 'pi-messages', name: 'pi-messages-text', provider: 'radius', model: 'balanced',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, options: { sessionId: 'sess-pi' },
    respond: () => piMessagesTextBody() }),
  scenario({ api: 'pi-messages', name: 'pi-messages-tools-thinking', provider: 'radius', model: 'balanced',
    context: (m) => toolHistory(m), options: { reasoning: 'high' }, respond: () => piMessagesToolBody() }),
  scenario({ api: 'pi-messages', name: 'pi-messages-error', provider: 'radius', model: 'balanced',
    context: { messages: [userText('hi')] }, status: 402,
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { message: 'Insufficient balance', code: 'insufficient_balance' } }) }),
  scenario({ api: 'pi-messages', name: 'pi-messages-error-event', provider: 'radius', model: 'balanced',
    context: { messages: [userText('hi')] },
    respond: () => piMessagesSse([
      { type: 'start' },
      { type: 'text_start', contentIndex: 0 },
      { type: 'text_delta', contentIndex: 0, delta: 'partial' },
      { type: 'error', reason: 'error', errorMessage: 'upstream boom', usage: { input: 3, output: 1, cacheRead: 0, cacheWrite: 0, totalTokens: 4, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } } },
    ]) }),

  // openai-codex-responses: the SSE transport. pi-ai's Node build zstd-compresses
  // these request bodies (its non-Node fallback sends plain JSON); the recording
  // keeps the frame and the document it decodes to.
  scenario({ api: 'openai-codex-responses', name: 'codex-text', provider: 'openai-codex', model: 'gpt-5.6-luna',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    options: { apiKey: codexToken(), sessionId: 'sess-cx', transport: 'sse' },
    zstdBody: true, respond: responsesTextBody }),
  scenario({ api: 'openai-codex-responses', name: 'codex-tools-reasoning', provider: 'openai-codex', model: 'gpt-5.6-luna',
    context: (m) => toolHistory(m), options: { apiKey: codexToken(), sessionId: 'sess-cx', transport: 'sse', reasoning: 'medium' },
    zstdBody: true, respond: responsesToolBody }),
  scenario({ api: 'openai-codex-responses', name: 'codex-usage-limit', provider: 'openai-codex', model: 'gpt-5.6-luna',
    context: { messages: [userText('hi')] }, status: 429,
    options: { apiKey: codexToken(), transport: 'sse' }, zstdBody: true,
    responseHeaders: { 'content-type': 'application/json' },
    respond: () => JSON.stringify({ error: { code: 'usage_limit_reached', message: 'The usage limit has been reached', plan_type: 'plus' } }) }),
  scenario({ api: 'openai-codex-responses', name: 'codex-response-failed', provider: 'openai-codex', model: 'gpt-5.6-luna',
    context: { messages: [userText('hi')] }, options: { apiKey: codexToken(), transport: 'sse' }, zstdBody: true,
    respond: () => sse([
      { type: 'response.created', response: { id: 'resp_cx', status: 'in_progress' } },
      { type: 'response.failed', response: { id: 'resp_cx', status: 'failed', error: { code: 'rate_limit_exceeded', message: 'go slower' } } },
    ]) }),

  // bedrock-converse-stream: bearer-token requests (unsigned) and the binary
  // event-stream response, stubbed at the Smithy http handler.
  scenario({ api: 'bedrock-converse-stream', name: 'bedrock-text', provider: 'amazon-bedrock', model: 'anthropic.claude-fable-5',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    options: { apiKey: 'bedrock-api-key-test', env: { AWS_REGION: 'us-east-1' } }, transportStub: 'smithy',
    respond: () => Buffer.concat([
      bedrockEvent('messageStart', { role: 'assistant' }),
      bedrockEvent('contentBlockDelta', { contentBlockIndex: 0, delta: { text: 'Hello' } }),
      bedrockEvent('contentBlockDelta', { contentBlockIndex: 0, delta: { text: ' there' } }),
      bedrockEvent('contentBlockStop', { contentBlockIndex: 0 }),
      bedrockEvent('messageStop', { stopReason: 'end_turn' }),
      bedrockEvent('metadata', { usage: { inputTokens: 10, outputTokens: 2, totalTokens: 12 } }),
    ]) }),
  scenario({ api: 'bedrock-converse-stream', name: 'bedrock-tools-thinking', provider: 'amazon-bedrock', model: 'anthropic.claude-fable-5',
    context: (m) => toolHistory(m), options: { apiKey: 'bedrock-api-key-test', env: { AWS_REGION: 'us-east-1' }, reasoning: 'high', sessionId: 'sess-br' },
    transportStub: 'smithy',
    respond: () => Buffer.concat([
      bedrockEvent('messageStart', { role: 'assistant' }),
      bedrockEvent('contentBlockStart', { contentBlockIndex: 0, start: {} }),
      bedrockEvent('contentBlockDelta', { contentBlockIndex: 0, delta: { reasoningContent: { text: 'let me look', signature: 'sig-br' } } }),
      bedrockEvent('contentBlockStop', { contentBlockIndex: 0 }),
      bedrockEvent('contentBlockStart', { contentBlockIndex: 1, start: { toolUse: { toolUseId: 'toolu_1', name: 'weather' } } }),
      bedrockEvent('contentBlockDelta', { contentBlockIndex: 1, delta: { toolUse: { input: '{"city":' } } }),
      bedrockEvent('contentBlockDelta', { contentBlockIndex: 1, delta: { toolUse: { input: '"Paris"}' } } }),
      bedrockEvent('contentBlockStop', { contentBlockIndex: 1 }),
      bedrockEvent('messageStop', { stopReason: 'tool_use' }),
      bedrockEvent('metadata', { usage: { inputTokens: 50, outputTokens: 31, totalTokens: 81, cacheReadInputTokens: 7 } }),
    ]) }),
  scenario({ api: 'bedrock-converse-stream', name: 'bedrock-access-denied', provider: 'amazon-bedrock', model: 'anthropic.claude-fable-5',
    context: { messages: [userText('hi')] }, status: 403, options: { apiKey: 'bedrock-api-key-test', env: { AWS_REGION: 'us-east-1' } },
    transportStub: 'smithy', responseHeaders: { 'content-type': 'application/json' },
    respond: () => Buffer.from(JSON.stringify({ message: 'The security token included in the request is invalid.' })) }),
  scenario({ api: 'bedrock-converse-stream', name: 'bedrock-stream-exception', provider: 'amazon-bedrock', model: 'anthropic.claude-fable-5',
    context: { messages: [userText('hi')] }, options: { apiKey: 'bedrock-api-key-test', env: { AWS_REGION: 'us-east-1' } },
    transportStub: 'smithy',
    respond: () => Buffer.concat([
      bedrockEvent('messageStart', { role: 'assistant' }),
      bedrockException('ThrottlingException', { message: 'slow down' }),
    ]) }),
]

const smithyModule = await import(pathToFileURL(join(root, 'frontend/node_modules/@smithy/node-http-handler/dist-cjs/index.js')).href)
const smithy = smithyStub(smithyModule)

// A request header subset the Go protocol must reproduce byte for byte:
// everything except transport-generated, credential-derived or signature
// material (the SigV4 signature is pinned separately by sigv4Vectors).
const VOLATILE_HEADERS = /^(content-length|user-agent|x-amz-user-agent|:authority|accept-encoding|connection|amz-sdk-invocation-id|amz-sdk-request|authorization|host|x-stainless-.*|x-goog-api-client|ua)$/
const comparableHeaders = (headers, volatileExtra = [], keep = []) => Object.fromEntries(
  Object.entries(headers).filter(([name]) => (keep.includes(name) || !VOLATILE_HEADERS.test(name)) && !volatileExtra.includes(name)),
)

const results = []
for (const s of scenarios) {
  const model = catalogModel(s.provider, s.modelId)
  if (s.patchModel) Object.assign(model, s.patchModel)
  const api = apis[s.api]
  if (!api) throw new Error(`no api module for ${s.api}`)
  const context = typeof s.context === 'function' ? s.context(model) : s.context
  // A scenario may need files on disk (the federation identity token): they are
  // written under a temp directory that `{dir}` stands for, both in the
  // scenario's env and in the recorded fixtures.
  const fixtures = typeof s.fixtures === 'function' ? s.fixtures() : (s.fixtures ?? {})
  const dir = Object.keys(fixtures).length > 0 ? mkdtempSync(join(nodeTmpdir(), 'pi-ai-wire-')) : ''
  for (const [name, content] of Object.entries(fixtures)) {
    const path = join(dir, name)
    mkdirSync(dirname(path), { recursive: true })
    writeFileSync(path, content)
  }
  const requests = []
  const responses = []
  let transportRequests
  let fetchImplRef
  const reply = s.respond(model)
  // A scenario that talks to more than one endpoint lists its replies in order;
  // an entry may carry its own content type.
  const replies = Array.isArray(reply) ? reply : [reply]
  const replyAt = (index) => {
    const entry = replies[Math.min(index, replies.length - 1)]
    if (entry !== null && typeof entry === 'object' && !Buffer.isBuffer(entry)) {
      return { body: entry.body, headers: { 'content-type': 'application/json', ...(entry.headers ?? {}) } }
    }
    return { body: entry, headers: null }
  }
  const first = replyAt(0)
  const isBinary = Buffer.isBuffer(first.body)
  const headers = { 'content-type': isBinary ? 'application/vnd.amazon.eventstream' : 'text/event-stream', ...(s.responseHeaders ?? {}) }
  if (s.transportStub === 'smithy') {
    smithy.reply = { status: s.status, headers, body: reply }
    smithy.requests.length = 0
    transportRequests = smithy.requests
    responses.push({ status: s.status, headers, bodyBase64: Buffer.from(reply).toString('base64') })
  } else {
    const fetchImpl = async (url, init) => {
      const body = init?.body
      const bytes = body === undefined || body === null
        ? null
        : typeof body === 'string'
          ? Buffer.from(body)
          : Buffer.from(body.buffer ? body : Array.from(body))
      requests.push({
        url: String(url),
        method: init?.method ?? 'GET',
        headers: Object.fromEntries(new Headers(init?.headers).entries()),
        body: typeof body === 'string' ? body : null,
        bodyBase64: bytes === null ? null : bytes.toString('base64'),
      })
      const answer = replyAt(requests.length - 1)
      const answerHeaders = answer.headers ?? headers
      const answerBinary = Buffer.isBuffer(answer.body)
      responses.push({
        status: s.status,
        headers: answerHeaders,
        body: typeof answer.body === 'string' ? answer.body : null,
        bodyBase64: answerBinary ? answer.body.toString('base64') : null,
      })
      return new Response(answer.body, { status: s.status, headers: answerHeaders })
    }
    transportRequests = requests
    fetchImplRef = fetchImpl
  }
  const options = {
    apiKey: s.noApiKey ? undefined : (s.options.apiKey ?? 'sk-test'),
    ...(s.transportStub === 'smithy' ? {} : { fetch: fetchImplRef }),
    ...(s.options.sessionId === undefined ? {} : { sessionId: s.options.sessionId }),
    ...(s.options.reasoning === undefined ? {} : { reasoning: s.options.reasoning }),
    ...(s.options.maxTokens === undefined ? {} : { maxTokens: s.options.maxTokens }),
    ...(s.options.temperature === undefined ? {} : { temperature: s.options.temperature }),
    ...(s.options.cacheRetention === undefined ? {} : { cacheRetention: s.options.cacheRetention }),
    ...(s.options.env === undefined ? {} : { env: Object.fromEntries(Object.entries(s.options.env).map(([name, value]) => [name, String(value).replaceAll('{dir}', dir)])) }),
    ...(s.options.transport === undefined ? {} : { transport: s.options.transport }),
    ...(s.options.project === undefined ? {} : { project: s.options.project }),
    ...(s.options.location === undefined ? {} : { location: s.options.location }),
    ...(s.options.azureDeploymentName === undefined ? {} : { azureDeploymentName: s.options.azureDeploymentName }),
    ...(s.options.azureApiVersion === undefined ? {} : { azureApiVersion: s.options.azureApiVersion }),
  }
  // azure/vertex resolve their endpoint from options the caller supplies.
  if (s.options.azureBaseUrl !== undefined) options.azureBaseUrl = s.options.azureBaseUrl
  const events = []
  let final = null
  let error = null
  const hideProcess = s.hideProcess === true
  const realProcess = globalThis.process
  if (hideProcess) globalThis.process = undefined
  try {
    for await (const event of api.streamSimple(model, normalizeContext(context), options)) {
      const record = { type: event.type }
      if (event.contentIndex !== undefined) record.contentIndex = event.contentIndex
      if (event.delta !== undefined) record.delta = event.delta
      if (event.content !== undefined) record.content = event.content
      if (event.toolCall !== undefined) record.toolCall = event.toolCall
      if (event.type === 'done') final = JSON.parse(JSON.stringify(event.message))
      if (event.type === 'error') final = JSON.parse(JSON.stringify(event.error))
      events.push(record)
    }
  } catch (e) {
    error = String(e?.message ?? e)
  } finally {
    if (hideProcess) globalThis.process = realProcess
  }
  if (s.transportStub === 'smithy') {
    for (const entry of transportRequests) {
      requests.push({
        url: entry.url,
        method: entry.method,
        headers: entry.headers,
        body: entry.bodyText,
        bodyBase64: entry.bodyBase64,
      })
    }
  }
  results.push({
    api: s.api,
    name: s.name,
    provider: s.provider,
    model,
    context,
    options: {
      apiKey: options.apiKey,
      sessionId: s.options.sessionId,
      reasoning: s.options.reasoning,
      maxTokens: s.options.maxTokens,
      temperature: s.options.temperature,
      cacheRetention: s.options.cacheRetention,
      azureBaseUrl: options.azureBaseUrl,
      env: s.options.env,
      transport: s.options.transport,
      project: s.options.project,
      location: s.options.location,
      azureDeploymentName: s.options.azureDeploymentName,
      azureApiVersion: s.options.azureApiVersion,
      // The temp directory is recorded as {dir}; the replay rewrites it to its
      // own and writes the same fixtures.
      env: s.options.env === undefined
        ? undefined
        : Object.fromEntries(Object.entries(s.options.env).map(([name, value]) => [name, dir === '' ? String(value) : String(value).replaceAll(dir, '{dir}')])),
    },
    ...(Object.keys(fixtures).length > 0 ? { fixtures } : {}),
    status: s.status,
    unported: s.unported === true,
    patchedModel: s.patchModel !== undefined,
    transport: s.transportStub === 'smithy' ? 'smithy' : 'fetch',
    hideProcess,
    requests: requests.map((request) => {
      const recorded = {
        ...request,
        comparableHeaders: comparableHeaders(request.headers, s.volatileHeaders ?? [], s.keepHeaders ?? []),
      }
      if (s.zstdBody === true && request.bodyBase64 !== null) {
        // A zstd frame is implementation-defined byte for byte, so the
        // recording pins the document it carries as well.
        recorded.body = nodeZlib.zstdDecompressSync(Buffer.from(request.bodyBase64, 'base64')).toString('utf8')
        recorded.bodyZstd = true
      }
      return recorded
    }),
    keepHeaders: s.keepHeaders ?? [],
    absentHeaders: s.absentHeaders ?? [],
    responses,
    events,
    final,
    error,
  })
}

// ---------------------------------------------------------------------------
// Provider-path scenarios
// ---------------------------------------------------------------------------
// The scenarios above call one protocol module directly. These go through a
// `Models` collection instead, so the recorded bytes also pin what a provider
// wrapper contributes: credential resolution (ambient env, stored key, or a
// stored OAuth grant's `toAuth`), the Cloudflare account/gateway placeholder
// substitution, and the Copilot dynamic headers. `via: "models"` tells the Go
// test to replay through `Models.streamSimple` rather than a protocol.

const fakeCredentialStore = (credential) => ({
  async read() { return credential },
  async list() { return credential === undefined ? [] : [{ providerId: 'test', type: credential.type }] },
  async modify(_providerId, mutate) { return mutate(credential) },
  async delete() {},
})

const fakeAuthContext = (env) => ({
  async env(name) { return env?.[name] },
  async fileExists() { return false },
})

const CLOUDFLARE_ENV = { CLOUDFLARE_ACCOUNT_ID: 'acct-1', CLOUDFLARE_GATEWAY_ID: 'gw-1', CLOUDFLARE_API_KEY: 'cf-key-1' }

const modelsScenarios = [
  // Cloudflare AI Gateway: the gateway's provider-passthrough URLs carry the
  // account and gateway ids as placeholders; the key travels as
  // cf-aig-authorization so the SDK's own bearer header is suppressed.
  { name: 'cloudflare-gateway-anthropic', provider: 'cloudflare-ai-gateway', model: 'claude-fable-5',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    env: CLOUDFLARE_ENV, credential: { type: 'api_key', key: 'cf-key-1' }, respond: anthropicTextBody,
    absentHeaders: ['authorization', 'x-api-key'] },
  { name: 'cloudflare-gateway-completions-tools', provider: 'cloudflare-ai-gateway',
    model: 'workers-ai/@cf/daily-co/phonellm-mini-alpha-2',
    context: (m) => toolHistory(m), env: CLOUDFLARE_ENV,
    credential: { type: 'api_key', key: 'cf-key-1', env: { CLOUDFLARE_ACCOUNT_ID: 'acct-1', CLOUDFLARE_GATEWAY_ID: 'gw-1' } },
    options: { sessionId: 'sess-cf' }, respond: openaiToolBody, absentHeaders: ['authorization', 'x-api-key'] },
  { name: 'cloudflare-gateway-responses', provider: 'cloudflare-ai-gateway', model: 'gpt-4.1',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] }, env: CLOUDFLARE_ENV,
    credential: { type: 'api_key', key: 'cf-key-1' }, options: { sessionId: 'sess-cf' }, respond: responsesTextBody,
    absentHeaders: ['authorization', 'x-api-key'] },
  // Workers AI direct endpoint: only the account id placeholder is substituted.
  { name: 'cloudflare-workers-completions', provider: 'cloudflare-workers-ai',
    model: '@cf/daily-co/phonellm-mini-alpha-2',
    context: (m) => toolHistory(m), env: CLOUDFLARE_ENV,
    credential: { type: 'api_key', key: 'cf-key-1' }, options: { sessionId: 'sess-cfw' }, respond: openaiToolBody,
    keepHeaders: ['authorization'] },
  // Without the account id nothing resolves the endpoint: the provider reports
  // itself unconfigured before any request.
  { name: 'cloudflare-unconfigured', provider: 'cloudflare-workers-ai',
    model: '@cf/daily-co/phonellm-mini-alpha-2',
    context: { messages: [userText('hi')] }, env: { CLOUDFLARE_API_KEY: 'cf-key-1' },
    credential: { type: 'api_key', key: 'cf-key-1' }, respond: openaiTextBody },

  // GitHub Copilot: the ambient token is the key; every request carries the
  // dynamic X-Initiator / Openai-Intent headers, images add the vision header,
  // and the Anthropic protocol authenticates with a bearer token.
  { name: 'copilot-completions', provider: 'github-copilot', model: 'gemini-3.8-flash',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    env: { COPILOT_GITHUB_TOKEN: 'copilot-token-1' }, credential: undefined,
    options: { sessionId: 'sess-cp' }, respond: openaiTextBody, keepHeaders: ['authorization'] },
  { name: 'copilot-completions-agent-initiator', provider: 'github-copilot', model: 'gemini-3.8-flash',
    context: () => ({
      systemPrompt: 'be helpful',
      messages: [
        { role: 'user', content: [{ type: 'text', text: 'what is the weather in Paris?' }], timestamp: 0 },
        {
          role: 'assistant',
          content: [{ type: 'toolCall', id: 'call_1', name: 'weather', arguments: { city: 'Paris' } }],
          api: 'openai-completions', provider: 'github-copilot', model: 'gemini-3.8-flash',
          usage: { input: 10, output: 5, cacheRead: 0, cacheWrite: 0, totalTokens: 15, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } },
          stopReason: 'toolUse', timestamp: 1,
        },
        {
          role: 'toolResult', toolCallId: 'call_1', toolName: 'weather',
          content: [{ type: 'text', text: '{\"temperature\":18}' }], isError: false, timestamp: 2,
        },
      ],
    }), env: { COPILOT_GITHUB_TOKEN: 'copilot-token-1' }, credential: undefined,
    options: { sessionId: 'sess-cp' }, respond: openaiToolBody, keepHeaders: ['authorization'] },
  { name: 'copilot-responses', provider: 'github-copilot', model: 'gpt-5.3-codex',
    context: { systemPrompt: 'be helpful', messages: [userText('hi')] },
    env: { COPILOT_GITHUB_TOKEN: 'copilot-token-1' }, credential: undefined,
    options: { sessionId: 'sess-cp' }, respond: responsesTextBody, keepHeaders: ['authorization'] },
  { name: 'copilot-anthropic-vision', provider: 'github-copilot', model: 'claude-fable-5',
    context: () => imageContext(), env: { COPILOT_GITHUB_TOKEN: 'copilot-token-1' }, credential: undefined,
    respond: anthropicTextBody, keepHeaders: ['authorization'], absentHeaders: ['x-api-key'] },
]

for (const s of modelsScenarios) {
  const provider = all.builtinProviders().find((candidate) => candidate.id === s.provider)
  if (!provider) throw new Error(`no provider ${s.provider}`)
  const model = provider.getModels().find((candidate) => candidate.id === s.model)
  if (!model) throw new Error(`no model ${s.provider}/${s.model}`)
  const models = all.builtinModels({
    credentials: fakeCredentialStore(s.credential),
    authContext: fakeAuthContext(s.env),
  })
  const requests = []
  const responses = []
  const fetchImpl = async (url, init) => {
    const body = init?.body
    requests.push({
      url: String(url),
      method: init?.method ?? 'GET',
      headers: Object.fromEntries(new Headers(init?.headers).entries()),
      body: typeof body === 'string' ? body : null,
      bodyBase64: body === null || body === undefined ? null : Buffer.from(body).toString('base64'),
    })
    const reply = s.respond(model)
    const headers = { 'content-type': 'text/event-stream', ...(s.responseHeaders ?? {}) }
    responses.push({ status: 200, headers, body: reply })
    return new Response(reply, { status: 200, headers })
  }
  const options = {
    fetch: fetchImpl,
    env: s.env,
    ...(s.options?.sessionId === undefined ? {} : { sessionId: s.options.sessionId }),
    ...(s.options?.reasoning === undefined ? {} : { reasoning: s.options.reasoning }),
    ...(s.options?.transport === undefined ? {} : { transport: s.options.transport }),
  }
  const context = typeof s.context === 'function' ? s.context(model) : s.context
  const events = []
  let final = null
  let error = null
  try {
    for await (const event of models.streamSimple(model, normalizeContext(context), options)) {
      const record = { type: event.type }
      if (event.contentIndex !== undefined) record.contentIndex = event.contentIndex
      if (event.delta !== undefined) record.delta = event.delta
      if (event.content !== undefined) record.content = event.content
      if (event.toolCall !== undefined) record.toolCall = event.toolCall
      if (event.type === 'done') final = JSON.parse(JSON.stringify(event.message))
      if (event.type === 'error') final = JSON.parse(JSON.stringify(event.error))
      events.push(record)
    }
  } catch (e) {
    error = String(e?.message ?? e)
  }
  results.push({
    api: model.api,
    name: s.name,
    provider: s.provider,
    via: 'models',
    model: JSON.parse(JSON.stringify(model)),
    context,
    options: {
      env: s.env,
      sessionId: s.options?.sessionId,
      reasoning: s.options?.reasoning,
      transport: s.options?.transport,
      credential: s.credential,
    },
    status: 200,
    unported: false,
    patchedModel: false,
    transport: 'fetch',
    hideProcess: false,
    requests: requests.map((request) => ({
      ...request,
      comparableHeaders: comparableHeaders(request.headers, s.volatileHeaders ?? [], s.keepHeaders ?? []),
    })),
    absentHeaders: s.absentHeaders ?? [],
    responses,
    events,
    final,
    error,
  })
}

// ---------------------------------------------------------------------------
// Codex WebSocket transport
// ---------------------------------------------------------------------------
// pi-ai's Codex protocol prefers a WebSocket (`transport: "auto"`), sends one
// `{type:"response.create", ...body}` frame per turn and maps the JSON frames
// that come back through the same Responses mapping the SSE transport uses.
// The published build is driven with a fake `globalThis.WebSocket` (the same
// boundary as the fake `fetch` above) so the recorded URL, handshake headers
// and sent frames are pi-ai's own.

class FakeWebSocket {
  static connectPlan = []
  static sendPlan = []
  static instances = []
  constructor(url, options) {
    this.url = String(url)
    this.headers = options?.headers ?? {}
    this.readyState = 0
    this.listeners = new Map()
    this.sent = []
    FakeWebSocket.instances.push(this)
    const plan = FakeWebSocket.connectPlan.shift() ?? {}
    queueMicrotask(() => {
      if (plan.failConnect !== undefined) {
        this.emit('error', { message: plan.failConnect })
        return
      }
      this.readyState = 1
      this.emit('open', {})
    })
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, [])
    this.listeners.get(type).push(fn)
  }
  removeEventListener(type, fn) {
    this.listeners.set(type, (this.listeners.get(type) ?? []).filter((entry) => entry !== fn))
  }
  emit(type, event) {
    for (const fn of this.listeners.get(type) ?? []) fn(event)
  }
  send(text) {
    this.sent.push(text)
    const plan = FakeWebSocket.sendPlan.shift() ?? { frames: [] }
    queueMicrotask(() => {
      if (plan.failSend !== undefined) {
        this.emit('error', { message: plan.failSend })
        return
      }
      for (const frame of plan.frames) {
        this.emit('message', { data: typeof frame === 'string' ? frame : JSON.stringify(frame) })
      }
      if (plan.close !== undefined) {
        this.readyState = 3
        this.emit('close', { code: plan.close.code ?? 1000, reason: plan.close.reason ?? '', wasClean: plan.close.wasClean ?? true })
      }
    })
  }
  close(code = 1000, reason = '') {
    if (this.readyState === 3) return
    this.readyState = 3
    this.emit('close', { code, reason, wasClean: true })
  }
}

const realWebSocket = globalThis.WebSocket
globalThis.WebSocket = FakeWebSocket

const responsesTextFrames = () => [
  { type: 'response.created', response: { id: 'resp_ws_1', status: 'in_progress' } },
  { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_ws_1', role: 'assistant', content: [] } },
  { type: 'response.output_text.delta', output_index: 0, item_id: 'msg_ws_1', delta: 'Hello' },
  { type: 'response.output_text.delta', output_index: 0, item_id: 'msg_ws_1', delta: ' there' },
  { type: 'response.output_item.done', output_index: 0, item: { type: 'message', id: 'msg_ws_1', role: 'assistant', status: 'completed', content: [{ type: 'output_text', text: 'Hello there' }] } },
  { type: 'response.completed', response: { id: 'resp_ws_1', status: 'completed', output: [], usage: { input_tokens: 20, output_tokens: 6, input_tokens_details: { cached_tokens: 4 }, output_tokens_details: { reasoning_tokens: 0 }, total_tokens: 26 } } },
]

const responsesToolFrames = () => [
  { type: 'response.created', response: { id: 'resp_ws_2', status: 'in_progress' } },
  { type: 'response.output_item.added', output_index: 0, item: { type: 'reasoning', id: 'rs_ws_1', summary: [] } },
  { type: 'response.reasoning_summary_text.delta', output_index: 0, item_id: 'rs_ws_1', delta: 'need the weather' },
  { type: 'response.output_item.done', output_index: 0, item: { type: 'reasoning', id: 'rs_ws_1', summary: [{ type: 'summary_text', text: 'need the weather' }] } },
  { type: 'response.output_item.added', output_index: 1, item: { type: 'function_call', id: 'fc_ws_1', call_id: 'call_ws_9', name: 'weather', arguments: '' } },
  { type: 'response.function_call_arguments.delta', output_index: 1, item_id: 'fc_ws_1', delta: '{"city":' },
  { type: 'response.function_call_arguments.delta', output_index: 1, item_id: 'fc_ws_1', delta: '"Paris"}' },
  { type: 'response.output_item.done', output_index: 1, item: { type: 'function_call', id: 'fc_ws_1', call_id: 'call_ws_9', name: 'weather', arguments: '{"city":"Paris"}' } },
  { type: 'response.completed', response: { id: 'resp_ws_2', status: 'completed', output: [], usage: { input_tokens: 40, output_tokens: 12, input_tokens_details: { cached_tokens: 0 }, output_tokens_details: { reasoning_tokens: 3 }, total_tokens: 52 } } },
]

const codexWsScenarios = [
  // A plain turn over the WebSocket: one response.create frame, text back.
  { name: 'codex-ws-text', transport: 'websocket', sessionId: 'sess-ws-text',
    context: () => ({ systemPrompt: 'be helpful', messages: [userText('hi')] }),
    turns: [{ frames: responsesTextFrames() }] },
  // Tools and reasoning carry the same event shapes as the SSE transport.
  { name: 'codex-ws-tools', transport: 'websocket', sessionId: 'sess-ws-tools',
    context: (m) => toolHistory(m), turns: [{ frames: responsesToolFrames() }] },
  // Transport removed from the wire: the WebSocket connect fails before the
  // request starts, so pi-ai falls back to the SSE request for that session.
  { name: 'codex-ws-fallback-to-sse', transport: 'auto', sessionId: 'sess-ws-fallback',
    context: () => ({ systemPrompt: 'be helpful', messages: [userText('hi')] }),
    turns: [{ failConnect: 'connect ECONNREFUSED' }], sseRespond: responsesTextBody },
  // A connection-limit error before the stream started is retried once on a
  // fresh socket.
  { name: 'codex-ws-connection-limit-retry', transport: 'websocket', sessionId: 'sess-ws-limit',
    context: () => ({ systemPrompt: 'be helpful', messages: [userText('hi')] }),
    turns: [{
      attempts: [
        { frames: [{ type: 'error', code: 'websocket_connection_limit_reached', message: 'too many connections' }] },
        { frames: responsesTextFrames() },
      ],
    }] },
  // websocket-cached: the second turn reuses the socket, sends only the delta
  // input and pins it to the previous response id.
  { name: 'codex-ws-cached-continuation', transport: 'websocket-cached', sessionId: 'sess-ws-cached',
    context: () => ({ systemPrompt: 'be helpful', messages: [userText('hi')] }),
    turns: [{ frames: responsesTextFrames() }, { continue: true, frames: responsesTextFrames() }] },
]

const codexWsModule = apis['openai-codex-responses']
for (const s of codexWsScenarios) {
  const model = catalogModel('openai-codex', 'gpt-5.6-luna')
  const turns = []
  const requests = []
  const connects = []
  const sends = []
  FakeWebSocket.instances.length = 0
  FakeWebSocket.connectPlan.length = 0
  FakeWebSocket.sendPlan.length = 0
  let context = null
  let previousAssistant = null
  for (const turn of s.turns) {
    const attempts = turn.attempts ?? [turn]
    for (const attempt of attempts) {
      if (attempt.failConnect !== undefined) {
        FakeWebSocket.connectPlan.push({ failConnect: attempt.failConnect })
        connects.push({ fail: true })
      } else {
        FakeWebSocket.connectPlan.push({})
        const entry = { frames: attempt.frames, ...(attempt.close === undefined ? {} : { close: attempt.close }) }
        FakeWebSocket.sendPlan.push(entry)
        connects.push({ fail: false })
        sends.push(entry)
      }
    }
    if (context === null) {
      context = typeof s.context === 'function' ? s.context(model) : s.context
    } else if (turn.continue) {
      context = {
        systemPrompt: context.systemPrompt,
        messages: [...context.messages, previousAssistant, userText('and tomorrow?')],
      }
    }
    const options = {
      apiKey: codexToken(),
      sessionId: s.sessionId,
      transport: s.transport,
      fetch: async (url, init) => {
        const reply = s.sseRespond(model)
        requests.push({
          url: String(url),
          method: init?.method ?? 'GET',
          headers: Object.fromEntries(new Headers(init?.headers).entries()),
          body: typeof init?.body === 'string' ? init.body : null,
          bodyBase64: init?.body === undefined ? null : Buffer.from(init.body).toString('base64'),
        })
        return new Response(reply, { status: 200, headers: { 'content-type': 'text/event-stream' } })
      },
    }
    const events = []
    let final = null
    let error = null
    try {
      for await (const event of codexWsModule.streamSimple(model, normalizeContext(context), options)) {
        const record = { type: event.type }
        if (event.contentIndex !== undefined) record.contentIndex = event.contentIndex
        if (event.delta !== undefined) record.delta = event.delta
        if (event.content !== undefined) record.content = event.content
        if (event.toolCall !== undefined) record.toolCall = event.toolCall
        if (event.type === 'done') final = JSON.parse(JSON.stringify(event.message))
        if (event.type === 'error') final = JSON.parse(JSON.stringify(event.error))
        events.push(record)
      }
    } catch (e) {
      error = String(e?.message ?? e)
    }
    previousAssistant = final
    turns.push({ events, final, error, context })
  }
  const sockets = FakeWebSocket.instances.map((socket) => ({
    url: socket.url,
    // The handshake headers pi-ai passes; `Headers` would lowercase them.
    headers: Object.fromEntries(Object.entries(socket.headers).map(([name, value]) => [name.toLowerCase(), String(value)])),
    sent: socket.sent.map((text) => JSON.parse(text)),
  }))
  results.push({
    api: 'openai-codex-responses',
    name: s.name,
    provider: 'openai-codex',
    via: 'codex-websocket',
    model: JSON.parse(JSON.stringify(model)),
    options: { apiKey: codexToken(), sessionId: s.sessionId, transport: s.transport },
    status: 200,
    unported: false,
    patchedModel: false,
    transport: 'websocket',
    hideProcess: false,
    requests: requests.map((request) => ({ ...request, comparableHeaders: comparableHeaders(request.headers) })),
    sockets,
    // The scripted transport, in the order the fake delivered it: one connect
    // outcome per connection and one frame set per sent request.
    connects,
    sends,
    turns,
  })
}
globalThis.WebSocket = realWebSocket
// The session cache arms 5-minute idle timers; clearing them lets the recorder
// process exit instead of idling until they fire.
codexWsModule.closeOpenAICodexWebSocketSessions()

// ---------------------------------------------------------------------------
// Bedrock credential sources
// ---------------------------------------------------------------------------
// The Bedrock protocol resolves AWS credentials through the AWS SDK's
// `defaultProvider` chain. These scenarios point every network-capable source
// at a local server (the SDK honours AWS_ENDPOINT_URL_STS / _SSO /
// AWS_EC2_METADATA_SERVICE_ENDPOINT) so the recorded exchange is the SDK's own:
// the requests it makes to obtain credentials, and the Bedrock request that
// carries the temporary keys.

const { createServer } = await import('node:http')

function recordServer(handler) {
  const state = { requests: [] }
  const server = createServer((request, response) => {
    let body = ''
    request.on('data', (chunk) => { body += chunk })
    request.on('end', () => {
      const reply = handler(request, body)
      state.requests.push({
        method: request.method,
        url: request.url,
        headers: Object.fromEntries(Object.entries(request.headers).map(([name, value]) => [name, String(value)])),
        body,
        response: { status: reply.status ?? 200, body: reply.body ?? '' },
      })
      response.writeHead(reply.status ?? 200, { 'content-type': reply.contentType ?? 'text/plain', ...(reply.headers ?? {}) })
      response.end(reply.body ?? '')
    })
  })
  return { state, server, start: () => new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}`))) }
}

const stsXML = (access, secret, token, expiration = '2030-01-01T00:00:00Z', action = 'AssumeRole') => `<?xml version="1.0" encoding="UTF-8"?>
<${action}Response xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <${action}Result>
    <Credentials>
      <AccessKeyId>${access}</AccessKeyId>
      <SecretAccessKey>${secret}</SecretAccessKey>
      <SessionToken>${token}</SessionToken>
      <Expiration>${expiration}</Expiration>
    </Credentials>
  </${action}Result>
</${action}Response>`

const ssoJSON = (access, secret, token, expiration = 1900000000000) => JSON.stringify({
  roleCredentials: { accessKeyId: access, secretAccessKey: secret, sessionToken: token, expiration },
})

// A fixed P-256 session key for the aws-login fixtures, so the recorded DPoP
// proof can be verified against it (test material only).
const LOGIN_DPOP_KEY = '-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIHQkb8IHykMNxtbU6E9wJLO4umZkGDjr22p5pMR/lYeFoAoGCCqGSM49\nAwEHoUQDQgAEscFQuAD/7XjPqzoHiyip0ayenLuJbqaAWlNSerXk+turAFafvOws\n5jprdKoKy5Ycu5a3rsVzbXG4osTamDuQ9w==\n-----END EC PRIVATE KEY-----\n'

const bedrockCredentialScenarios = [
  {
    name: 'imds',
    fixtures: () => ({}),
    env: (endpoints) => ({
      AWS_REGION: 'us-east-1',
      AWS_EC2_METADATA_SERVICE_ENDPOINT: endpoints.imds,
      AWS_EC2_METADATA_V1_DISABLED: undefined,
    }),
    servers: {
      imds: () => (request) => {
        if (request.method === 'PUT' && request.url === '/latest/api/token') return { body: 'imds-token-1' }
        if (request.url === '/latest/meta-data/iam/security-credentials/') return { body: 'test-role' }
        if (request.url === '/latest/meta-data/iam/security-credentials/test-role') {
          return {
            contentType: 'application/json',
            body: JSON.stringify({
              Code: 'Success', LastUpdated: '2026-12-03T00:00:00Z', Type: 'AWS-HMAC',
              AccessKeyId: 'ASIAIMDSEXAMPLE', SecretAccessKey: 'imds-secret-key', Token: 'imds-session-token',
              Expiration: '2030-01-01T00:00:00Z',
            }),
          }
        }
        return { status: 404, body: 'not found' }
      },
    },
  },
  {
    name: 'assume-role-profile',
    fixtures: (dir) => ({
      credentials: `[default]\naws_access_key_id = AKIDBASE\naws_secret_access_key = base-secret\n`,
      config: `[profile assumed]\nrole_arn = arn:aws:iam::123456789012:role/BedrockRole\nsource_profile = default\nrole_session_name = bedrock-session\nregion = eu-west-1\n`,
    }),
    env: (endpoints) => ({
      AWS_PROFILE: 'assumed',
      AWS_REGION: 'eu-west-1',
      AWS_ENDPOINT_URL_STS: endpoints.sts,
    }),
    servers: { sts: () => () => ({ contentType: 'text/xml', body: stsXML('ASIAASSUMED', 'assumed-secret', 'assumed-session-token') }) },
  },
  {
    name: 'web-identity-env',
    fixtures: () => ({ 'web-identity-token': 'web-identity-token-1\n' }),
    env: (endpoints) => ({
      AWS_REGION: 'us-east-2',
      AWS_ROLE_ARN: 'arn:aws:iam::123456789012:role/WebIdentityRole',
      AWS_ROLE_SESSION_NAME: 'web-identity-session',
      AWS_WEB_IDENTITY_TOKEN_FILE: '{dir}/web-identity-token',
      AWS_ENDPOINT_URL_STS: endpoints.sts,
    }),
    servers: { sts: () => () => ({ contentType: 'text/xml', body: stsXML('ASIAWEBIDENTITY', 'web-identity-secret', 'web-identity-session-token', '2030-01-01T00:00:00Z', 'AssumeRoleWithWebIdentity') }) },
  },
  {
    name: 'sso-profile',
    fixtures: (dir) => {
      const startUrl = 'https://example.awsapps.com/start'
      const hash = createHash('sha1').update(startUrl).digest('hex')
      return {
        config: `[profile sso-profile]\nsso_start_url = ${startUrl}\nsso_region = us-west-2\nsso_account_id = 123456789012\nsso_role_name = BedrockSSORole\nregion = us-west-2\n`,
        // The SDK reads the CLI's cache from $HOME/.aws/sso/cache/<sha1(startUrl)>.json.
        [join('.aws/sso/cache', `${hash}.json`)]: JSON.stringify({ startUrl, region: 'us-west-2', accessToken: 'sso-access-token-1', expiresAt: '2030-01-01T00:00:00Z' }),
      }
    },
    env: (endpoints) => ({
      AWS_PROFILE: 'sso-profile',
      AWS_REGION: 'us-west-2',
      AWS_ENDPOINT_URL_SSO: endpoints.sso,
    }),
    servers: { sso: () => () => ({ contentType: 'application/json', body: ssoJSON('ASIASSOEXAMPLE', 'sso-secret-key', 'sso-session-token') }) },
  },
  {
    // credential_process: the profile names a program; the SDK runs it through
    // the shell and reads the credential JSON from stdout (stderr is ignored on
    // success).
    name: 'credential-process',
    fixtures: () => ({
      'cred.sh': `#!/bin/sh\necho "diagnostic on stderr" >&2\necho '{"Version":1,"AccessKeyId":"ASIAPROCESS","SecretAccessKey":"process-secret","SessionToken":"process-session-token","Expiration":"2030-01-01T00:00:00Z"}'\n`,
      config: `[profile process-profile]\ncredential_process = sh {dir}/cred.sh\nregion = us-east-1\n`,
    }),
    env: () => ({ AWS_PROFILE: 'process-profile', AWS_REGION: 'us-east-1' }),
    servers: {},
  },
  {
    // An MFA-requiring profile: the default chain supplies no mfaCodeProvider,
    // so the profile is refused before any exchange (the error surfaces as-is).
    name: 'mfa-profile',
    fixtures: () => ({
      config: `[profile mfa-profile]\nrole_arn = arn:aws:iam::123456789012:role/MfaRole\nsource_profile = base\nmfa_serial = arn:aws:iam::123456789012:mfa/tester\n`,
      credentials: `[base]\naws_access_key_id = AKIDBASE\naws_secret_access_key = base-secret\n`,
    }),
    env: () => ({ AWS_PROFILE: 'mfa-profile', AWS_REGION: 'us-east-1', AWS_EC2_METADATA_DISABLED: 'true' }),
    servers: {},
  },
  {
    // aws login: the CLI's cached session token carries the temporary keys; a
    // token that is not near expiry is used as-is (no exchange).
    name: 'login-cached',
    fixtures: (dir) => {
      const session = 'arn:aws:iam::123456789012:user/login-cached'
      const hash = createHash('sha256').update(Buffer.from(session, 'utf8')).digest('hex')
      return {
        config: `[profile login-cached]\nlogin_session = ${session}\nregion = us-east-1\n`,
        [join('.aws/login/cache', `${hash}.json`)]: JSON.stringify({
          accessToken: { accessKeyId: 'ASIACACHEDLOGIN', secretAccessKey: 'cached-login-secret', sessionToken: 'cached-login-token', accountId: '123456789012', expiresAt: '2030-01-01T00:00:00.000Z' },
          clientId: 'client-cached', refreshToken: 'refresh-cached', dpopKey: LOGIN_DPOP_KEY, signInRegion: 'us-east-1',
        }, null, 2),
      }
    },
    env: () => ({ AWS_PROFILE: 'login-cached', AWS_REGION: 'us-east-1', AWS_EC2_METADATA_DISABLED: 'true' }),
    servers: {},
  },
  {
    // aws login refresh: an expired cached token is exchanged for a new one
    // (POST /v1/token with a DPoP proof) and written back to the cache.
    name: 'login-refresh',
    fixtures: (dir) => {
      const session = 'arn:aws:iam::123456789012:user/login-refresh'
      const hash = createHash('sha256').update(Buffer.from(session, 'utf8')).digest('hex')
      return {
        config: `[profile login-refresh]\nlogin_session = ${session}\nregion = us-east-1\n`,
        [join('.aws/login/cache', `${hash}.json`)]: JSON.stringify({
          accessToken: { accessKeyId: 'ASIAEXPIREDLOGIN', secretAccessKey: 'expired-login-secret', sessionToken: 'expired-login-token', accountId: '123456789012', expiresAt: '2020-01-01T00:00:00.000Z' },
          clientId: 'client-refresh', refreshToken: 'refresh-old', dpopKey: LOGIN_DPOP_KEY, signInRegion: 'us-east-1',
        }, null, 2),
        'login-session': session,
      }
    },
    env: (endpoints) => ({
      AWS_PROFILE: 'login-refresh', AWS_REGION: 'us-east-1', AWS_EC2_METADATA_DISABLED: 'true',
      AWS_ENDPOINT_URL_SIGNIN: endpoints.signin,
    }),
    servers: {
      signin: () => () => ({
        contentType: 'application/json',
        body: JSON.stringify({ accessToken: { accessKeyId: 'ASIANEWLOGIN', secretAccessKey: 'new-login-secret', sessionToken: 'new-login-token' }, refreshToken: 'refresh-new', expiresIn: 900, tokenType: 'Bearer' }),
      }),
    },
    after: (dir, fixtures) => ({
      // The rewritten cache file, with the one volatile member marked.
      tokenAfter: readFileSync(join(dir, '.aws/login/cache',
        `${createHash('sha256').update(Buffer.from(fixtures['login-session'], 'utf8')).digest('hex')}.json`), 'utf8'),
    }),
  },
]

for (const scenario of bedrockCredentialScenarios) {
  const dir = mkdtempSync(join(nodeTmpdir(), 'pi-ai-bedrock-'))
  const servers = {}
  const endpoints = {}
  for (const [name, handler] of Object.entries(scenario.servers)) {
    const recorder = recordServer(handler())
    servers[name] = recorder
    endpoints[name] = await recorder.start()
  }
  const fixtures = scenario.fixtures(dir) ?? {}
  for (const [name, content] of Object.entries(fixtures)) {
    const path = join(dir, name)
    mkdirSync(dirname(path), { recursive: true })
    // {dir} stands for the recorder's temp directory, as in the recorded env.
    writeFileSync(path, content.replaceAll('{dir}', dir))
  }
  const envTemplate = scenario.env(endpoints)
  const env = {}
  for (const [name, value] of Object.entries(envTemplate)) {
    if (value === undefined) continue
    env[name] = value.replaceAll('{dir}', dir)
  }
  if (fixtures.credentials !== undefined) env.AWS_SHARED_CREDENTIALS_FILE = join(dir, 'credentials')
  if (fixtures.config !== undefined) env.AWS_CONFIG_FILE = join(dir, 'config')
  // The SSO and aws-login caches are only looked for under $HOME.
  if (Object.keys(fixtures).some((name) => name.startsWith('.aws/'))) env.HOME = dir
  // The SDK's chain reads the process environment.
  const saved = {}
  for (const [name, value] of Object.entries(env)) {
    saved[name] = process.env[name]
    process.env[name] = value
  }
  const model = catalogModel('amazon-bedrock', 'anthropic.claude-fable-5')
  const context = { systemPrompt: 'be helpful', messages: [userText('hi')] }
  const reply = Buffer.concat([
    bedrockEvent('messageStart', { role: 'assistant' }),
    bedrockEvent('contentBlockDelta', { contentBlockIndex: 0, delta: { text: 'Hello' } }),
    bedrockEvent('contentBlockStop', { contentBlockIndex: 0 }),
    bedrockEvent('messageStop', { stopReason: 'end_turn' }),
    bedrockEvent('metadata', { usage: { inputTokens: 10, outputTokens: 2, totalTokens: 12 } }),
  ])
  smithy.reply = { status: 200, headers: { 'content-type': 'application/vnd.amazon.eventstream' }, body: reply }
  smithy.requests.length = 0
  const events = []
  let final = null
  let error = null
  try {
    for await (const event of apis['bedrock-converse-stream'].streamSimple(model, normalizeContext(context), { env })) {
      const record = { type: event.type }
      if (event.contentIndex !== undefined) record.contentIndex = event.contentIndex
      if (event.delta !== undefined) record.delta = event.delta
      if (event.content !== undefined) record.content = event.content
      if (event.toolCall !== undefined) record.toolCall = event.toolCall
      if (event.type === 'done') final = JSON.parse(JSON.stringify(event.message))
      if (event.type === 'error') final = JSON.parse(JSON.stringify(event.error))
      events.push(record)
    }
  } catch (e) {
    error = String(e?.message ?? e)
  } finally {
    for (const [name, value] of Object.entries(saved)) {
      if (value === undefined) delete process.env[name]
      else process.env[name] = value
    }
    for (const recorder of Object.values(servers)) recorder.server.close()
  }
  const credentialRequests = {}
  for (const [name, recorder] of Object.entries(servers)) {
    credentialRequests[name] = recorder.state.requests.map((request) => ({
      method: request.method,
      url: request.url,
      headers: Object.fromEntries(Object.entries(request.headers).filter(([header]) => header.startsWith('x-amz-sso') || header === 'content-type')),
      body: request.body,
      // The DPoP proof is per-request (jti/iat/signature): it is recorded for
      // structural verification, in `dpopProof`, not as a comparable header.
      dpop: request.headers.dpop,
      response: request.response,
    }))
  }
  const bedrockRequests = smithy.requests.map((entry) => ({
    url: entry.url,
    method: entry.method,
    headers: entry.headers,
    body: entry.bodyText,
    bodyBase64: entry.bodyBase64,
  }))
  const after = scenario.after ? scenario.after(dir, fixtures) : {}
  if (after.tokenAfter !== undefined) {
    // The refreshed expiry is wall-clock dependent; mask it and keep the rest
    // of the rewritten file byte-exact.
    const token = JSON.parse(after.tokenAfter)
    token.accessToken.expiresAt = '{refreshedAt}'
    after.tokenAfter = JSON.stringify(token, null, 2)
  }
  results.push({
    api: 'bedrock-converse-stream',
    name: scenario.name,
    provider: 'amazon-bedrock',
    via: 'bedrock-credentials',
    model,
    context,
    after,
    // `{dir}` stands for the recorder's temp directory: the replay rewrites it
    // to its own and serves the same responses.
    options: {
      env: Object.fromEntries(Object.entries(env).map(([name, value]) => [name, value.replaceAll(dir, '{dir}')])),
    },
    fixtures,
    status: 200,
    unported: false,
    patchedModel: false,
    transport: 'smithy',
    hideProcess: false,
    credentialRequests,
    requests: bedrockRequests.map((request) => ({ ...request, comparableHeaders: comparableHeaders(request.headers) })),
    events,
    final,
    error,
  })
}

// ---------------------------------------------------------------------------
// SigV4 vectors
// ---------------------------------------------------------------------------
// The published @smithy/signature-v4 signs a few fixed requests at a fixed
// signing date with a Node-crypto SHA-256/HMAC implementation; the Go signer
// must reproduce the same Authorization header. Bedrock request bodies are
// otherwise unsigned (bearer token) in the scenarios above, so this is where
// the signing path is pinned.
const { SignatureV4 } = await import(pathToFileURL(join(root, 'frontend/node_modules/@smithy/signature-v4/dist-cjs/index.js')).href)
const nodeCrypto = await import('node:crypto')

class NodeCryptoHash {
  constructor(secret) {
    this.secret = secret
    this.chunks = []
  }
  update(data) {
    this.chunks.push(Buffer.from(data))
    return this
  }
  async digest() {
    const data = Buffer.concat(this.chunks)
    if (this.secret !== undefined) return nodeCrypto.createHmac('sha256', Buffer.from(this.secret)).update(data).digest()
    return nodeCrypto.createHash('sha256').update(data).digest()
  }
  static create() {
    return new NodeCryptoHash()
  }
}

const sigv4Vectors = []
async function sigv4Vector({ name, credentials, region = 'us-east-1', service = 'bedrock', signingDate = '2026-12-03T10:12:04Z', request }) {
  const signer = new SignatureV4({ credentials, region, service, sha256: NodeCryptoHash })
  const body = request.body === undefined ? undefined : Buffer.from(request.body)
  const signed = await signer.signRequest(
    {
      method: request.method ?? 'POST',
      protocol: 'https:',
      hostname: request.hostname,
      path: request.path,
      query: request.query ?? {},
      headers: Object.fromEntries(Object.entries(request.headers ?? {}).map(([k, v]) => [k.toLowerCase(), v])),
      ...(body === undefined ? {} : { body }),
    },
    { signingDate: new Date(signingDate) },
  )
  sigv4Vectors.push({
    name,
    credentials,
    region,
    service,
    signingDate,
    request: {
      method: request.method ?? 'POST',
      hostname: request.hostname,
      path: request.path,
      query: request.query ?? {},
      headers: Object.fromEntries(Object.entries(request.headers ?? {}).map(([k, v]) => [k.toLowerCase(), v])),
      bodyBase64: body === undefined ? null : body.toString('base64'),
    },
    expected: {
      authorization: signed.headers.authorization,
      amzDate: signed.headers['x-amz-date'],
      contentSha256: signed.headers['x-amz-content-sha256'] ?? null,
      securityToken: signed.headers['x-amz-security-token'] ?? null,
    },
  })
}

await sigv4Vector({
  name: 'converse-stream-static-keys',
  credentials: { accessKeyId: 'AKIDEXAMPLE', secretAccessKey: 'wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY' },
  request: {
    hostname: 'bedrock-runtime.us-east-1.amazonaws.com',
    path: '/model/anthropic.claude-fable-5/converse-stream',
    headers: { 'content-type': 'application/json' },
    body: '{"messages":[{"role":"user","content":[{"text":"hi"}]}]}',
  },
})
await sigv4Vector({
  name: 'converse-stream-session-token',
  credentials: {
    accessKeyId: 'ASIAEXAMPLE',
    secretAccessKey: 'wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY',
    sessionToken: 'session-token+with/slash==',
  },
  region: 'eu-west-1',
  request: {
    hostname: 'bedrock-runtime.eu-west-1.amazonaws.com',
    path: '/model/anthropic.claude-fable-5/converse-stream',
    headers: { 'content-type': 'application/json' },
    body: '{"messages":[]}',
  },
})
await sigv4Vector({
  name: 'query-and-escaped-path',
  credentials: { accessKeyId: 'AKIDEXAMPLE', secretAccessKey: 'wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY' },
  region: 'ap-southeast-2',
  request: {
    hostname: 'bedrock-runtime.ap-southeast-2.amazonaws.com',
    path: '/model/arn%3Aaws%3Abedrock%3Aus-east-1%3A123456789012%3Ainference-profile%2Fus.anthropic.claude-fable-5/converse-stream',
    query: { trace: 'off', 'x-id': 'ConverseStream' },
    headers: { 'content-type': 'application/json' },
    body: '{}',
  },
})
await sigv4Vector({
  name: 'explicit-host-header',
  credentials: { accessKeyId: 'AKIDEXAMPLE', secretAccessKey: 'wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY' },
  request: {
    hostname: 'bedrock-runtime.us-east-1.amazonaws.com',
    path: '/model/amazon.nova-2-lite-v1%3A0/converse-stream',
    headers: { host: 'bedrock-runtime.us-east-1.amazonaws.com', 'content-type': 'application/json' },
    body: '{"messages":[]}',
  },
})
await sigv4Vector({
  name: 'unicode-header-and-get',
  credentials: { accessKeyId: 'AKIDEXAMPLE', secretAccessKey: 'wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY' },
  service: 'bedrock',
  request: {
    method: 'GET',
    hostname: 'bedrock-runtime.us-west-2.amazonaws.com',
    path: '/models',
    headers: { 'x-custom': 'héllo  world', 'content-type': 'application/json' },
  },
})

// The full builtin provider list and every served protocol's model ids: the
// Go catalog (catalog.generated.json) must list the same providers.
const catalogDump = all.builtinProviders().map((provider) => ({
  id: provider.id,
  name: provider.name,
  apis: [...new Set((all.getBuiltinModels(provider.id) ?? []).map((m) => m.api))].sort(),
  models: (all.getBuiltinModels(provider.id) ?? []).length,
}))

// pi-ai also ships classifier models (system-one decision APIs). DSH has no
// classifier consumer — its catalog routes chat models only and nothing calls
// `classify` — so the Go build serves none of these; the inventory is recorded
// so a test can prove the exclusion rather than assume it.
const classifierDump = all.builtinProviders()
  .map((provider) => ({
    id: provider.id,
    models: (all.getBuiltinClassifierModels(provider.id) ?? []).map((model) => ({ id: model.id, api: model.api })),
  }))
  .filter((provider) => provider.models.length > 0)

const out = join(root, 'packages/llm/llm-pi-ai/testdata/pi-ai-wire.json')
mkdirSync(dirname(out), { recursive: true })
writeFileSync(out, JSON.stringify({ piAiVersion, catalog: catalogDump, classifierModels: classifierDump, sigv4Vectors, scenarios: results }, null, 1) + '\n')
const digest = nodeCrypto.createHash('sha256').update(JSON.stringify(results)).digest('hex').slice(0, 12)
console.log(`wrote ${out}: ${results.length} scenarios, ${sigv4Vectors.length} sigv4 vectors, sha256:${digest}`)
for (const r of results) {
  if (r.via === 'codex-websocket') {
    const frames = r.sockets.reduce((total, socket) => total + socket.sent.length, 0)
    const events = r.turns.reduce((total, turn) => total + turn.events.length, 0)
    const stops = r.turns.map((turn) => turn.final?.stopReason ?? 'none').join(',')
    console.log(` ${r.api}/${r.name}: ${r.sockets.length} socket(s), ${frames} frame(s), ${events} events, final=${stops}`)
    continue
  }
  console.log(` ${r.api}/${r.name}: ${r.requests.length} request(s), ${r.events.length} events, error=${r.error ?? 'none'}, final=${r.final?.stopReason ?? 'none'}`)
}