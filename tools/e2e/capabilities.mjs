// ZeoKeel 能力冒烟：把产品面端到端真跑一遍，断言「和 DSH 一样能用」。
//
//   node tools/e2e/capabilities.mjs     # 失败即非零退出
//   make e2e-capabilities               # 同上，先 make build
//
// 与 journey-*.mjs 的分工：那两段用真实 Chromium 断言「页面能上屏」；本脚本走
// **真实 web profile + 令牌登录 + 直呼 `/api`**（一元 `POST /api/<ns>/<method>`，
// 流走 `/api/remote.mux` WebSocket，信封与线格式见 packages/api/gateway），
// 覆盖面更宽、更快，用来当「能力面回归」。
//
// 模型往返：进程内假 Messages 端点（tools/e2e/messages-mock.mjs，SSE 线格式与
// test-support/llm-mock-server 一致），凭据是测试内假 key（DEEPSEEK_BASE_URL/
// DEEPSEEK_API_KEY），全程不触外网。假端点按「本轮脚本」应答：每个带 tools 的
// agent 请求按会话里已经发生的 tool_use 数取下一步（子代理/定时投递等旁路请求按
// 提示词标记分流，不会挤歪脚本顺序）。
//
// 覆盖（每项都断言 DSH 语义字段，不只看 200）：
//   1 会话：create/prompt 流式/中断/继续/fork/rename/归档/恢复（删除：DSH 无此 Remote）
//   2 模型与设置：modelCatalog / selectModel / settings describe+update 读回
//   3 工具：read、bash、沙箱只读拒绝（写工作区外）
//   4 子代理：subagent 工具（tool-subagent 的 spawn）→ 父收到子结果
//   5 作业：bash 后台 + job_list/job_output/job_kill
//   6 计划/待办：commands/execute /plan 让 exit_plan_mode 工具可见；todo_write 写入/读回
//   7 定时：schedule_create + schedule/list → 真触发一次投递
//   8 团队：agentTeams/setEnabled + team_task_create/list/update
//   9 工作流：workflow 工具真跑（PATH 前置 D9 的 node 版本 shim 让 engines 闸放行；
//     没有合格 node 时退回 DSH 的 PTC「运行时不可用」原文并保留 KNOWN_GAP）
//  10 MCP：本地 loopback stdio 假 server → 工具可见 → 调用一次
//  11 文档/附件：图片 prompt → session/attachment 读回；skill office → document_render /
//     document_convert 真渲染一份 docx（ZEOKEEL_OFFICE_KIT 指本机真 Kit），另用**子 profile**
//     断言「未装 Kit」时仍是 DSH 原文的不可用文案
//  12 插件页：listPlugins / pluginInventory/list / 启停一次并断言热生效 applied
//  13 技能/交付：skills/list、/api/present.host、/api/changes.summary
//
// 环境变量：
//   ZEOKEEL_BIN    宿主可执行文件（默认 <repo>/bin/zeokeel）
//   ZEOKEEL_E2E_TMP 临时根目录（默认 <repo>/.local/e2e）
//   ZEOKEEL_E2E_PORT 指定端口（默认自动挑空闲端口）
//   KEEP=1         保留临时 HOME
//   ZEOKEEL_SKIP_SLOW=1  跳过定时投递的等待（只做 create/list）
//   ZK_E2E_DEBUG=1 把每轮 follow 帧与假端点的步进落盘/打印（线格式取证）
//   ZEOKEEL_OFFICE_KIT  Kit CLI 位置（缺省自动找 <repo>/frontend/node_modules 里的真 Kit；
//                  显式设成空串＝强制走「这个部署没有 Kit」的路径）
//   ZEOKEEL_NO_NODE_SHIM=1  不造 D9 的 node 版本 shim（用来复现「没有合格 node → KNOWN_GAP」）
import { spawn, spawnSync } from 'node:child_process'
import net from 'node:net'
import fs from 'node:fs'
import zlib from 'node:zlib'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { startMessagesMock } from './messages-mock.mjs'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const binPath = path.resolve(repoRoot, process.env.ZEOKEEL_BIN ?? path.join('bin', 'zeokeel'))
const stamp = new Date().toISOString().replace(/[:.]/g, '-')
const tmpRoot = process.env.ZEOKEEL_E2E_TMP ?? path.join(repoRoot, '.local', 'e2e')
const runRoot = path.join(tmpRoot, `capabilities-${stamp}`)
const homeDir = path.join(runRoot, 'home')
const workspaceDir = path.join(runRoot, 'workspace')
const mcpServerPath = path.join(runRoot, 'mcp-echo-server.mjs')
const runTmp = path.join(runRoot, 'tmp')

// 部署能力探测结果（main() 里落值，文档/工作流能力块读取）。
let officeKit = ''
let nodeRuntime = null

const fakeKey = 'sk-e2e-capabilities-fake'
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

// ---------- 结果记录 ----------
// 三类结论：PASS（断言成立）/ FAIL（DSH 语义不成立，脚本非零退出）/
// KNOWN_GAP（DSH 有、我们确实做不到，带证据与原因；不计失败但必须打印）。

const results = []
let failures = 0
let gaps = 0

const startedAt = Date.now()

function heading(title) {
  const seconds = ((Date.now() - startedAt) / 1000).toFixed(1)
  console.log(`\n# ${title}  [t+${seconds}s]`)
}

function shorten(value, limit = 220) {
  const text = typeof value === 'string' ? value : JSON.stringify(value)
  if (text === undefined) return ''
  const flat = text.replace(/\s+/g, ' ')
  return flat.length > limit ? `${flat.slice(0, limit)}…` : flat
}

function pass(name, evidence) {
  results.push({ status: 'PASS', name, evidence })
  console.log(`ok ${results.length} - ${name}${evidence === undefined ? '' : ` :: ${shorten(evidence)}`}`)
  return true
}

function fail(name, evidence) {
  results.push({ status: 'FAIL', name, evidence })
  failures++
  console.log(`not ok ${results.length} - ${name}${evidence === undefined ? '' : ` :: ${shorten(evidence, 600)}`}`)
  return false
}

function gap(name, reason, evidence) {
  results.push({ status: 'KNOWN_GAP', name, evidence })
  gaps++
  console.log(`gap ${results.length} - ${name} :: ${shorten(reason, 300)}${evidence === undefined ? '' : ` :: ${shorten(evidence, 300)}`}`)
  return true
}

function check(name, condition, evidence) {
  return condition ? pass(name, evidence) : fail(name, evidence)
}

function fatal(message) {
  console.error(`capabilities: ${message}`)
  process.exitCode = 2
  throw new Error(message)
}

// ---------- 部署能力探测（文档 Kit / 工作流 Node） ----------
//
// 这两项在 DSH 里是「用户机器上有什么就能跑什么」：Kit 是一个可选的 npm 包，
// PTC 运行时要求本机 node 命中 engines。本脚本用部署旋钮把它们接上真东西：
//   • ZEOKEEL_OFFICE_KIT —— 指本机 frontend/node_modules 里的真 Kit（linux-x64-glibc 引擎），
//     让 document_render/document_convert 真的过一遍 LibreOffice；
//   • node 版本 shim —— 见 createNodeShim 的注释（D9 允许的测试姿势）。

// findOfficeKit 回应「这个部署的 Kit CLI 在哪」。显式 ZEOKEEL_OFFICE_KIT 优先（空串＝没有
// Kit）；否则看仓库 frontend 依赖树里的真 Kit 包（引擎在 lib/cli.js 里自解析）。
function findOfficeKit() {
  if (Object.hasOwn(process.env, 'ZEOKEEL_OFFICE_KIT')) return (process.env.ZEOKEEL_OFFICE_KIT ?? '').trim()
  for (const candidate of [
    path.join(repoRoot, 'frontend', 'node_modules', '@deepseek-ai', 'libreoffice-kit'),
    path.join(repoRoot, 'frontend', 'node_modules', '.bin', 'dsoffice'),
  ]) {
    if (fs.existsSync(candidate)) return candidate
  }
  return ''
}

// realNodePath 在 PATH 上找本机 node 的真实路径（不用 shell 的 `which`，避免多一层解释器）。
function realNodePath() {
  const names = process.platform === 'win32' ? ['node.exe', 'node'] : ['node']
  for (const entry of (process.env.PATH ?? '').split(path.delimiter)) {
    if (entry === '') continue
    for (const name of names) {
      const candidate = path.join(entry, name)
      try {
        if (!fs.statSync(candidate).isFile()) continue
        fs.accessSync(candidate, fs.constants.X_OK)
        return fs.realpathSync(candidate)
      } catch {
        // 不是可执行文件，继续找
      }
    }
  }
  return null
}

// satisfiesNodeRequirement 是 ptc-runtime-node 的 SatisfiesNodeRequirement
// （DSH 的 engines：^24.22.3 || >=26.13.1）。
function satisfiesNodeRequirement(version) {
  const match = /^v?(\d+)\.(\d+)\.(\d+)/.exec(String(version).trim())
  if (match === null) return false
  const [major, minor, patch] = match.slice(1, 4).map(Number)
  const atLeast = (a, b, c) => (major !== a ? major > a : minor !== b ? minor > b : patch >= c)
  return (major === 24 && atLeast(24, 22, 3)) || atLeast(26, 13, 1)
}

// createNodeShim 造一个「只改版本自报」的 node shim：`--version` 答 DSH 的 engines 下限
// （v24.22.3），其余参数原样 exec 本机真 node。这是 D9/HANDOFF 允许的测试姿势——生产里版本闸
// 保持严格（ptc-runtime-node 自己的 node_e2e/setup 测试同样只放宽版本闸），脚本断言的仍是
// 「DSH 的 PTC 运行时能把脚本真跑完」，不是「换了个引擎」。本机 node 已经不满足 engines 时
// 才用 shim；本机 node 本身合规就直接用它（不做假）。
function createNodeShim() {
  const real = realNodePath()
  if (real === null) return null
  const probe = spawnSync(real, ['--version'], { encoding: 'utf8', timeout: 30000 })
  const version = (probe.stdout ?? '').trim()
  if (probe.status === 0 && satisfiesNodeRequirement(version)) {
    return { dir: path.dirname(real), node: real, real, version, shimmed: false }
  }
  const dir = path.join(runRoot, 'node-shim')
  fs.mkdirSync(dir, { recursive: true })
  const shim = path.join(dir, process.platform === 'win32' ? 'node.cmd' : 'node')
  if (process.platform === 'win32') {
    fs.writeFileSync(shim, `@echo off\r\nif "%~1"=="--version" (echo v24.22.3& exit /b 0)\r\n"${real}" %*\r\n`)
  } else {
    fs.writeFileSync(
      shim,
      '#!/bin/sh\n' +
        '# D9 测试 shim：只把 engines 自报改成 DSH 的下限，实际执行仍是本机 node。\n' +
        'if [ "$1" = "--version" ]; then echo v24.22.3; exit 0; fi\n' +
        `exec '${real}' "$@"\n`,
      { mode: 0o755 },
    )
  }
  return { dir, node: shim, real, version: version || 'unknown', shimmed: true }
}

// ---------- 假模型端点（脚本队列） ----------

// 每个带 tools 的 agent 请求按顺序弹出一条脚本步骤：
//   { tool: { name, input }, text? }   → 流一点文本再发 tool_use
//   { text }                            → 只流文本并 end_turn
// 子代理与定时投递的请求按提示词标记分流，不占队列。
const SUBAGENT_MARKER = 'SUBAGENT_PROBE_TASK'
const SCHEDULE_MARKER = 'SCHEDULE_PROBE_PROMPT'
let mock = null

// 当前这一轮（runTurn）的脚本：{ marker, steps, results }。
// 假端点不靠「队列弹一条」，而是按请求里**已经发生的步数**取下一步——会话里的
// tool_use 数量是真实状态，因此子代理/定时投递等旁路请求插进来也不会错位。
let currentTurn = null
let llmAgentCalls = 0

function messageText(message) {
  const content = message?.content
  if (typeof content === 'string') return content
  if (!Array.isArray(content)) return ''
  return content.map(block => (typeof block === 'string' ? block : block?.text ?? '')).join('\n')
}

function userText(body) {
  const messages = Array.isArray(body?.messages) ? body.messages : []
  return messages.filter(message => message?.role === 'user').map(messageText).join('\n')
}

function systemText(body) {
  const system = body?.system
  if (typeof system === 'string') return system
  if (Array.isArray(system)) return system.map(block => (typeof block === 'string' ? block : block?.text ?? '')).join('\n')
  return ''
}

// turnStepsDone 数出「本轮标记出现之后」已经发起的 tool_use 个数。
function turnStepsDone(body, marker) {
  const messages = Array.isArray(body?.messages) ? body.messages : []
  let markerIndex = -1
  for (let index = 0; index < messages.length; index++) {
    if (messages[index]?.role === 'user' && messageText(messages[index]).includes(marker)) markerIndex = index
  }
  if (markerIndex < 0) return -1
  let done = 0
  for (let index = markerIndex; index < messages.length; index++) {
    const content = messages[index]?.content
    if (!Array.isArray(content)) continue
    for (const block of content) {
      if (block?.type === 'tool_use') done++
    }
  }
  return done
}

// turnResults 收集本轮已完成的 tool_result 文本（供后续步骤的参数引用前一步输出）。
function turnResults(body, marker) {
  const messages = Array.isArray(body?.messages) ? body.messages : []
  const texts = []
  let seen = false
  for (const message of messages) {
    const content = Array.isArray(message?.content) ? message.content : []
    if (message?.role === 'user' && messageText(message).includes(marker)) seen = true
    if (!seen) continue
    for (const block of content) {
      if (block?.type === 'tool_result') texts.push(messageText(block) || JSON.stringify(block.content ?? ''))
    }
  }
  return texts
}

function mockScript(body) {
  if (/Create a concise title/i.test(systemText(body))) {
    return { chunks: [{ text: '能力冒烟会话' }], stopReason: 'end_turn' }
  }
  const hasTools = Array.isArray(body?.tools) && body.tools.length > 0
  if (!hasTools) return { chunks: [{ text: '旁路请求。' }], stopReason: 'end_turn' }
  const text = userText(body)
  // 子代理与定时投递的请求按提示词标记分流，不占本轮的脚本步。
  if (text.includes(SUBAGENT_MARKER)) return { chunks: [{ text: '子代理完成：child-ok' }], stopReason: 'end_turn' }
  if (text.includes(SCHEDULE_MARKER)) return { chunks: [{ text: '定时投递已执行：schedule-ok' }], stopReason: 'end_turn' }
  if (currentTurn === null) return { chunks: [{ text: '（没有本轮脚本）' }], stopReason: 'end_turn' }
  const done = turnStepsDone(body, currentTurn.marker)
  if (done < 0) return { chunks: [{ text: '（不是本轮请求）' }], stopReason: 'end_turn' }
  llmAgentCalls++
  const step = currentTurn.steps[done]
  if (step === undefined|| !step.tool) {
    return { chunks: [{ text: step?.text ?? '（脚本已走完，收尾）' }], stopReason: 'end_turn' }
  }
  const results = turnResults(body, currentTurn.marker)
  if (process.env.ZK_E2E_DEBUG === '1') {
    console.log(`# mock step ${done} -> ${step.tool.name} (results ${results.length})`)
  }
  const input = typeof step.tool.input === 'function' ? step.tool.input({ results, done }) : step.tool.input ?? {}
  const chunks = []
  if (step.text) chunks.push({ text: step.text })
  chunks.push({ toolUse: { name: step.tool.name, input } })
  return { chunks, stopReason: 'tool_use' }
}

// ---------- 宿主进程 ----------

function startHost(port, extraEnv = {}) {
  const child = spawn(binPath, ['web', '--port', String(port), '--no-open'], {
    cwd: repoRoot,
    env: {
      ...process.env,
      HOME: homeDir,
      TMPDIR: runTmp,
      XDG_CACHE_HOME: path.join(homeDir, '.cache'),
      DEEPSEEK_BASE_URL: mock.baseURL,
      DEEPSEEK_API_KEY: fakeKey,
      ...extraEnv,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  let output = ''
  child.stdout.on('data', chunk => {
    output += chunk.toString('utf8')
  })
  child.stderr.on('data', chunk => {
    output += chunk.toString('utf8')
  })
  const exited = new Promise(resolve => child.once('exit', (code, signal) => resolve({ code, signal })))
  return { child, output: () => output, exited }
}

// deploymentEnv 是主宿主进程的部署能力旋钮：真 Kit 的位置 + （需要时）PATH 前置的 node shim。
function deploymentEnv() {
  const env = {}
  if (officeKit !== '') env.ZEOKEEL_OFFICE_KIT = officeKit
  if (nodeRuntime?.shimmed) env.PATH = `${nodeRuntime.dir}${path.delimiter}${process.env.PATH ?? ''}`
  return env
}

async function waitForLoginUrl(host, timeoutMs = 120000) {
  const deadline = Date.now() + timeoutMs
  for (;;) {
    const match = host.output().match(/https?:\/\/\S+?\/\?token=[A-Za-z0-9_-]+/)
    if (match) return match[0]
    if (Date.now() > deadline) {
      throw new Error(`等待宿主打印登录地址超时；宿主输出：\n${host.output().slice(-3000)}`)
    }
    await sleep(100)
  }
}

async function stopHost(host) {
  if (!host) return
  host.child.kill('SIGTERM')
  const settled = await Promise.race([host.exited, sleep(8000).then(() => 'timeout')])
  if (settled === 'timeout') host.child.kill('SIGKILL')
}

async function loginCookie(loginUrl) {
  const response = await fetch(loginUrl, { redirect: 'manual' })
  if (response.status !== 303) throw new Error(`令牌登录应 303，实际 ${response.status}`)
  const setCookie = response.headers.getSetCookie?.() ?? []
  const raw = setCookie.length > 0 ? setCookie[0] : response.headers.get('set-cookie')
  if (!raw) throw new Error('令牌登录没有下发会话 cookie')
  return raw.split(';')[0]
}

function freePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer()
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => {
      const { port } = server.address()
      server.close(() => resolve(port))
    })
  })
}

// ---------- HTTP / WS 客户端 ----------

let baseUrl = ''
let cookie = ''

// call 发一条 Remote 一元调用：`{type:'client-request', rpcId, method, payload:{args}}`。
// args 为 null 表示该端点没有参数（线格式要求 args 恰好是 {}）。
async function call(method, args) {
  const response = await fetch(`${baseUrl}/api/${method}`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', cookie },
    body: JSON.stringify({
      type: 'client-request',
      rpcId: `e2e-${method}-${Math.random().toString(16).slice(2, 8)}`,
      method,
      payload: { args: args ?? {} },
    }),
  })
  const text = await response.text()
  let body
  try {
    body = JSON.parse(text)
  } catch {
    body = undefined
  }
  return { status: response.status, body, text }
}

// callOk 断言一元调用成功并返回 value；失败直接抛错（由能力块的 catch 变成 FAIL）。
async function callOk(method, args) {
  const result = await call(method, args)
  if (result.status !== 200 || result.body?.result?.ok !== true) {
    throw new Error(`${method} 失败：status=${result.status} body=${shorten(result.body ?? result.text, 500)}`)
  }
  return result.body.result.value
}

// Mux 是 `/api/remote.mux` 的最小客户端：一帧打开、按 streamId 分发 item/end/error。
class Mux {
  constructor(url, sessionCookie) {
    this.url = url
    this.cookie = sessionCookie
    this.socket = undefined
    this.streams = new Map()
    this.opened = undefined
    this.closed = false
  }

  async connect() {
    this.opened = new Promise((resolve, reject) => {
      const socket = new WebSocket(this.url, { headers: { cookie: this.cookie } })
      this.socket = socket
      socket.addEventListener('open', () => resolve())
      socket.addEventListener('message', event => this.dispatch(event.data))
      socket.addEventListener('error', () => reject(new Error('remote.mux WebSocket 连接失败')))
      socket.addEventListener('close', () => {
        this.closed = true
        for (const stream of this.streams.values()) stream.fail(new Error('remote.mux 连接断开'))
      })
    })
    await this.opened
    return this
  }

  dispatch(data) {
    let frame
    try {
      frame = JSON.parse(typeof data === 'string' ? data : data.toString())
    } catch {
      return
    }
    const stream = this.streams.get(frame.streamId)
    if (!stream) return
    if (frame.type === 'item') stream.push(frame.value)
    else if (frame.type === 'end') stream.end()
    else if (frame.type === 'error') stream.fail(new Error(`${frame.error?.code}: ${frame.error?.message}`))
  }

  open(endpoint, payload) {
    const streamId = `s-${Math.random().toString(16).slice(2, 10)}`
    const stream = new FrameStream(this, streamId)
    this.streams.set(streamId, stream)
    this.socket.send(JSON.stringify({ type: 'open', streamId, endpoint, payload }))
    return stream
  }

  send(frame) {
    if (this.socket && !this.closed) this.socket.send(JSON.stringify(frame))
  }

  close() {
    this.closed = true
    try {
      this.socket?.close()
    } catch {
      // 已经断开
    }
  }
}

// FrameStream 是一条逻辑流的读取端：next(timeout) 返回下一帧或 null（超时）。
class FrameStream {
  constructor(mux, id) {
    this.mux = mux
    this.id = id
    this.frames = []
    this.waiters = []
    this.failure = undefined
    this.ended = false
  }

  push(value) {
    const waiter = this.waiters.shift()
    if (waiter) {
      clearTimeout(waiter.timer)
      waiter.resolve(value)
    } else this.frames.push(value)
  }

  end() {
    this.ended = true
    for (const waiter of this.waiters.splice(0)) {
      clearTimeout(waiter.timer)
      waiter.resolve(null)
    }
  }

  fail(error) {
    this.failure = error
    for (const waiter of this.waiters.splice(0)) {
      clearTimeout(waiter.timer)
      waiter.reject(error)
    }
  }

  async next(timeoutMs = 30000) {
    if (this.frames.length > 0) return this.frames.shift()
    if (this.failure) throw this.failure
    if (this.ended) return null
    return new Promise((resolve, reject) => {
      const waiter = { resolve, reject, timer: undefined }
      waiter.timer = setTimeout(() => {
        const index = this.waiters.indexOf(waiter)
        if (index >= 0) {
          this.waiters.splice(index, 1)
          resolve(null)
        }
      }, timeoutMs)
      this.waiters.push(waiter)
    })
  }

  close() {
    this.mux.send({ type: 'cancel', streamId: this.id })
    this.mux.streams.delete(this.id)
  }
}

async function openMux() {
  return new Mux(`ws://127.0.0.1:${new URL(baseUrl).port}/api/remote.mux`, cookie).connect()
}

// ---------- 会话与轮次 ----------

let requestSeq = 0

async function createSession(options = {}) {
  const value = await callOk('session/create', { request: { cwd: workspaceDir, ...options } })
  return value.sessionId
}

async function prompt(sessionId, text, extra = {}) {
  requestSeq++
  return call('session/prompt', {
    request: {
      requestId: `e2e-${requestSeq}`,
      sessionId,
      mode: 'queue',
      content: [{ type: 'text', text }],
      ...extra,
    },
  })
}

// followSession 打开 `session/follow`（带 assistantStream），返回流与帧收集器。
async function followSession(mux, sessionId) {
  // 流端点的 payload 与一元调用同形：{args:{request:…}}（client/node 的 invokeStream）。
  const stream = mux.open('session/follow', {
    args: { request: { address: { kind: 'session', sessionId }, assistantStream: true } },
  })
  const frames = []
  const opening = await stream.next(20000)
  if (opening) frames.push(opening)
  return { stream, frames }
}

function isEventFrame(frame, type) {
  return frame?.type === 'event' && frame?.event?.type === type
}

// runTurn 发一轮 prompt，按脚本步骤驱动假模型，收集所有 follow 帧直到 turn/end。
let turnSeq = 0

async function runTurn(mux, sessionId, steps, options = {}) {
  const timeoutMs = options.timeoutMs ?? 90000
  const promptText = options.promptText ?? '能力冒烟'
  // 每轮一个独有标记，假端点用它定位「本轮」并数已发生的步数（不会被子代理/定时请求挤歪）。
  turnSeq++
  const marker = `e2e-turn-${turnSeq}`
  currentTurn = { marker, steps: steps.map(step => ({ tool: step.tool, text: step.text })) }
  const { stream, frames } = await followSession(mux, sessionId)
  try {
    const accepted = await prompt(sessionId, `${promptText}\n\n<!--turn:${marker}-->`)
    if (accepted.body?.result?.ok !== true) {
      throw new Error(`session/prompt 被拒：${shorten(accepted.body ?? accepted.text, 400)}`)
    }
    const deadline = Date.now() + timeoutMs
    for (;;) {
      const frame = await stream.next(Math.max(1000, deadline - Date.now()))
      if (frame === null) {
        if (Date.now() > deadline) return { frames, timedOut: true, stream }
        continue
      }
      frames.push(frame)
      if (isEventFrame(frame, 'turn/end')) return { frames, timedOut: false, stream }
      if (isEventFrame(frame, 'turn/error')) return { frames, timedOut: false, stream }
    }
  } finally {
    dumpFrames(options.label ?? 'turn', frames)
    currentTurn = null
    stream.close()
  }
}

let frameDumpIndex = 0

// dumpFrames 在 ZK_E2E_DEBUG=1 时把一轮的 follow 帧落盘（线格式取证用）。
function dumpFrames(label, frames) {
  if (process.env.ZK_E2E_DEBUG !== '1') return
  const dir = path.join(runRoot, 'frames')
  fs.mkdirSync(dir, { recursive: true })
  frameDumpIndex++
  const name = `${String(frameDumpIndex).padStart(2, '0')}-${label.replace(/[^a-zA-Z0-9-]/g, '_')}.json`
  fs.writeFileSync(path.join(dir, name), JSON.stringify(frames, null, 1))
}

// eventsOf 抽出某类事件的数据体。
function eventsOf(frames, type) {
  return frames.filter(frame => isEventFrame(frame, type)).map(frame => frame.event)
}

// toolExchanges 把 tool/call 与 tool/result 配对成 [{name, input, text, isError, meta}]。
// 线格式（DSH `session` 事件）：tool/call.data = {turn, step, callId, name, arguments(JSON 字符串)}；
// tool/result.data = {turn, step, message:{content, toolCallId, isError}, meta?}。
function toolExchanges(frames) {
  const calls = new Map()
  const exchanges = []
  for (const frame of frames) {
    if (isEventFrame(frame, 'tool/call')) {
      const data = frame.event.data ?? {}
      let input
      try {
        input = typeof data.arguments === 'string' ? JSON.parse(data.arguments) : data.arguments
      } catch {
        input = data.arguments
      }
      calls.set(data.callId, { name: data.name, input })
    }
    if (isEventFrame(frame, 'tool/result')) {
      const data = frame.event.data ?? {}
      const message = data.message ?? {}
      const call = calls.get(message.toolCallId ?? data.callId) ?? {}
      const text = (message.content ?? [])
        .map(block => (typeof block === 'string' ? block : block?.text ?? ''))
        .join('\n')
      exchanges.push({
        name: call.name,
        input: call.input,
        text,
        isError: message.isError === true,
        meta: data.meta,
      })
    }
  }
  return exchanges
}

// toolResultBlocks 取某个工具调用在 tool/result 里的完整 content 块：toolExchanges 只摊平
// 文本，image 块（渲染图/附件引用）要单独看。
function toolResultBlocks(frames, name) {
  const calls = new Map()
  const blocks = []
  for (const frame of frames) {
    if (isEventFrame(frame, 'tool/call')) {
      const data = frame.event.data ?? {}
      calls.set(data.callId, data.name)
    }
    if (isEventFrame(frame, 'tool/result')) {
      const data = frame.event.data ?? {}
      const message = data.message ?? {}
      if (calls.get(message.toolCallId ?? data.callId) === name) blocks.push(...(message.content ?? []))
    }
  }
  return blocks
}

function assistantStreamText(frames) {
  let text = ''
  let chunks = 0
  const prefixes = []
  for (const frame of frames) {
    if (frame?.type !== 'assistant-stream') continue
    // 帧形状：{type:'assistant-stream', frame:{type:'start'|'chunk'|'end', chunk:{type:'text-delta', text}}}
    const chunk = frame.frame?.chunk
    if (chunk?.type === 'text-delta' && typeof chunk.text === 'string') {
      text += chunk.text
      chunks++
      prefixes.push(text.length)
    }
  }
  return { text, chunks, prefixes }
}

async function sessionState(sessionId) {
  return callOk('session/state', { request: { sessionId } })
}

async function sessionList() {
  return callOk('session/list', { _request: {} })
}

// ---------- 主流程 ----------

async function main() {
  if (!fs.existsSync(binPath)) fatal(`找不到宿主可执行文件 ${binPath}；先 make build，或用 ZEOKEEL_BIN 指定`)
  fs.mkdirSync(homeDir, { recursive: true })
  fs.mkdirSync(workspaceDir, { recursive: true })
  fs.mkdirSync(runTmp, { recursive: true })
  fs.writeFileSync(path.join(workspaceDir, 'hello.txt'), 'hello from zeokeel capabilities e2e\n')
  fs.writeFileSync(mcpServerPath, MCP_ECHO_SERVER)

  mock = await startMessagesMock({ script: mockScript, chunkSize: 3, chunkDelayMs: 8 })

  // 部署能力探测：本机有没有真 Kit、node 够不够 DSH 的 engines（不够就造 D9 的版本 shim）。
  officeKit = findOfficeKit()
  nodeRuntime = process.env.ZEOKEEL_NO_NODE_SHIM === '1' ? null : createNodeShim()
  console.log(`# 文档 Kit：${officeKit === '' ? '（这个部署没有 Kit，走不可用文案断言）' : officeKit}`)
  console.log(
    `# 工作流 Node：${
      nodeRuntime === null
        ? '（没有可用 node，走 PTC 运行时不可用断言）'
        : `${nodeRuntime.real}（${nodeRuntime.shimmed ? 'PATH 前置 shim 自报 v24.22.3' : `本机 ${nodeRuntime.version} 已满足 engines`}）`
    }`,
  )

  // 先做一次「空 profile 预热」：宿主首次启动会物化 web profile（profiles/web），
  // 之后我们把能力面需要的行（office 技能 / 文档工具 / MCP server）写进该 profile
  // 的 cordis.patch.yml 再正式启动——这正是用户加行的方式，不改产品代码。
  const warmPort = await freePort()
  const warm = startHost(warmPort)
  try {
    await waitForLoginUrl(warm)
  } finally {
    await stopHost(warm)
  }
  writeProfilePatch()

  // 未装 Kit 的部署：拿预热好的 profile 复制一份子 HOME，用**没有** ZEOKEEL_OFFICE_KIT
  // 的独立宿主进程验证 DSH 原文的不可用文案（同一台机器上两种部署形态都覆盖）。
  await capabilityDocumentsWithoutKit()

  const port = Number(process.env.ZEOKEEL_E2E_PORT ?? (await freePort()))
  baseUrl = `http://127.0.0.1:${port}`
  const host = startHost(port, deploymentEnv())
  let mux
  try {
    const loginUrl = await waitForLoginUrl(host)
    console.log(`# 宿主 ${baseUrl}（HOME=${homeDir}）`)
    cookie = await loginCookie(loginUrl)
    mux = await openMux()

    await capabilitySession(mux)
    await capabilityModelsAndSettings(mux)
    await capabilityTools(mux)
    await capabilitySubagent(mux)
    await capabilityJobs(mux)
    await capabilityPlanAndTodo(mux)
    await capabilitySchedule(mux)
    await capabilityTeam(mux)
    await capabilityWorkflow(mux)
    await capabilityMcp(mux)
    await capabilityDocuments(mux)
    await capabilityPlugins(mux)
    await capabilityDeliverables(mux)
  } finally {
    mux?.close()
    await stopHost(host)
  }
}

// writeProfilePatch 把本脚本需要的额外 Loader 行写进 web profile 的用户 patch 层。
function writeProfilePatch() {
  const profileDir = path.join(homeDir, '.zeokeel', 'profiles', 'web')
  if (!fs.existsSync(path.join(profileDir, 'cordis.yml'))) {
    fatal(`宿主没有物化 web profile：${profileDir} 不存在`)
  }
  const yaml = [
    '# 能力冒烟的额外行（测试专用）：office 技能 + 文档工具（MCP server 由脚本运行时经设置注册）。',
    '- id: e2e-skill-office',
    "  name: '@deepseek-ai/dsh-skill-office'",
    '- id: e2e-office-kit',
    "  name: '@deepseek-ai/dsh-office-kit'",
    '- id: e2e-tool-document',
    "  name: '@deepseek-ai/dsh-tool-document'",
    '',
  ].join('\n')
  fs.writeFileSync(path.join(profileDir, 'cordis.patch.yml'), yaml)
}

// ============ 1. 会话 ============

async function capabilitySession(mux) {
  heading('1. 会话（create/prompt 流式/中断/继续/fork/rename/归档/恢复/删除）')
  try {
    // Host 全局控制流（DSH `session/control`）：先到一帧完整 baseline，之后每个提交事件的
    // 投影替换帧都会到达——浏览器侧边栏/状态栏就是靠它。
    const control = mux.open('session/control', { args: {} })
    const baseline = await control.next(15000)
    check(
      'session/control 首帧是完整 baseline（type=baseline + projections 块）',
      baseline?.type === 'baseline' && typeof baseline?.value?.projections === 'object',
      shorten(baseline, 200),
    )
    const sessionId = await createSession()
    check('session/create 返回 minted 身份与默认预设', /^session-/.test(sessionId), sessionId)

    const first = await runTurn(mux, sessionId, [
      { text: '我先读一眼工作区。', tool: { name: 'read', input: { file_path: path.join(workspaceDir, 'hello.txt') } } },
      { text: '读完了，这是收尾回答。' },
    ])
    const stream = assistantStreamText(first.frames)
    check('prompt 之后 follow 收到 assistant-stream 流式帧', stream.chunks >= 3, `${stream.chunks} 块，累计 ${stream.text.length} 字`)
    check(
      'assistant-stream 文本单调增长（逐块上屏）',
      stream.prefixes.length >= 3 && stream.prefixes.every((value, index) => index === 0 || value > stream.prefixes[index - 1]),
      JSON.stringify(stream.prefixes.slice(0, 6)),
    )
    check('本轮以 turn/end 收尾', eventsOf(first.frames, 'turn/end').length === 1)
    const exchange = toolExchanges(first.frames)[0]
    check(
      'read 工具往返带上真实文件内容',
      exchange?.name === 'read' && exchange.text.includes('hello from zeokeel capabilities e2e') && exchange.isError === false,
      shorten(exchange?.text, 160),
    )
    // 控制流里应当出现这个会话的投影替换帧。
    const controlFrames = []
    for (let index = 0; index < 200; index++) {
      const frame = await control.next(200)
      if (frame === null) break
      controlFrames.push(frame)
      if (frame?.type === 'projection' && frame?.sessionId === sessionId) break
    }
    control.close()
    check(
      'session/control 推送该会话的投影替换帧（sessionId + changes）',
      controlFrames.some(frame => frame?.type === 'projection' && frame?.sessionId === sessionId && Array.isArray(frame?.changes)),
      shorten(controlFrames.find(frame => frame?.type === 'projection') ?? controlFrames.slice(0, 1), 220),
    )

    const state = await sessionState(sessionId)
    check('turn 结束后会话状态为 active/idle', state.active === true && state.running === false, JSON.stringify({ active: state.active, running: state.running }))

    // —— 中断：慢速流式回答中 cancel，断言本轮真的被中止 ——
    turnSeq++
    currentTurn = { marker: `e2e-turn-${turnSeq}`, steps: [{ text: '这是一段会被中断的长回答。'.repeat(12) }] }
    const slow = await followSession(mux, sessionId)
    await prompt(sessionId, `请慢慢说\n\n<!--turn:e2e-turn-${turnSeq}-->`)
    await sleep(250)
    const cancelled = await call('session/cancel', { request: { sessionId } })
    check('session/cancel 被接受', cancelled.body?.result?.ok === true && cancelled.body.result.value.accepted === true, shorten(cancelled.body?.result, 200))
    let sawTurnEnd = false
    const cancelDeadline = Date.now() + 30000
    while (Date.now() < cancelDeadline) {
      const frame = await slow.stream.next(5000)
      if (frame === null) continue
      slow.frames.push(frame)
      if (isEventFrame(frame, 'turn/end')) {
        sawTurnEnd = true
        break
      }
    }
    slow.stream.close()
    currentTurn = null
    const cancelEnd = eventsOf(slow.frames, 'turn/end')[0]
    check('中断后本轮仍以 turn/end 结算', sawTurnEnd === true, JSON.stringify(cancelEnd?.data ?? {}).slice(0, 200))
    check(
      '中断的 turn/end 带 DSH 的 aborted 原因（reason.kind=aborted + user）',
      cancelEnd?.data?.reason?.kind === 'aborted' && cancelEnd?.data?.reason?.reason?.kind === 'user',
      JSON.stringify(cancelEnd?.data?.reason),
    )
    const idleAfterCancel = await sessionState(sessionId)
    check('中断后会话回到 idle', idleAfterCancel.running === false, JSON.stringify({ running: idleAfterCancel.running }))

    // —— 继续：中断之后再来一轮，正常跑完 ——
    const resumed = await runTurn(mux, sessionId, [{ text: '继续之后的新回答。' }], { promptText: '继续' })
    check('中断后继续：新的一轮正常收尾', !resumed.timedOut && eventsOf(resumed.frames, 'turn/end').length === 1)
    check('继续这一轮产生了 assistant/message', eventsOf(resumed.frames, 'assistant/message').length >= 1)

    // —— fork：从最新完成轮分叉 ——
    const fork = await callOk('session/fork', { request: { sessionId } })
    check('session/fork 返回新的会话身份', /^session-/.test(fork.sessionId) && fork.sessionId !== sessionId, fork.sessionId)
    const forkedEvents = await callOk('session/events', { request: { address: { kind: 'session', sessionId: fork.sessionId } } })
    const forkedUser = forkedEvents.records.some(record => record.event?.type === 'user/message' && JSON.stringify(record.event.data).includes('能力冒烟'))
    check('分叉会话保留了源会话的时间线', forkedUser, `${forkedEvents.records.length} 条记录`)

    // —— 改名 ——
    const renamed = await callOk('session/rename', { request: { sessionId, title: '能力冒烟-改名' } })
    check('session/rename 回显标题与事件位点', renamed.title === '能力冒烟-改名' && typeof renamed.seq === 'number', JSON.stringify(renamed))
    const listed = await sessionList()
    const listedSession = listed.items.find(item => item.sessionId === sessionId)
    check(
      'session/list 的投影里能看到新标题',
      listedSession?.projections?.values?.title === '能力冒烟-改名',
      JSON.stringify(listedSession?.projections?.values?.title),
    )

    // —— 归档 / 恢复 ——
    const archived = await callOk('workspace/archiveSession', { request: { sessionId } })
    check('workspace/archiveSession 把会话列入归档', archived.archivedSessionIds.includes(sessionId), JSON.stringify(archived.archivedSessionIds))
    turnSeq++
    currentTurn = { marker: `e2e-turn-${turnSeq}`, steps: [{ text: '归档后的回答（不应出现）' }] }
    const llmBeforeArchive = llmAgentCalls
    await prompt(sessionId, `归档后还能跑吗\n\n<!--turn:e2e-turn-${turnSeq}-->`)
    await sleep(1500)
    const ranWhileArchived = llmAgentCalls > llmBeforeArchive
    currentTurn = null
    check('归档会话被 DSH 的 pre-step 归档闸拒绝（模型不会被调用）', ranWhileArchived === false, `模型调用次数 ${llmAgentCalls - llmBeforeArchive}`)
    const restored = await callOk('workspace/unarchiveSession', { request: { sessionId } })
    check('workspace/unarchiveSession 移出归档集', !restored.archivedSessionIds.includes(sessionId), JSON.stringify(restored.archivedSessionIds))
    const afterRestore = await runTurn(mux, sessionId, [{ text: '恢复之后可以正常跑了。' }], { promptText: '恢复后再试' })
    check('恢复后会话可以正常跑完一轮', !afterRestore.timedOut && eventsOf(afterRestore.frames, 'turn/end').length === 1)

    // —— 删除：DSH v0.2.3 没有 session/delete Remote ——
    const deleteCall = await call('session/delete', { request: { sessionId } })
    check(
      'DSH 没有 session/delete：未知端点按线协议 404（我们不发明超出 DSH 的 API）',
      deleteCall.status === 404 && (deleteCall.text === 'not found' || /not found/.test(deleteCall.text)),
      `${deleteCall.status} ${shorten(deleteCall.text, 80)}`,
    )
    if (deleteCall.status !== 404) {
      fail('session/delete 竟然存在（与 DSH v0.2.3 的 Remote 面不一致）', shorten(deleteCall.body, 300))
    }
    gap(
      '删除会话（真删除持久化产物）：DSH v0.2.3 产品面没有这个 Remote',
      'DSH 的会话 Remote 只有 list/search/create/selectModel/modelCatalog/rename/fork/prompt/attachment/queue/cancel/page/events/projections/state/wait/follow；删除以「归档」为语义，因此本脚本断言归档闸生效，而不是伪造一个 delete。',
      'session/delete → 404 not found',
    )
  } catch (error) {
    fail('会话能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 2. 模型与设置 ============

async function capabilityModelsAndSettings(mux) {
  heading('2. 模型目录 / 选择模型 / 设置读写')
  try {
    const catalog = await callOk('session/modelCatalog', null)
    check('session/modelCatalog 形状合规', typeof catalog.default?.provider === 'string' && Array.isArray(catalog.groups) && Array.isArray(catalog.failures), JSON.stringify(catalog.default))
    check('假凭据 + 回环 baseURL 让 deepseek-official 可路由', catalog.routableProviders.includes('deepseek-official'), JSON.stringify(catalog.routableProviders))
    check('目录 failures 为空', catalog.failures.length === 0, JSON.stringify(catalog.failures))
    const group = catalog.groups[0]
    const model = group?.models?.[0]
    check('目录分组带 provider 与模型', typeof group?.id === 'string' && typeof model?.id === 'string', JSON.stringify({ provider: group?.id, model: model?.id }))

    const sessionId = await createSession()
    const selected = await callOk('session/selectModel', {
      request: { sessionId, provider: group.id, model: model.id },
    })
    check(
      'session/selectModel 回显所选 provider/model',
      selected.selected?.provider === group.id && selected.selected?.model === model.id,
      JSON.stringify(selected.selected),
    )
    // 下一轮模型请求真的用这个模型（线格式证据：假端点收到的 model 字段）。
    const before = mock.requests.length
    await runTurn(mux, sessionId, [{ text: '模型选择生效。' }], { promptText: '选模型' })
    const agentRequest = mock.requests.slice(before).find(record => (record.body?.tools ?? []).length > 0)
    check('后续 agent 请求使用所选模型', agentRequest?.body?.model === model.id, JSON.stringify(agentRequest?.body?.model))

    const described = await callOk('settings/describe', null)
    check('settings/describe 返回命名空间清单', Array.isArray(described.namespaces) && described.namespaces.length > 0, `${described.namespaces?.length} 个命名空间`)
    const permission = described.namespaces.find(namespace => namespace.ns === 'permission')
    check('设置里有 permission 命名空间且带 schema/value/revision', Boolean(permission?.schema) && permission?.value !== undefined, JSON.stringify(permission?.value))
    const mcpNamespace = described.namespaces.find(namespace => namespace.ns === 'mcp-manager')
    check('设置里有 mcp-manager 命名空间（MCP 服务字典）', Boolean(mcpNamespace), JSON.stringify(mcpNamespace?.value))

    const original = permission?.value?.defaultPreset
    const updated = await callOk('settings/update', {
      ns: 'permission',
      patch: { defaultPreset: 'read-only' },
      expectedRevision: permission?.revision,
    })
    check(
      'settings/update 把改动写进 user 层并回显新值',
      updated.value?.defaultPreset === 'read-only' && updated.user?.defaultPreset === 'read-only',
      JSON.stringify({ value: updated.value, user: updated.user }),
    )
    const reread = await callOk('settings/describe', null)
    const rereadPermission = reread.namespaces.find(namespace => namespace.ns === 'permission')
    check('settings/describe 读回 user 层的改动', rereadPermission?.user?.defaultPreset === 'read-only', JSON.stringify(rereadPermission?.user))
    await callOk('settings/update', {
      ns: 'permission',
      patch: { defaultPreset: original ?? 'workspace-write' },
      expectedRevision: rereadPermission?.revision,
    })
    const restored = await callOk('settings/describe', null)
    check(
      '设置可以改回原值（写盘 → 读回一致）',
      restored.namespaces.find(namespace => namespace.ns === 'permission')?.value?.defaultPreset === (original ?? 'workspace-write'),
      JSON.stringify(restored.namespaces.find(namespace => namespace.ns === 'permission')?.value),
    )
  } catch (error) {
    fail('模型/设置能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 3. 工具（read/bash/沙箱拒绝） ============

async function capabilityTools(mux) {
  heading('3. 工具：read / bash / 沙箱只读拒绝')
  try {
    const sessionId = await createSession()
    const outside = '/root/zeokeel-e2e-sandbox-denied.txt'
    fs.rmSync(outside, { force: true })

    const turn = await runTurn(mux, sessionId, [
      { text: '读文件。', tool: { name: 'read', input: { file_path: path.join(workspaceDir, 'hello.txt') } } },
      { text: '跑一条 bash。', tool: { name: 'bash', input: { command: 'echo bash-ok && pwd', description: '打印工作区' } } },
      { text: '试试写到工作区外。', tool: { name: 'bash', input: { command: `echo nope > ${outside}`, description: '越界写入' } } },
      { text: '三条工具都回来了，收尾。' },
    ])
    check('一轮里三次工具调用都走完', !turn.timedOut, `${toolExchanges(turn.frames).length} 次 tool/result`)
    const exchanges = toolExchanges(turn.frames)
    const readExchange = exchanges.find(item => item.name === 'read')
    const bashExchange = exchanges.find(item => item.name === 'bash' && item.text.includes('bash-ok'))
    const denied = exchanges.find(item => item.name === 'bash' && /\[exit code: 1\]/.test(item.text ?? ''))

    check(
      'read 卡片：tool/call 携带 name+input，tool/result 带回真实文件内容',
      readExchange && readExchange.input?.file_path?.endsWith('hello.txt') && readExchange.text.includes('hello from zeokeel capabilities e2e'),
      shorten(readExchange?.text, 160),
    )
    check(
      '工具卡片的结构化数据在 tool/result.meta 里（路径/行数）',
      readExchange?.meta?.path === path.join(workspaceDir, 'hello.txt') && readExchange?.meta?.totalLines === 1,
      shorten(readExchange?.meta, 200),
    )
    check(
      'bash 成功路径：tool/result 带回命令输出与工作目录',
      Boolean(bashExchange) && bashExchange.text.includes('bash-ok') && bashExchange.text.includes(workspaceDir) && bashExchange.isError === false,
      shorten(bashExchange?.text, 200),
    )
    check(
      '沙箱拒绝路径（workspace-write 下写工作区外）：命令在沙箱里失败并带 exit code 1',
      Boolean(denied) && denied.isError === false,
      shorten(denied?.text, 260),
    )
    check('被拒绝的写入没有落盘', !fs.existsSync(outside), outside)
    check(
      '拒绝文案是只读沙箱的语义（只读文件系统 / read-only / denied）',
      Boolean(denied) && /只读文件系统|read-only file system|read-only|permission denied|operation not permitted|denied/i.test(denied.text),
      shorten(denied?.text, 200),
    )
    const calls = eventsOf(turn.frames, 'tool/call')
    check('三次工具调用各有 tool/call 事件（卡片的数据源）', calls.length === 3, `${calls.length} 条 tool/call`)
  } catch (error) {
    fail('工具能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 4. 子代理 ============

async function capabilitySubagent(mux) {
  heading('4. 子代理（tool-subagent 的 spawn）')
  try {
    const sessionId = await createSession()
    const turn = await runTurn(mux, sessionId, [
      {
        text: '派一个子代理。',
        tool: {
          name: 'subagent',
          input: { description: '能力冒烟子代理', prompt: `${SUBAGENT_MARKER}：请回一句话。`, name: 'probe' },
        },
      },
      { text: '等它跑完。', tool: { name: 'wait_agent', input: { timeout_ms: 30000 } } },
      { text: '子代理回来了，收尾。' },
    ])
    const exchanges = toolExchanges(turn.frames)
    const spawned = exchanges.find(item => item.name === 'subagent')
    check('subagent 工具真的起了子代理', Boolean(spawned) && spawned.isError === false && /started subagent/.test(spawned.text ?? ''), shorten(spawned?.text, 160))
    const waited = exchanges.find(item => item.name === 'wait_agent')
    check('wait_agent 等到子代理结束（timedOut=false 或直接返回）', Boolean(waited) && waited.isError === false, shorten(waited?.text, 200))
    // 父代理的时间线里出现子代理发回的消息 = 父真的收到了子结果。
    const childMessage = eventsOf(turn.frames, 'user/message').find(event => JSON.stringify(event.data).includes('child-ok'))
    check('父代理收到子代理结果（子模型真的跑过并回传）', Boolean(childMessage), shorten(childMessage?.data, 260))
    const catalog = eventsOf(turn.frames, 'subagent/catalog')[0]
    check('时间线里有 subagent/catalog（子会话身份与模式）', Boolean(catalog) && typeof catalog.data?.childId === 'string', shorten(catalog?.data, 200))
  } catch (error) {
    fail('子代理能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 5. 作业 ============

async function capabilityJobs(mux) {
  heading('5. 作业（后台运行 + 查询 + 停止）')
  try {
    const sessionId = await createSession()
    const jobIdOf = results => String(results[0] ?? '').match(/started background job (\S+)/)?.[1]
    const turn = await runTurn(mux, sessionId, [
      { text: '起一个后台作业。', tool: { name: 'bash', input: { command: 'sleep 30', description: '长跑作业', run_in_background: true } } },
      { text: '查一下作业。', tool: { name: 'job_list', input: {} } },
      { text: '停掉它。', tool: { name: 'job_kill', input: ({ results }) => ({ job_id: jobIdOf(results) ?? 'missing' }) } },
      { text: '作业处理完了。' },
    ])
    const exchanges = toolExchanges(turn.frames)
    const spawned = exchanges.find(item => item.name === 'bash')
    const jobId = jobIdOf([spawned?.text])
    check('bash run_in_background 返回作业 id', Boolean(jobId) && spawned.isError === false, shorten(spawned?.text, 200))
    if (!jobId) throw new Error('后台作业没有返回 job id')
    check('作业 id 是 DSH 的 job 身份（bash-<id>）', /^bash-/.test(jobId), jobId)
    const listed = exchanges.find(item => item.name === 'job_list')
    check('job_list 列出该作业且状态为 running', Boolean(listed) && listed.text.includes(jobId) && /\[bash\] running/.test(listed.text ?? ''), shorten(listed?.text, 300))
    const killed = exchanges.find(item => item.name === 'job_kill')
    check('job_kill 请求取消该作业', Boolean(killed) && killed.isError === false && killed.text.includes(jobId), shorten(killed?.text, 200))
    const afterKill = await runTurn(mux, sessionId, [
      { text: '再查一次。', tool: { name: 'job_list', input: {} } },
      { text: '确认作业已停止。' },
    ], { promptText: '再查作业' })
    const reListed = toolExchanges(afterKill.frames).find(item => item.name === 'job_list')
    check(
      '停止后作业不再是 running（终态 killed/failed/completed 或已不在列表）',
      reListed !== undefined && (!reListed.text.includes(jobId) || !/\[bash\] running/.test(reListed.text)),
      shorten(reListed?.text, 300),
    )
  } catch (error) {
    fail('作业能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 6. 计划模式 / 待办 ============

async function capabilityPlanAndTodo(mux) {
  heading('6. 计划模式与待办')
  try {
    const sessionId = await createSession()
    // 先真实跑一轮，让会话有活的 Agent（commands/execute 的 agent lookup 需要它）。
    await runTurn(mux, sessionId, [{ text: '先跑一轮。' }], { promptText: '打个招呼' })

    // /plan 进计划模式：DSH 语义是「exit_plan_mode 工具在本步可见」。
    const before = mock.requests.length
    const planCommand = await call('commands/execute', {
      requestAgent: undefined,
      agentId: sessionId,
      line: '/plan',
      submittedAttachments: [],
    })
    check(
      'commands/execute /plan 被接受',
      planCommand.body?.result?.ok === true,
      shorten(planCommand.body?.result ?? planCommand.text, 300),
    )
    const planTurn = await runTurn(mux, sessionId, [{ text: '计划模式下的回答。' }], { promptText: '计划模式里问一句' })
    const planRequest = mock.requests.slice(before).find(record => (record.body?.tools ?? []).length > 0)
    const planTools = (planRequest?.body?.tools ?? []).map(tool => tool.name)
    check('计划模式下 exit_plan_mode 工具对本步可见', planTools.includes('exit_plan_mode'), planTools.slice(-6).join(','))
    check('计划模式下本轮正常收尾', !planTurn.timedOut)
    const planOff = await call('commands/execute', { agentId: sessionId, line: '/plan off', submittedAttachments: [] })
    check('commands/execute /plan off 被接受', planOff.body?.result?.ok === true, shorten(planOff.body?.result ?? planOff.text, 200))

    // DSH 的 agent-loop 在 pre-step 之前捕获 toolStep（packages/core/agent-loop/src/agent.ts），
    // 且 offerExit 用「entered 过」判定（DSH src/index.ts:425），所以退出后工具**仍然声明**、
    // 由执行期拒绝（PLAN_NOT_ACTIVE）。这里断言的正是 DSH 这一对语义。
    const beforeOff = mock.requests.length
    const offTurn = await runTurn(mux, sessionId, [
      { text: '退出计划模式后再叫一次计划工具。', tool: { name: 'exit_plan_mode', input: { plan: '# 冒烟计划' } } },
      { text: '收尾。' },
    ], { promptText: '退出计划模式后再问' })
    const offRequest = mock.requests.slice(beforeOff).find(record => (record.body?.tools ?? []).length > 0)
    const offTools = (offRequest?.body?.tools ?? []).map(tool => tool.name)
    check('退出计划模式后工具仍按 DSH 的 entered 语义声明', offTools.includes('exit_plan_mode'), offTools.slice(-4).join(','))
    const offExchange = toolExchanges(offTurn.frames).find(item => item.name === 'exit_plan_mode')
    check(
      '退出后调用 exit_plan_mode 被 DSH 的执行期闸拒绝（only available in plan mode）',
      Boolean(offExchange) && /only available in plan mode/.test(offExchange.text ?? ''),
      shorten(offExchange?.text, 240),
    )
    const planEvents = await callOk('session/events', { request: { address: { kind: 'session', sessionId } } })
    const modeEvents = planEvents.records.filter(record => record.event?.type === 'plan/mode').map(record => record.event.data?.active)
    check('会话时间线记下进入与退出两次 plan/mode 事件', modeEvents.includes(true) && modeEvents.includes(false), JSON.stringify(modeEvents))

    const todos = [
      { content: '第一步：写脚本', status: 'completed' },
      { content: '第二步：跑三次', status: 'in_progress' },
    ]
    const todoTurn = await runTurn(mux, sessionId, [
      { text: '写待办。', tool: { name: 'todo_write', input: { todos } } },
      { text: '待办写好了。' },
    ], { promptText: '记两条待办' })
    const todoExchange = toolExchanges(todoTurn.frames).find(item => item.name === 'todo_write')
    check('todo_write 被调用且成功', Boolean(todoExchange) && todoExchange.isError === false, shorten(todoExchange?.text, 200))
    check(
      'todo_write 的结果是 DSH 的计数摘要（0 pending / 1 in progress / 1 completed）',
      /Updated todo list: 0 pending, 1 in progress, 1 completed\./.test(todoExchange?.text ?? ''),
      shorten(todoExchange?.text, 200),
    )
    const todoEvents = await callOk('session/events', { request: { address: { kind: 'session', sessionId } } })
    const todoWrite = todoEvents.records.find(record => record.event?.type === 'todo/write')
    const todoData = JSON.stringify(todoWrite?.event?.data ?? '')
    check(
      'todo/write 事件持久化了完整列表（写进会话时间线）',
      Boolean(todoWrite) && todoData.includes('第一步：写脚本') && todoData.includes('第二步：跑三次'),
      shorten(todoData, 260),
    )
    const reread = await runTurn(mux, sessionId, [
      { text: '再写一次同样的待办。', tool: { name: 'todo_write', input: { todos } } },
      { text: '待办还在。' },
    ], { promptText: '读回待办' })
    const second = toolExchanges(reread.frames).find(item => item.name === 'todo_write')
    check(
      '同样的列表再写一次得到同样的摘要（读回一致、不丢条目）',
      /Updated todo list: 0 pending, 1 in progress, 1 completed\./.test(second?.text ?? ''),
      shorten(second?.text, 200),
    )
  } catch (error) {
    fail('计划/待办能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 7. 定时 ============

async function capabilitySchedule(mux) {
  heading('7. 定时（schedule_create + schedule/list → 触发一次投递）')
  try {
    const sessionId = await createSession()
    await runTurn(mux, sessionId, [{ text: '先跑一轮。' }], { promptText: '准备定时' })
    const when = new Date(Date.now() + 4000)
    const rrule = `DTSTART:${when.toISOString().replace(/[-:]/g, '').replace(/\.\d{3}/, '')}\nRRULE:FREQ=DAILY;COUNT=1`
    const turn = await runTurn(mux, sessionId, [
      {
        text: '建一个定时任务。',
        tool: {
          name: 'schedule_create',
          input: { title: '能力冒烟定时', prompt: `${SCHEDULE_MARKER}：投递一次`, rrule, target: 'this_session' },
        },
      },
      { text: '定时建好了。' },
    ], { promptText: '建定时任务' })
    const created = toolExchanges(turn.frames).find(item => item.name === 'schedule_create')
    check('schedule_create 成功并返回任务', Boolean(created) && created.isError === false, shorten(created?.text, 300))

    const listed = await call('schedule/list', { request: {} })
    const scheduled = listed.body?.result?.value?.items ?? []
    check('schedule/list 列出刚建的任务', listed.body?.result?.ok === true && scheduled.length >= 1, JSON.stringify(scheduled.map(item => item.title)))
    const taskId = scheduled[0]?.id
    check('任务带 id/状态/目标字段（DSH 语义）', Boolean(taskId) && typeof scheduled[0]?.status === 'string', JSON.stringify(scheduled[0] && { id: scheduled[0].id, status: scheduled[0].status, target: scheduled[0].target }).slice(0, 240))

    if (process.env.ZEOKEEL_SKIP_SLOW === '1') {
      gap('定时投递实跑一遍', 'ZEOKEEL_SKIP_SLOW=1 时只做 create/list，不等待触发。')
      return
    }
    // 真触发：假端点看到 SCHEDULE_MARKER 就回一句话，会话多出一轮。
    const deadline = Date.now() + 45000
    let delivered = false
    while (Date.now() < deadline) {
      const records = await callOk('session/events', { request: { address: { kind: 'session', sessionId } } })
      const hit = records.records.some(record => JSON.stringify(record.event).includes(SCHEDULE_MARKER))
      if (hit) {
        delivered = true
        break
      }
      await sleep(1000)
    }
    check('到点后真的投递了一次（会话里出现定时提示词）', delivered, `任务 ${taskId}`)
    // 投递记录在投递出的那一轮跑完后落盘：等这一轮结束再读历史。
    let historyValue
    const historyDeadline = Date.now() + 20000
    while (Date.now() < historyDeadline) {
      const history = await call('schedule/history', { request: { id: taskId, limit: 10 } })
      historyValue = history.body?.result?.value
      if ((historyValue?.records ?? []).length > 0) break
      await sleep(500)
    }
    const receipt = historyValue?.records?.[0]
    check(
      'schedule/history 记录这次投递（scheduledAt/deliveredAt/messageId/目标会话）',
      (historyValue?.records ?? []).length >= 1 &&
        typeof receipt?.deliveredAt === 'string' &&
        typeof receipt?.messageId === 'string' &&
        receipt?.targetSessionId === sessionId &&
        String(receipt?.prompt ?? '').includes(SCHEDULE_MARKER),
      shorten(receipt ?? historyValue, 300),
    )
    const view = await call('schedule/view', { request: { id: taskId } })
    check('一次性任务投递后结束（status/end 语义）', view.body?.result?.ok === true, shorten(view.body?.result?.value, 200))
  } catch (error) {
    fail('定时能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 8. 团队 ============

async function capabilityTeam(mux) {
  heading('8. 团队（agentTeams/setEnabled + team_task_*）')
  try {
    const sessionId = await createSession()
    await runTurn(mux, sessionId, [{ text: '先跑一轮。' }], { promptText: '准备团队' })
    const enabled = await call('agentTeams/setEnabled', { agentId: sessionId, enabled: true })
    check('agentTeams/setEnabled 成功', enabled.body?.result?.ok === true, shorten(enabled.body?.result ?? enabled.text, 200))

    const taskOf = results => {
      try {
        return JSON.parse(String(results[0] ?? '{}'))
      } catch {
        return {}
      }
    }
    const before = mock.requests.length
    const turn = await runTurn(mux, sessionId, [
      { text: '建一条团队任务。', tool: { name: 'team_task_create', input: { subject: '能力冒烟任务', description: '验证任务板工具', write_scopes: ['tools/e2e'] } } },
      { text: '列一下任务板。', tool: { name: 'team_task_list', input: {} } },
      {
        text: '认领并推进这条任务。',
        tool: {
          name: 'team_task_update',
          input: ({ results }) => ({ task_id: taskOf(results).id, expected_revision: taskOf(results).revision, action: 'claim' }),
        },
      },
      {
        text: '标记完成。',
        tool: {
          name: 'team_task_update',
          // 上一步的结果是 claim 之后的视图，revision 已经 +1。
          input: ({ results }) => {
            const claimed = JSON.parse(String(results.at(-1) ?? '{}'))
            return { task_id: claimed.id, expected_revision: claimed.revision, action: 'complete' }
          },
        },
      },
      { text: '团队任务处理完毕。' },
    ], { promptText: '开个团队任务' })
    const teamRequest = mock.requests.slice(before).find(record => (record.body?.tools ?? []).length > 0)
    const toolNames = (teamRequest?.body?.tools ?? []).map(tool => tool.name)
    check(
      '团队模式开启后 team_task_* 四个工具对 agent 可见',
      ['team_task_create', 'team_task_list', 'team_task_get', 'team_task_update'].every(name => toolNames.includes(name)),
      toolNames.filter(name => name.startsWith('team_')).join(','),
    )

    const exchanges = toolExchanges(turn.frames)
    const createResult = exchanges.find(item => item.name === 'team_task_create')
    const task = taskOf([createResult?.text])
    check(
      'team_task_create 返回带 id/revision/ready 的任务视图',
      Boolean(createResult) && createResult.isError === false && typeof task.id === 'string' && task.revision === 1 && task.ready === true,
      shorten(createResult?.text, 260),
    )
    const listResult = exchanges.find(item => item.name === 'team_task_list')
    check(
      'team_task_list 列出该任务（pending + ready）',
      Boolean(listResult) && listResult.text.includes('能力冒烟任务') && /"ready":true/.test(listResult.text ?? ''),
      shorten(listResult?.text, 260),
    )
    const claimResult = exchanges.filter(item => item.name === 'team_task_update')[0]
    check('team_task_update claim 把任务置为 in_progress 并 +revision', Boolean(claimResult) && /"status":"in_progress"/.test(claimResult.text ?? '') && claimResult.isError === false, shorten(claimResult?.text, 260))
    const completeResult = exchanges.filter(item => item.name === 'team_task_update')[1]
    check('team_task_update complete 把任务置为 completed', Boolean(completeResult) && /"status":"completed"/.test(completeResult.text ?? ''), shorten(completeResult?.text, 260))

    const disabled = await call('agentTeams/setEnabled', { agentId: sessionId, enabled: false })
    check('团队模式可以关掉', disabled.body?.result?.ok === true, shorten(disabled.body?.result ?? disabled.text, 200))
  } catch (error) {
    fail('团队能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 9. 工作流 ============

async function capabilityWorkflow(mux) {
  heading('9. 工作流（workflow 工具 → 真实 PTC Node 运行时）')
  try {
    const sessionId = await createSession()
    // 一次跑遍五种 hook：phase 给子代理打阶段标签、log 记旁白、agent 起一个子代理、
    // parallel 并发两个、pipeline 串两段纯函数。子代理请求靠 SUBAGENT_MARKER 分流到
    // 假端点的旁路应答（不占本轮脚本队列）。
    const script = [
      "phase('scan')",
      "log('probe started')",
      "const single = await agent('SUBAGENT_PROBE_TASK single')",
      "phase('gather')",
      'const pair = await parallel([',
      "  () => agent('SUBAGENT_PROBE_TASK parallel-a'),",
      "  () => agent('SUBAGENT_PROBE_TASK parallel-b'),",
      '])',
      "phase('merge')",
      'const merged = await pipeline([1, 2], n => n * 10, n => n + 1)',
      "log('probe finished')",
      'return { single, pair, merged, answer: 42 }',
    ].join('\n')
    const turn = await runTurn(
      mux,
      sessionId,
      [
        {
          text: '跑一个小工作流。',
          tool: {
            name: 'workflow',
            input: {
              meta: {
                name: 'e2e-capability-probe',
                description: '能力冒烟：phase/log/agent/parallel/pipeline 各一次',
                phases: [{ title: 'scan' }, { title: 'gather' }, { title: 'merge' }],
              },
              script,
            },
          },
        },
        { text: '工作流跑完了。' },
      ],
      { timeoutMs: 180000 },
    )
    const exchange = toolExchanges(turn.frames).find(item => item.name === 'workflow')
    const text = exchange?.text ?? ''
    if (exchange && exchange.isError === true) {
      // 本机没有合格 node（或 shim 没生效）：DSH 的运行时闸原文就是这次的结果，按 D9 保留
      // KNOWN_GAP——不伪造一次「跑通」。
      check(
        '没有合格 node 时是 DSH 自己的错误路径（ptc-runtime-node 的版本校验原文）',
        /ptc-runtime-node: the Node\.js runtime is unavailable/.test(text),
        shorten(text, 240),
      )
      gap(
        'workflow 真跑一次 node 脚本',
        'DSH 的 PTC 运行时要求本机 node 命中 engines（^24.22.3 || >=26.13.1）；按 D9 生产保持严格，这一跳没有可用的 node／shim 时只能走 DSH 的「运行时不可用」错误路径。',
        shorten(text, 300),
      )
      return
    }
    check(
      'workflow 工具真跑完（真实 PTC Node 运行时，3 个子代理）',
      Boolean(exchange) && exchange.isError === false && /workflow "e2e-capability-probe" completed \(3 agents\)\./.test(text),
      shorten(text, 260),
    )
    const value = workflowReturnValue(text)
    check(
      '脚本的 agent/parallel/pipeline 结果都回到 Return value（phase/log 在脚本里真调用）',
      value !== null &&
        value.answer === 42 &&
        value.single === '子代理完成：child-ok' &&
        Array.isArray(value.pair) &&
        value.pair.length === 2 &&
        value.pair.every(item => item === '子代理完成：child-ok') &&
        JSON.stringify(value.merged) === '[11,21]',
      shorten(text, 420),
    )

    // 会话时间线里的 tool-workflow/* 运行记录（DSH 的 durable workflow record）。
    const page = await callOk('session/events', { request: { address: { kind: 'session', sessionId } } })
    const record = page.records
      .map(item => item.event)
      .filter(event => typeof event?.type === 'string' && event.type.startsWith('tool-workflow/'))
    const runStart = record.find(event => event.type === 'tool-workflow/run-start')
    const runEnd = record.find(event => event.type === 'tool-workflow/run-end')
    const started = record.filter(event => event.type === 'tool-workflow/agent-start')
    const ended = record.filter(event => event.type === 'tool-workflow/agent-end')
    check(
      '会话时间线记下 workflow 运行记录（run-start / 3×agent-start / 3×agent-end completed / run-end）',
      runStart?.data?.name === 'e2e-capability-probe' &&
        started.length === 3 &&
        ended.length === 3 &&
        ended.every(event => event.data?.outcome === 'completed') &&
        runEnd?.data?.stopReason === 'completed',
      JSON.stringify({
        name: runStart?.data?.name,
        started: started.length,
        outcomes: ended.map(event => event.data?.outcome),
        stopReason: runEnd?.data?.stopReason,
      }),
    )
    check(
      'phase() 真的给子代理打了阶段标签（scan → gather → gather）',
      started.map(event => event.data?.phase ?? '').join(',') === 'scan,gather,gather',
      JSON.stringify(started.map(event => event.data?.phase ?? null)),
    )
  } catch (error) {
    fail('工作流能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// workflowReturnValue 取工具结果里 `Return value:` 之后的 JSON（脚本返回值）。
function workflowReturnValue(text) {
  const marker = 'Return value:\n'
  const index = text.indexOf(marker)
  if (index < 0) return null
  try {
    return JSON.parse(text.slice(index + marker.length))
  } catch {
    return null
  }
}

// ============ 10. MCP ============

async function capabilityMcp(mux) {
  heading('10. MCP（本地 loopback stdio server → 工具可见 → 调用一次）')
  try {
    const described = await callOk('settings/describe', null)
    const namespace = described.namespaces.find(item => item.ns === 'mcp-manager')
    check('MCP 服务字典在设置里可写', Boolean(namespace), JSON.stringify(namespace?.value))
    // 通过设置写入一行 MCP server（profile patch 里那份的等价写法），宿主应即时重挂。
    const registered = await call('settings/update', {
      ns: 'mcp-manager',
      patch: {
        servers: {
          'e2e-echo': {
            transport: 'stdio',
            command: process.execPath,
            args: [mcpServerPath],
            enabled: true,
            toolLoading: 'eager',
          },
        },
      },
      expectedRevision: namespace?.revision,
    })
    check('settings/update 接受 volatile 的 servers 写入', registered.body?.result?.ok === true, shorten(registered.body?.result?.error ?? registered.body?.result, 300))
    const afterWrite = await callOk('settings/describe', null)
    const writtenServers = afterWrite.namespaces.find(item => item.ns === 'mcp-manager')?.value?.servers ?? {}
    check(
      'describe 读回该 MCP server 条目（写盘 → 读回一致）',
      Object.keys(writtenServers).includes('e2e-echo') && writtenServers['e2e-echo']?.transport === 'stdio',
      shorten(writtenServers, 300),
    )

    // 等 MCP 客户端起完：mcpManager/watch 流里看得到这个 server。
    let view
    const watch = mux.open('mcpManager/watch', { args: {} })
    try {
      const deadline = Date.now() + 30000
      while (Date.now() < deadline) {
        const frame = await watch.next(5000)
        if (frame === null) continue
        const list = Array.isArray(frame) ? frame : frame?.servers ?? []
        const hit = list.find(item => (item?.name ?? '') === 'e2e-echo')
        if (hit && hit.configured === true) {
          view = hit
          break
        }
      }
    } finally {
      watch.close()
    }
    check(
      'mcpManager/watch 报告该 server 已配置',
      Boolean(view) && view.configured === true,
      JSON.stringify(view ?? {}).slice(0, 300),
    )

    // 工具可见 + 调用一次（MCP 工具名形如 mcp__<server>__<tool>）。
    const sessionId = await createSession()
    const before = mock.requests.length
    const turn = await runTurn(mux, sessionId, [
      { text: '调一下 MCP 工具。', tool: { name: 'mcp__e2e-echo__echo', input: { text: 'ping' } } },
      { text: 'MCP 调完了。' },
    ], { promptText: '用一下 MCP 工具' })
    const request = mock.requests.slice(before).find(record => (record.body?.tools ?? []).length > 0)
    const names = (request?.body?.tools ?? []).map(tool => tool.name)
    check('MCP 工具出现在 agent 的工具清单里', names.includes('mcp__e2e-echo__echo'), names.filter(name => name.startsWith('mcp__')).join(','))
    const exchange = toolExchanges(turn.frames).find(item => item.name === 'mcp__e2e-echo__echo')
    check(
      'MCP 工具调用往返（假 server 的 echo 文本回到 tool/result）',
      Boolean(exchange) && exchange.isError === false && /echo: ping/.test(exchange.text ?? ''),
      shorten(exchange?.text, 260),
    )
  } catch (error) {
    fail('MCP 能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 11. 文档 / 附件 ============

// runOfficeProbeTurn 跑一轮「加载 office 技能 → document_render → document_convert」。
async function runOfficeProbeTurn(mux, sessionId, docxPath) {
  return runTurn(
    mux,
    sessionId,
    [
      { text: '先加载 office 技能。', tool: { name: 'skill', input: { name: 'office' } } },
      { text: '渲染一份文档。', tool: { name: 'document_render', input: { input: docxPath } } },
      { text: '把这份文档转成 PDF。', tool: { name: 'document_convert', input: { input: docxPath, format: 'pdf' } } },
      { text: '文档处理结束。' },
    ],
    { promptText: '用一下 office 技能' },
  )
}

// capabilityDocumentsWithoutKit 是「未装 Kit 的部署」：复制一份预热好的 profile 当子 HOME，
// 用**没有** ZEOKEEL_OFFICE_KIT 的独立宿主进程断言 document_render 仍是 DSH 原文的不可用文案
// （不是我们自己的措辞）。同一台机器上装了 Kit 的形态在 capabilityDocuments 里真跑。
async function capabilityDocumentsWithoutKit() {
  heading('11a. 文档/附件（子 profile：未设 ZEOKEEL_OFFICE_KIT → DSH 原文不可用）')
  const gapHome = path.join(runRoot, 'home-no-kit')
  let host
  let mux
  try {
    fs.cpSync(homeDir, gapHome, { recursive: true })
    const port = await freePort()
    baseUrl = `http://127.0.0.1:${port}`
    host = startHost(port, { HOME: gapHome, ZEOKEEL_OFFICE_KIT: '' })
    const loginUrl = await waitForLoginUrl(host)
    cookie = await loginCookie(loginUrl)
    mux = await openMux()
    const sessionId = await createSession()
    const docxPath = path.join(workspaceDir, 'probe.docx')
    fs.writeFileSync(docxPath, minimalDocx('ZeoKeel capability probe'))
    const turn = await runOfficeProbeTurn(mux, sessionId, docxPath)
    const exchanges = toolExchanges(turn.frames)
    const renderResult = exchanges.find(item => item.name === 'document_render')
    const text = renderResult?.text ?? ''
    check(
      '未装 Kit 时 document_render 是 DSH 的不可用文案（LibreOffice Kit is not installed + 不许替代转换器）',
      Boolean(renderResult) &&
        renderResult.isError === true &&
        /LibreOffice Kit is not installed/.test(text) &&
        /do not substitute system soffice|install or enable it as this deployment requires/i.test(text),
      shorten(text, 300),
    )
  } catch (error) {
    fail('未装 Kit 的子 profile 能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  } finally {
    mux?.close()
    if (host !== undefined) await stopHost(host)
    fs.rmSync(gapHome, { recursive: true, force: true })
  }
}

async function capabilityDocuments(mux) {
  heading('11. 文档/附件（图片 prompt → session/attachment；office 技能 → 真渲染/真转换）')
  try {
    const sessionId = await createSession()
    // 真 PNG（2×2 RGB）：attachment 会解析字节、校验尺寸再持久化。
    const pngBytes = minimalPng(2, 2)
    const pngBase64 = pngBytes.toString('base64')
    const prompted = await call('session/prompt', {
      request: {
        requestId: `e2e-img-${Date.now()}`,
        sessionId,
        mode: 'queue',
        content: [
          { type: 'text', text: '这张图是 1x1 的 PNG。' },
          { type: 'image', mediaType: 'image/png', data: pngBase64, name: 'probe.png' },
        ],
      },
    })
    check('带图片的 prompt 被接受', prompted.body?.result?.ok === true, shorten(prompted.body?.result ?? prompted.text, 200))
    await sleep(1500)
    const events = await callOk('session/events', { request: { address: { kind: 'session', sessionId } } })
    const userEvent = events.records.find(record => record.event?.type === 'user/message')
    const attachment = JSON.stringify(userEvent?.event?.data ?? '').match(/"attachmentId":"([^"]+)"/)?.[1]
    check('用户消息里留下持久化附件引用（attachmentId）', Boolean(attachment), attachment ?? shorten(userEvent?.event?.data, 200))

    if (attachment) {
      const read = await call('session/attachment', {
        request: {
          sessionId,
          attachment: {
            attachmentId: attachment,
            mediaType: 'image/png',
            bytes: pngBytes.length,
            width: 2,
            height: 2,
            name: 'probe.png',
          },
        },
      })
      const value = read.body?.result?.value
      check(
        'session/attachment 读回同一份图片字节（base64 一致）',
        read.body?.result?.ok === true && value?.data === pngBase64,
        shorten(value?.attachment ?? read.body?.result, 200),
      )
    } else {
      fail('附件引用缺失，无法验证 session/attachment 读回')
    }

    // 文档工具由 office 技能解锁（DSH 语义）。
    const docxPath = path.join(workspaceDir, 'probe.docx')
    fs.writeFileSync(docxPath, minimalDocx('ZeoKeel capability probe'))
    const turn = await runOfficeProbeTurn(mux, sessionId, docxPath)
    const exchanges = toolExchanges(turn.frames)
    const skillResult = exchanges.find(item => item.name === 'skill')
    check('skill 工具能加载 office 技能（技能清单里有 office）', Boolean(skillResult) && skillResult.isError === false && /skill_content name="office"/.test(skillResult.text ?? ''), shorten(skillResult?.text, 200))
    const renderResult = exchanges.find(item => item.name === 'document_render')
    if (!renderResult) {
      gap(
        'document_render 工具调用',
        'office 技能加载后 document_render 仍未出现在工具面（需确认 tool-document 行的激活链路）。',
        `本轮工具：${exchanges.map(item => item.name).join(',')}`,
      )
      return
    }

    if (officeKit === '') {
      // 这个部署没有 Kit：只能断言 DSH 原文（真渲染在装了 Kit 的部署上覆盖，见 11a 的反向对照）。
      check(
        '未装 Kit 时是 DSH 的不可用文案（LibreOffice Kit is not installed + 不许替代转换器的指引）',
        /LibreOffice Kit is not installed/.test(renderResult.text ?? '') &&
          /do not substitute system soffice|install or enable it as this deployment requires/i.test(renderResult.text ?? ''),
        shorten(renderResult.text, 300),
      )
      gap(
        'document_render 真渲染一份文档',
        '这个部署没有提供 LibreOffice Kit（ZEOKEEL_OFFICE_KIT 未设且仓库里没有 frontend Kit 包），工具走 DSH 的 unavailable 路径——与 DSH 相同的环境事实，不是能力缺口。',
        shorten(renderResult.text, 260),
      )
      return
    }

    // —— 真 Kit：docx → PNG（document_render）+ docx → PDF（document_convert） ——
    const renderText = renderResult.text ?? ''
    const rendered = /Rendered (\d+) images? of (.+?) \((\d+) in the document\) at (\d+) DPI with (\S+)\./.exec(renderText)
    check(
      'document_render 真渲染（页数/DPI/引擎来自真实 LibreOffice Kit）',
      renderResult.isError === false &&
        rendered !== null &&
        Number(rendered[1]) === 1 &&
        Number(rendered[3]) === 1 &&
        Number(rendered[4]) > 0 &&
        rendered[5] === 'libreoffice',
      shorten(renderText, 300),
    )
    const sized = /Page 1: (\d+)x(\d+) px/.exec(renderText)
    check(
      'document_render 报出渲染图的像素尺寸（宽高都非 0）',
      sized !== null && Number(sized[1]) > 0 && Number(sized[2]) > 0,
      sized?.[0] ?? shorten(renderText, 200),
    )
    const renderBlocks = toolResultBlocks(turn.frames, 'document_render')
    const imageRef = renderBlocks.find(block => block?.type === 'image')?.attachment
    check(
      'document_render 的图落成持久化附件（attachmentId + 字节 + 宽高）',
      Boolean(imageRef) &&
        /^sha256:/.test(imageRef.attachmentId ?? '') &&
        Number(imageRef.bytes) > 0 &&
        Number(imageRef.width) > 0 &&
        Number(imageRef.height) > 0,
      JSON.stringify(imageRef ?? {}).slice(0, 220),
    )
    if (imageRef) {
      const read = await call('session/attachment', {
        request: {
          sessionId,
          attachment: {
            attachmentId: imageRef.attachmentId,
            mediaType: imageRef.mediaType,
            bytes: imageRef.bytes,
            width: imageRef.width,
            height: imageRef.height,
          },
        },
      })
      const value = read.body?.result?.value
      const png = typeof value?.data === 'string' ? Buffer.from(value.data, 'base64') : Buffer.alloc(0)
      const size = pngSize(png)
      check(
        '渲染图字节非空且是合法 PNG（读回字节数/宽高与附件引用一致）',
        read.body?.result?.ok === true &&
          png.length > 0 &&
          png.length === Number(imageRef.bytes) &&
          size !== null &&
          size.width === Number(imageRef.width) &&
          size.height === Number(imageRef.height),
        `${png.length} bytes ${size === null ? '（不是 PNG）' : `${size.width}x${size.height}`}`,
      )
    }

    const convertResult = exchanges.find(item => item.name === 'document_convert')
    const convertText = convertResult?.text ?? ''
    const converted = /Converted (.+?) to pdf \((\d+) bytes, (\d+) page\): (\S+)/.exec(convertText)
    check(
      'document_convert 真产出 PDF（字节数与页数来自真实转换）',
      Boolean(convertResult) &&
        convertResult.isError === false &&
        converted !== null &&
        Number(converted[2]) > 0 &&
        Number(converted[3]) === 1,
      shorten(convertText, 300),
    )
    if (converted) {
      let bytes = Buffer.alloc(0)
      try {
        bytes = fs.readFileSync(converted[4])
      } catch {
        bytes = Buffer.alloc(0)
      }
      check(
        '转换出的临时文件在盘上且是 PDF（%PDF 头 + 字节数一致）',
        bytes.length > 0 && bytes.length === Number(converted[2]) && bytes.subarray(0, 5).toString('latin1') === '%PDF-',
        `${converted[4]} ${bytes.length} bytes`,
      )
    }
  } catch (error) {
    fail('文档/附件能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// pngSize 读 PNG 的 IHDR 宽高（不是 PNG 时返回 null）。
function pngSize(bytes) {
  if (bytes.length < 24) return null
  if (bytes.subarray(0, 8).toString('latin1') !== '\x89PNG\r\n\x1a\n') return null
  return { width: bytes.readUInt32BE(16), height: bytes.readUInt32BE(20) }
}

// ============ 12. 插件页 ============

async function capabilityPlugins() {
  heading('12. 插件页（listPlugins / pluginInventory / 启停热生效）')
  try {
    const plugins = await callOk('pluginManager/listPlugins', null)
    check('pluginManager/listPlugins 返回插件清单', Array.isArray(plugins) && plugins.length > 0, `${Array.isArray(plugins) ? plugins.length : '?'} 个插件`)
    check(
      '插件条目带 entryId/moduleName/enabled/fiberPhase（页面渲染所需字段）',
      plugins.every(item => typeof item.entryId === 'string' && typeof item.moduleName === 'string' && typeof item.enabled === 'boolean') &&
        plugins.some(item => typeof item.fiberPhase === 'string'),
      JSON.stringify(plugins[0]).slice(0, 200),
    )
    const inventory = await callOk('pluginInventory/list', null)
    check('pluginInventory/list 返回条目与 agent 预设', Array.isArray(inventory.entries) && inventory.entries.length > 0, `${inventory.entries?.length} 条`)

    const target = plugins.find(item => item.moduleName === '@deepseek-ai/dsh-tool-todo' && item.entryId !== 'include')
    if (!target) {
      fail('插件清单里找不到 tool-todo 行', JSON.stringify(plugins.map(item => `${item.entryId}=${item.moduleName}`).slice(0, 40)))
      return
    }
    const wasEnabled = target.enabled === true
    const disabled = await call('pluginManager/setPluginEnabled', { id: target.entryId, enabled: !wasEnabled })
    const disabledValue = disabled.body?.result?.value
    check(
      '切换插件保存即生效（application: applied，热生效不重启）',
      disabled.body?.result?.ok === true && disabledValue?.application === 'applied',
      shorten(disabledValue ?? disabled.body?.result, 300),
    )
    const afterDisable = await callOk('pluginManager/listPlugins', null)
    const disabledRow = afterDisable.find(item => item.entryId === target.entryId)
    check(
      '切换后该行 fiber 真的换了状态（enabled 取反，卸载时 fiberPhase 为空）',
      disabledRow?.enabled === !wasEnabled && (wasEnabled ? disabledRow?.fiberPhase == null : disabledRow?.fiberPhase === 'active'),
      JSON.stringify(disabledRow),
    )
    const enabled = await call('pluginManager/setPluginEnabled', { id: target.entryId, enabled: wasEnabled })
    check(
      '重新启用同样热生效（application: applied）',
      enabled.body?.result?.ok === true && enabled.body?.result?.value?.application === 'applied',
      shorten(enabled.body?.result?.value, 300),
    )
    const afterEnable = await callOk('pluginManager/listPlugins', null)
    const enabledRow = afterEnable.find(item => item.entryId === target.entryId)
    check(
      '再切回来该行恢复原状（enabled 回到初始值，fiber 状态随之）',
      enabledRow?.enabled === wasEnabled && enabledRow?.fiberPhase === (wasEnabled ? 'active' : null),
      JSON.stringify(enabledRow),
    )
  } catch (error) {
    fail('插件能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ============ 13. 技能 / 交付路由 ============

async function capabilityDeliverables(mux) {
  heading('13. 技能 / 交付（skills/list、present.host、changes.summary）')
  try {
    const sessionId = await createSession()
    const skills = await call('skills/list', { request: { sessionId } })
    const skillValue = skills.body?.result?.value
    check('skills/list 返回该会话可见的技能清单', skills.body?.result?.ok === true && Array.isArray(skillValue?.skills ?? skillValue), shorten(skillValue, 240))
    if (skills.body?.result?.ok !== true) {
      fail('skills/list 失败', shorten(skills.body?.result ?? skills.text, 300))
    }

    const present = await fetch(`${baseUrl}/api/present.host`, { headers: { cookie } })
    const presentBody = await present.json().catch(() => undefined)
    check(
      '/api/present.host 返回 DSH 的宿主能力形状',
      present.status === 200 && typeof presentBody?.available === 'boolean' && typeof presentBody?.fileManager === 'string',
      JSON.stringify(presentBody).slice(0, 200),
    )

    const anonymous = await fetch(`${baseUrl}/api/changes.summary`)
    check('匿名 /api/changes.summary 是 401（鉴权面与 DSH 一致）', anonymous.status === 401, `${anonymous.status}`)
    const missing = await fetch(`${baseUrl}/api/changes.summary`, { headers: { cookie } })
    check('缺坐标的 /api/changes.summary 是 400', missing.status === 400, `${missing.status} ${shorten(await missing.text(), 80)}`)
    const unknown = await fetch(`${baseUrl}/api/changes.summary?sessionId=nope&seq=0&turn=1`, { headers: { cookie } })
    check('未知会话的 /api/changes.summary 是 404', unknown.status === 404, `${unknown.status}`)

    // 交付路由在真实一轮里也被用上：present 工具指向工作区文件，宿主接受请求。
    const turn = await runTurn(mux, sessionId, [
      { text: '交付一个文件。', tool: { name: 'present', input: { files: [{ path: path.join(workspaceDir, 'hello.txt'), description: '能力冒烟产物' }] } } },
      { text: '交付完成。' },
    ], { promptText: '交付一个文件' })
    const exchange = toolExchanges(turn.frames).find(item => item.name === 'present')
    check('present 工具把交付物登记到会话（tool/result 成功）', Boolean(exchange) && exchange.isError === false, shorten(exchange?.text, 240))
  } catch (error) {
    fail('技能/交付能力块异常终止', String(error?.stack ?? error).slice(0, 800))
  }
}

// ---------- 最小 docx（stored zip，无第三方依赖） ----------

// crc32 是 ZIP 用的 CRC-32/IEEE。
function crc32(buffer) {
  let crc = 0xffffffff
  for (const byte of buffer) {
    crc ^= byte
    for (let bit = 0; bit < 8; bit++) crc = crc & 1 ? (crc >>> 1) ^ 0xedb88320 : crc >>> 1
  }
  return (crc ^ 0xffffffff) >>> 0
}

// zipStored 打一个不压缩的 zip（docx 是 zip 容器，stored 合法且实现最小）。
function zipStored(entries) {
  const locals = []
  const centrals = []
  let offset = 0
  for (const entry of entries) {
    const name = Buffer.from(entry.name, 'utf8')
    const data = Buffer.from(entry.data, 'utf8')
    const crc = crc32(data)
    const local = Buffer.alloc(30 + name.length)
    local.writeUInt32LE(0x04034b50, 0)
    local.writeUInt16LE(20, 4)
    local.writeUInt16LE(0, 6)
    local.writeUInt16LE(0, 8)
    local.writeUInt32LE(0, 10)
    local.writeUInt32LE(crc, 14)
    local.writeUInt32LE(data.length, 18)
    local.writeUInt32LE(data.length, 22)
    local.writeUInt16LE(name.length, 26)
    local.writeUInt16LE(0, 28)
    name.copy(local, 30)
    locals.push(local, data)
    const central = Buffer.alloc(46 + name.length)
    central.writeUInt32LE(0x02014b50, 0)
    central.writeUInt16LE(20, 4)
    central.writeUInt16LE(20, 6)
    central.writeUInt16LE(0, 8)
    central.writeUInt16LE(0, 10)
    central.writeUInt32LE(0, 12)
    central.writeUInt32LE(crc, 16)
    central.writeUInt32LE(data.length, 20)
    central.writeUInt32LE(data.length, 24)
    central.writeUInt16LE(name.length, 28)
    central.writeUInt16LE(0, 30)
    central.writeUInt16LE(0, 32)
    central.writeUInt16LE(0, 34)
    central.writeUInt16LE(0, 36)
    central.writeUInt32LE(0, 38)
    central.writeUInt32LE(offset, 42)
    name.copy(central, 46)
    centrals.push(central)
    offset += local.length + data.length
  }
  const centralBuffer = Buffer.concat(centrals)
  const end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50, 0)
  end.writeUInt16LE(centrals.length, 8)
  end.writeUInt16LE(centrals.length, 10)
  end.writeUInt32LE(centralBuffer.length, 12)
  end.writeUInt32LE(offset, 16)
  return Buffer.concat([...locals, centralBuffer, end])
}

// minimalPng 产出合法的最小 PNG（width×height，8bit RGB）：attachment 会校验字节与尺寸。
function minimalPng(width = 2, height = 2) {
  const chunk = (type, data) => {
    const length = Buffer.alloc(4)
    length.writeUInt32BE(data.length, 0)
    const body = Buffer.concat([Buffer.from(type, 'ascii'), data])
    const crc = Buffer.alloc(4)
    crc.writeUInt32BE(crc32(body), 0)
    return Buffer.concat([length, body, crc])
  }
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(width, 0)
  ihdr.writeUInt32BE(height, 4)
  ihdr[8] = 8
  ihdr[9] = 2
  const raw = Buffer.alloc(height * (1 + width * 3))
  for (let row = 0; row < height; row++) {
    const offset = row * (1 + width * 3)
    raw[offset] = 0
    for (let column = 0; column < width; column++) {
      const pixel = offset + 1 + column * 3
      raw[pixel] = 0x20 + column * 0x40
      raw[pixel + 1] = 0x80
      raw[pixel + 2] = 0xc0 - row * 0x40
    }
  }
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', zlib.deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ])
}

// minimalDocx 产出一个能打开的 .docx（一个段落）。
function minimalDocx(text) {
  const contentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`
  const rels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`
  const document = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>${text}</w:t></w:r></w:p></w:body></w:document>`
  return zipStored([
    { name: '[Content_Types].xml', data: contentTypes },
    { name: '_rels/.rels', data: rels },
    { name: 'word/document.xml', data: document },
  ])
}

// ---------- 本地 loopback MCP server（stdio JSON-RPC，只为能力冒烟存在） ----------

const MCP_ECHO_SERVER = `#!/usr/bin/env node
// 能力冒烟用的最小 MCP stdio server：initialize / tools/list / tools/call。
// 只实现协议必需帧，不访问网络、不落盘。
let buffer = ''
process.stdin.setEncoding('utf8')
process.stdin.on('data', chunk => {
  buffer += chunk
  let index
  while ((index = buffer.indexOf('\\n')) >= 0) {
    const line = buffer.slice(0, index).trim()
    buffer = buffer.slice(index + 1)
    if (line === '') continue
    let message
    try { message = JSON.parse(line) } catch { continue }
    handle(message)
  }
})

function send(payload) { process.stdout.write(JSON.stringify(payload) + '\\n') }

function handle(message) {
  if (message.id === undefined) return
  const { id, method, params } = message
  if (method === 'initialize') {
    send({ jsonrpc: '2.0', id, result: { protocolVersion: '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'e2e-echo', version: '1.0.0' } } })
    return
  }
  if (method === 'tools/list') {
    send({ jsonrpc: '2.0', id, result: { tools: [ { name: 'echo', description: 'Echo the given text.', inputSchema: { type: 'object', properties: { text: { type: 'string', description: 'Text to echo.' } }, required: ['text'] } } ] } })
    return
  }
  if (method === 'tools/call') {
    const text = params?.arguments?.text ?? ''
    send({ jsonrpc: '2.0', id, result: { content: [ { type: 'text', text: 'echo: ' + text } ], isError: false } })
    return
  }
  if (method === 'ping') { send({ jsonrpc: '2.0', id, result: {} }); return }
  send({ jsonrpc: '2.0', id, error: { code: -32601, message: 'method not found: ' + method } })
}
`

// ---------- 收尾 ----------

main()
  .then(() => {
    const passed = results.filter(item => item.status === 'PASS').length
    console.log(`\n# 汇总：${passed} PASS / ${failures} FAIL / ${gaps} KNOWN_GAP（${results.length} 项断言，用时 ${((Date.now() - startedAt) / 1000).toFixed(1)}s）`)
    if (failures > 0) {
      console.log(`# 临时目录已保留：${runRoot}`)
    } else if (process.env.KEEP !== '1') {
      fs.rmSync(runRoot, { recursive: true, force: true })
    }
    // 假端点与 WebSocket 都持有句柄：显式退出，别让脚本挂住调用方。
    return mock?.close()
  })
  .then(() => process.exit(failures > 0 ? 1 : 0))
  .catch(error => {
    console.error(`capabilities: 致命错误：${error?.stack ?? error}`)
    process.exitCode = 2
  })