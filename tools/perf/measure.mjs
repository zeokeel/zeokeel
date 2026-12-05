// 性能基线的测量端（node）：冷启动、RPC 延迟、单轮对话延迟、RSS。
//
//   node tools/perf/measure.mjs cold    --out cold-zk.json  [--bin bin/zeokeel] [--kind zk|dsh]
//   node tools/perf/measure.mjs session --out session.json  [--bin bin/zeokeel] [--home <dir>] [--workspace <dir>]
//   node tools/perf/measure.mjs rpc     --out rpc.json      [--bin bin/zeokeel] --home <dir> --session <id>
//
// 三段的共同前提：
//   • HOME / ZEOKEEL_HOME（DSH 是 DSH_HOME）/ TMPDIR / XDG_CACHE_HOME 都指向本次 scratch 目录，
//     不读也不写开发者自己的 profile；
//   • 模型往返由进程内假 Messages 端点承担（tools/e2e/messages-mock.mjs，脚本固定、零延迟），
//     凭据是测试内假 key，不回环以外发一个字节（`--offline` 语义由假端点保证）；
//   • 端口一律 `--port 0`（系统分配），URL 从宿主 stdout 里抓，避免并发跑时抢端口。
//
// 统计口径：median 为排序后中位数；p90 用 nearest-rank（n=10 时是第 9 个值）；同时给 min/max/mean。
// 每个数都保留原始样本数组，方便复核与画图。
//
// 输出 JSON 的顶层：{ metric, measuredAt, host, runs, samples: {...}, stats: {...}, notes: [...] }。
// 人类可读表由 tools/perf/report.py 汇总，本脚本只产出机器可读的原始事实。

import { spawn } from 'node:child_process'
import { once } from 'node:events'
import fs from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { performance } from 'node:perf_hooks'
import { startMessagesMock } from '../e2e/messages-mock.mjs'

const repoRoot = path.resolve(path.dirname(new URL(import.meta.url).pathname), '../..')
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

// ---------- 命令行 ----------

function parseArgs(argv) {
  const [command, ...rest] = argv
  const flags = {}
  for (let index = 0; index < rest.length; index++) {
    const token = rest[index]
    if (!token.startsWith('--')) throw new Error(`无法解析的参数：${token}`)
    const key = token.slice(2)
    const value = rest[index + 1]
    if (value === undefined || value.startsWith('--')) flags[key] = true
    else {
      flags[key] = value
      index++
    }
  }
  return { command, flags }
}

const { command, flags } = parseArgs(process.argv.slice(2))

// loadavg 读 1/5/15 分钟平均负载：每个阶段都把开始/结束时的值写进结果，
// 因为同一台机器上并发的编译/测试会让「同一套脚本」跑出几倍的差异。
function loadavg() {
  try {
    return fs.readFileSync('/proc/loadavg', 'utf8').trim().split(/\s+/).slice(0, 3).join(' ')
  } catch {
    return 'unknown'
  }
}

// ---------- 统计 ----------

function stats(samples) {
  if (samples.length === 0) return null
  const sorted = [...samples].sort((a, b) => a - b)
  const at = fraction => sorted[Math.min(sorted.length - 1, Math.max(0, Math.ceil(fraction * sorted.length) - 1))]
  return {
    n: samples.length,
    min: sorted[0],
    median: at(0.5),
    p90: at(0.9),
    max: sorted[sorted.length - 1],
    mean: samples.reduce((sum, value) => sum + value, 0) / samples.length,
  }
}

function round(value, digits = 1) {
  const scale = 10 ** digits
  return Math.round(value * scale) / scale
}

function roundedStats(samples) {
  const value = stats(samples)
  if (value === null) return null
  return Object.fromEntries(Object.entries(value).map(([key, entry]) => [key, key === 'n' ? entry : round(entry, 1)]))
}

// ---------- 进程与 RSS ----------

function processTree(pid) {
  const children = []
  const readChildren = id => {
    try {
      const text = fs.readFileSync(`/proc/${id}/task/${id}/children`, 'utf8').trim()
      for (const child of text.split(/\s+/).filter(Boolean)) {
        children.push(Number(child))
        readChildren(Number(child))
      }
    } catch {
      // 进程已退出
    }
  }
  readChildren(pid)
  return [pid, ...children]
}

function readVm(pid, key) {
  try {
    const status = fs.readFileSync(`/proc/${pid}/status`, 'utf8')
    const match = status.match(new RegExp(`^${key}:\\s+(\\d+) kB`, 'm'))
    return match ? Number(match[1]) : 0
  } catch {
    return 0
  }
}

function rssOf(pid) {
  return readVm(pid, 'VmRSS')
}

// rssKb 返回宿主自身与其子进程（helper/子代理运行时）的当前 RSS 与峰值（VmHWM），单位 kB。
function rssKb(pid) {
  const pids = processTree(pid).filter(id => id > 0)
  let self = 0
  let tree = 0
  let selfHwm = 0
  let treeHwm = 0
  for (const id of pids) {
    const value = rssOf(id)
    tree += value
    if (id === pid) self = value
  }
  // 峰值（VmHWM）只对宿主自身有意义：子进程各有自己的峰值，逐进程求和会把已退出者重复计入。
  selfHwm = readVm(pid, 'VmHWM')
  return { selfKb: self, treeKb: tree, selfHwmKb: selfHwm, processes: pids.length }
}

// sampleRss 在一个窗口里反复采样（默认 3s / 250ms）：Go 的 GC 时机决定瞬时值，
// 单点采样会把「刚分配完还没回收」当成稳态。窗口给中位数（稳态）与最大值（尖峰）。
async function sampleRss(pid, durationMs = 3000, intervalMs = 250) {
  const series = []
  const deadline = Date.now() + durationMs
  while (Date.now() < deadline) {
    series.push(rssKb(pid))
    await sleep(intervalMs)
  }
  series.push(rssKb(pid))
  const treeValues = series.map(entry => entry.treeKb)
  const selfValues = series.map(entry => entry.selfKb)
  const middle = values => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)]
  return {
    samples: series.length,
    windowMs: durationMs,
    selfMedianKb: middle(selfValues),
    treeMedianKb: middle(treeValues),
    treeMaxKb: Math.max(...treeValues),
    hwmSelfKb: series[series.length - 1].selfHwmKb,
    processes: series[series.length - 1].processes,
  }
}

// cpuMs 读一个进程（及其子进程）累计消耗的 CPU 时间（用户+系统）。
// 这个数与机器负载无关：并发跑别的任务会把墙钟时间拉长，但宿主自己烧掉的 CPU 不变，
// 所以在「机器上还跑着别人的测试」时，它是比墙钟更可比的冷启动成本。
function cpuMs(pid) {
  // 优先读 /proc/<pid>/schedstat：第一列是「在 CPU 上跑了多少纳秒」，精度远高于
  // /proc/<pid>/stat 的 10ms 记账（单轮 ~20ms 的量级下，10ms 粒度不够用）。
  let nanoseconds = 0
  let ticks = 0
  let schedstat = true
  for (const id of processTree(pid)) {
    // 必须按线程求和：Go 的 M 线程在跑 goroutine，组长线程往往只是阻塞在 epoll 上，
    // 只看 /proc/<pid>/schedstat（组长线程）会得到恒 0。
    let threads = []
    try {
      threads = fs.readdirSync(`/proc/${id}/task`)
    } catch {
      schedstat = false
    }
    for (const thread of threads) {
      try {
        const row = fs.readFileSync(`/proc/${id}/task/${thread}/schedstat`, 'utf8').split(' ')
        nanoseconds += Number(row[0] ?? 0)
      } catch {
        // 线程刚退出
      }
    }
    try {
      const stat = fs.readFileSync(`/proc/${id}/stat`, 'utf8')
      const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ')
      ticks += Number(fields[11] ?? 0) + Number(fields[12] ?? 0)
    } catch {
      // 已退出
    }
  }
  if (schedstat) return Math.round((nanoseconds / 1e6) * 10) / 10
  return Math.round((ticks / 100) * 1000 * 10) / 10 // 回退：USER_HZ=100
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

// ---------- 宿主进程 ----------

// hostCommand 拼启动参数。注意 `zeokeel web` 的参数解析对顺序敏感：`--patch` 必须出现在
// `--port` 之前（放在后面会被报 unknown option），所以额外参数统一插在子命令之后。
function hostCommand(kind, binPath, extraArgs = []) {
  if (kind === 'dsh') {
    return {
      command: process.execPath,
      args: [binPath, 'web', ...extraArgs, '--no-open', '--host', '127.0.0.1', '--port', '0'],
      homeVar: 'DSH_HOME',
    }
  }
  return { command: binPath, args: ['web', ...extraArgs, '--no-open', '--port', '0'], homeVar: 'ZEOKEEL_HOME' }
}

function startHost(options) {
  const { kind, binPath, home, tmp, extraEnv = {}, extraArgs = [] } = options
  const spec = hostCommand(kind, binPath, extraArgs)
  const child = spawn(spec.command, spec.args, {
    cwd: repoRoot,
    env: {
      ...process.env,
      HOME: home,
      [spec.homeVar]: home,
      TMPDIR: tmp,
      TMP: tmp,
      XDG_CACHE_HOME: path.join(home, '.cache'),
      ...extraEnv,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  let output = ''
  child.stdout.on('data', chunk => (output += chunk.toString('utf8')))
  child.stderr.on('data', chunk => (output += chunk.toString('utf8')))
  const exited = new Promise(resolve => child.once('exit', (code, signal) => resolve({ code, signal })))
  return { child, output: () => output, exited }
}

// waitForLoginUrl 等宿主打印带令牌的登录地址；返回 { url, ms }（毫秒，从 t0 起算）。
async function waitForLoginUrl(host, startedAt, timeoutMs = 180000) {
  const deadline = Date.now() + timeoutMs
  let exit
  host.exited.then(value => (exit = value))
  for (;;) {
    const match = host.output().match(/https?:\/\/\S+?\/\?token=[A-Za-z0-9_-]+/)
    if (match) return { url: match[0], ms: performance.now() - startedAt }
    // 宿主自己退出（参数错、端口被占、配置坏）时立刻带着输出报错，不要空等 180s。
    if (exit) throw new Error(`宿主在打印登录地址之前退出（code=${exit.code} signal=${exit.signal}）；输出：\n${host.output().slice(-2000)}`)
    if (Date.now() > deadline) {
      throw new Error(`等待登录地址超时；宿主输出尾部：\n${host.output().slice(-2000)}`)
    }
    await sleep(10)
  }
}

async function stopHost(host) {
  if (!host) return
  host.child.kill('SIGTERM')
  const settled = await Promise.race([host.exited, sleep(10000).then(() => 'timeout')])
  if (settled === 'timeout') host.child.kill('SIGKILL')
}

// ---------- HTTP / RPC ----------

// login 走令牌登录（303 + Set-Cookie），返回 baseUrl 与 cookie。
async function loginAndBase(url) {
  const response = await fetch(url, { redirect: 'manual' })
  if (response.status !== 303) throw new Error(`令牌登录应 303，实际 ${response.status}`)
  const setCookie = response.headers.getSetCookie?.() ?? []
  const raw = setCookie.length > 0 ? setCookie[0] : response.headers.get('set-cookie')
  if (!raw) throw new Error('令牌登录没有下发会话 cookie')
  return { baseUrl: url.replace(/\/\?.*$/, ''), cookie: raw.split(';')[0] }
}

let rpcSeq = 0

// rpc 发一条 Remote 一元调用，返回 { ms, status, bytes, value, error }。
// ms 是本机观测的端到端时间（fetch 发起 → 响应体读完，含 JSON 编解码与套接字开销）。
async function rpc(connection, method, args) {
  const body = JSON.stringify({
    type: 'client-request',
    rpcId: `perf-${++rpcSeq}`,
    method,
    payload: { args: args ?? {} },
  })
  const startedAt = performance.now()
  const response = await fetch(`${connection.baseUrl}/api/${method}`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', cookie: connection.cookie },
    body,
  })
  const text = await response.text()
  const ms = performance.now() - startedAt
  let parsed
  try {
    parsed = JSON.parse(text)
  } catch {
    parsed = undefined
  }
  const ok = response.status === 200 && parsed?.result?.ok === true
  return { ms, status: response.status, bytes: Buffer.byteLength(text), value: parsed?.result?.value, ok, text: ok ? undefined : text.slice(0, 400) }
}

async function rpcOk(connection, method, args) {
  const result = await rpc(connection, method, args)
  if (!result.ok) throw new Error(`${method} 失败：status=${result.status} ${result.text ?? ''}`)
  return result
}

// Mux 是 `/api/remote.mux` 的最小客户端：一帧打开，按 streamId 收 item/end/error。
class Mux {
  constructor(url, cookie) {
    this.url = url
    this.cookie = cookie
    this.streams = new Map()
  }

  async connect() {
    await new Promise((resolve, reject) => {
      const socket = new WebSocket(this.url, { headers: { cookie: this.cookie } })
      this.socket = socket
      socket.addEventListener('open', () => resolve())
      socket.addEventListener('message', event => this.dispatch(event.data))
      socket.addEventListener('error', () => reject(new Error('remote.mux 连接失败')))
      socket.addEventListener('close', () => {
        for (const stream of this.streams.values()) stream.fail(new Error('remote.mux 已断开'))
      })
    })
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

  close() {
    try {
      this.socket?.close()
    } catch {
      // 已断开
    }
  }
}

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

  async next(timeoutMs = 60000) {
    if (this.frames.length > 0) return this.frames.shift()
    if (this.failure) throw this.failure
    if (this.ended) return null
    return new Promise((resolve, reject) => {
      const waiter = { resolve, reject, timer: undefined }
      waiter.timer = setTimeout(() => {
        const index = this.waiters.indexOf(waiter)
        if (index >= 0) this.waiters.splice(index, 1)
        resolve(null)
      }, timeoutMs)
      this.waiters.push(waiter)
    })
  }

  close() {
    this.mux.socket?.send(JSON.stringify({ type: 'cancel', streamId: this.id }))
    this.mux.streams.delete(this.id)
  }
}

async function openMux(connection) {
  return new Mux(`ws://127.0.0.1:${new URL(connection.baseUrl).port}/api/remote.mux`, connection.cookie).connect()
}

// ---------- 会话 ----------

const isEvent = (frame, type) => frame?.type === 'event' && frame?.event?.type === type

// followSession 打开 `session/follow`（带 assistantStream），读掉 opening 帧。
async function followSession(mux, sessionId) {
  const stream = mux.open('session/follow', {
    args: { request: { address: { kind: 'session', sessionId }, assistantStream: true, maxMessages: 50 } },
  })
  const opening = await stream.next(120000)
  if (opening === null) throw new Error('session/follow 没有 opening 帧')
  return stream
}

// runTurn 发一轮 prompt 并在 follow 流上等到 turn/end（或 turn/error）。
// 返回 { ms, frames, events }，ms 从 prompt 请求发出算到 turn/end 帧到达。
async function runTurn(mux, connection, sessionId, text, options = {}) {
  const { timeoutMs = 180000, pid = undefined } = options
  const stream = await followSession(mux, sessionId)
  // pid 给了就顺带记宿主这一轮烧掉的 CPU 时间：它与机器负载无关，可与墙钟分开看。
  const cpuBefore = pid ? cpuMs(pid) : 0
  const startedAt = performance.now()
  try {
    const accepted = await rpc(connection, 'session/prompt', {
      request: { requestId: `perf-${++rpcSeq}`, sessionId, mode: 'queue', content: [{ type: 'text', text }] },
    })
    if (!accepted.ok) throw new Error(`session/prompt 被拒：${accepted.text}`)
    for (;;) {
      const remaining = timeoutMs - (performance.now() - startedAt)
      if (remaining <= 0) throw new Error('等 turn/end 超时')
      const frame = await stream.next(remaining)
      if (frame === null) continue
      const cpuDelta = pid ? round(cpuMs(pid) - cpuBefore) : undefined
      if (isEvent(frame, 'turn/end')) return { ms: performance.now() - startedAt, promptMs: accepted.ms, frames: 1, ended: 'turn/end', cpuMs: cpuDelta }
      if (isEvent(frame, 'turn/error')) return { ms: performance.now() - startedAt, promptMs: accepted.ms, frames: 1, ended: 'turn/error', cpuMs: cpuDelta }
    }
  } finally {
    stream.close()
  }
}

// eventsPage 读一页事件（maxMessages 大 = 整段日志）。
async function eventsPage(connection, sessionId, maxMessages = 5000) {
  const page = await rpc(connection, 'session/events', {
    request: { address: { kind: 'session', sessionId }, maxMessages },
  })
  if (!page.ok) throw new Error(`session/events 失败：${page.text}`)
  const records = page.value?.records ?? page.value?.events ?? []
  return { count: records.length, bytes: page.bytes, ms: page.ms, hasMore: page.value?.hasMore === true }
}

// ---------- 假模型 ----------

// textOnlyScript 让每一轮（含标题生成旁路）都只流一段固定文本并 end_turn：
// 没有工具调用，延迟全部来自宿主本身，与真实模型速度无关（可重复）。
function textOnlyScript() {
  return { chunks: [{ text: 'PERF-BASELINE reply.' }], stopReason: 'end_turn' }
}

// ---------- 子命令：cold ----------

async function coldCommand() {
  const kind = flags.kind ?? 'zk'
  const runs = Number(flags.runs ?? 10)
  const root = path.resolve(flags.root ?? path.join(repoRoot, '.local', 'perf', 'cold'))
  const binPath = path.resolve(flags.bin ?? path.join(repoRoot, 'bin', 'zeokeel'))
  const out = flags.out ? path.resolve(flags.out) : undefined
  if (kind === 'zk' && !fs.existsSync(binPath)) throw new Error(`找不到宿主可执行文件 ${binPath}（先 make build）`)
  if (kind === 'dsh' && !fs.existsSync(binPath)) throw new Error(`找不到 DSH 入口 ${binPath}`)

  const loadavgStart = loadavg()
  const baseline = await freePort()
  if (baseline <= 0) throw new Error('无法取基线端口')
  fs.mkdirSync(root, { recursive: true })
  const samples = []
  const notes = []
  for (let run = 1; run <= runs; run++) {
    const home = path.join(root, `${kind}-run-${String(run).padStart(2, '0')}`)
    fs.rmSync(home, { recursive: true, force: true })
    fs.mkdirSync(home, { recursive: true })
    const tmp = path.join(home, 'tmp')
    fs.mkdirSync(tmp, { recursive: true })
    // 每轮都从完全空的 HOME 起（首启体验）；XDG_CACHE_HOME 也放在里面。
    const startedAt = performance.now()
    const host = startHost({ kind, binPath, home, tmp })
    try {
      const { url, ms: urlMs } = await waitForLoginUrl(host, startedAt)
      const loginAt = performance.now()
      const connection = await loginAndBase(url)
      const loginMs = performance.now() - loginAt
      // 「可交互」= 登录拿到 cookie 后一条真实一元调用成功返回。
      const probe = await rpc(connection, 'session/list', { _request: {} })
      const totalMs = performance.now() - startedAt
      if (!probe.ok) throw new Error(`/api 不可用：${probe.text}`)
      // 宿主消耗的 CPU 时间（与并发负载无关），量的是「启动真的算了多少」。
      const cpu = cpuMs(host.child.pid)
      // 落定后在一个窗口里采 RSS：瞬时值受 Go 的 GC 时机影响，取窗口中位数当稳态。
      const rss = await sampleRss(host.child.pid, 3000)
      samples.push({
        run,
        urlMs: round(urlMs),
        loginMs: round(loginMs),
        apiMs: round(totalMs),
        probeMs: round(probe.ms),
        cpuMs: cpu,
        rssMedianKb: rss.treeMedianKb,
        rssMaxKb: rss.treeMaxKb,
        rssSelfMedianKb: rss.selfMedianKb,
        hwmSelfKb: rss.hwmSelfKb,
      })
      notes.push(`run ${run}: url=${round(urlMs)}ms api=${round(totalMs)}ms cpu=${cpu}ms rss(中位)=${rss.treeMedianKb}kB peak=${rss.hwmSelfKb}kB`)
    } finally {
      await stopHost(host)
    }
  }

  const result = {
    metric: 'cold-start',
    measuredAt: new Date().toISOString(),
    loadavg: { start: loadavgStart, end: loadavg() },
    host: {
      kind,
      binary: path.relative(repoRoot, binPath) || binPath,
      binaryBytes: fs.existsSync(binPath) ? fs.statSync(binPath).size : 0,
      homePolicy: 'empty HOME per run',
    },
    runs,
    samples,
    stats: {
      urlMs: roundedStats(samples.map(sample => sample.urlMs)),
      apiMs: roundedStats(samples.map(sample => sample.apiMs)),
      loginMs: roundedStats(samples.map(sample => sample.loginMs)),
      rssMedianKb: roundedStats(samples.map(sample => sample.rssMedianKb)),
      rssSelfMedianKb: roundedStats(samples.map(sample => sample.rssSelfMedianKb)),
      hwmSelfKb: roundedStats(samples.map(sample => sample.hwmSelfKb)),
      cpuMs: roundedStats(samples.map(sample => sample.cpuMs).filter(value => value !== undefined)),
    },
    notes,
  }
  emit(result, out)
}

// ---------- 子命令：session ----------

async function sessionCommand() {
  const root = path.resolve(flags.root ?? path.join(repoRoot, '.local', 'perf', 'session'))
  const binPath = path.resolve(flags.bin ?? path.join(repoRoot, 'bin', 'zeokeel'))
  const out = flags.out ? path.resolve(flags.out) : undefined
  const targetEvents = Number(flags.events ?? 1000)
  const turnSamples = Number(flags.turns ?? 10)
  const home = path.resolve(flags.home ?? path.join(root, 'home'))
  const workspace = path.resolve(flags.workspace ?? path.join(root, 'workspace'))
  const keep = flags.keep === true

  if (!fs.existsSync(binPath)) throw new Error(`找不到宿主可执行文件 ${binPath}（先 make build）`)
  fs.rmSync(home, { recursive: true, force: true })
  fs.rmSync(workspace, { recursive: true, force: true })
  fs.mkdirSync(home, { recursive: true })
  fs.mkdirSync(path.join(home, 'tmp'), { recursive: true })
  fs.mkdirSync(workspace, { recursive: true })
  // 工作区里放一个固定大小的文件：单轮对话不读它，但 cwd 是真实目录（不是 /tmp 之外的怪路径）。
  fs.writeFileSync(path.join(workspace, 'README-perf.txt'), 'perf baseline workspace\n')

  const tmp = path.join(home, 'tmp')
  const loadavgStart = loadavg()
  const mock = await startMessagesMock({ chunkSize: 4096, chunkDelayMs: 0, script: textOnlyScript })
  const startedAt = performance.now()
  const host = startHost({
    kind: 'zk',
    binPath,
    home,
    tmp,
    extraEnv: { DEEPSEEK_BASE_URL: mock.baseURL, DEEPSEEK_API_KEY: 'sk-perf-baseline-fake' },
  })
  const notes = []
  try {
    const { url, ms: urlMs } = await waitForLoginUrl(host, startedAt)
    const connection = await loginAndBase(url)
    const probe = await rpcOk(connection, 'session/list', { _request: {} })
    const bootMs = performance.now() - startedAt
    const idleRss = await sampleRss(host.child.pid, 3000)

    const mux = await openMux(connection)

    // 1) 单轮对话端到端延迟（放在最前面：这时进程刚启动、还没有任何大会话在内存里，
    //    量到的才是「干净宿主的单轮成本」。新建会话，第 1 轮（含标题生成）当预热，再测 N 轮。
    const fresh = await rpcOk(connection, 'session/create', { request: { cwd: workspace } })
    const freshId = fresh.value.sessionId
    const warmup = await runTurn(mux, connection, freshId, 'perf warmup turn', { pid: host.child.pid })
    if (warmup.ended !== 'turn/end') throw new Error(`预热轮没有正常结束：${warmup.ended}`)
    const turnLatencies = []
    const promptLatencies = []
    const turnCpu = []
    for (let index = 0; index < turnSamples; index++) {
      const turn = await runTurn(mux, connection, freshId, `perf measured turn ${index + 1}`, { pid: host.child.pid })
      if (turn.ended !== 'turn/end') throw new Error(`第 ${index + 1} 个测量轮没有正常结束：${turn.ended}`)
      turnLatencies.push(round(turn.ms))
      promptLatencies.push(round(turn.promptMs))
      turnCpu.push(turn.cpuMs)
    }
    const cleanTurnStats = roundedStats(turnLatencies)
    notes.push(`干净进程单轮：中位 ${cleanTurnStats?.median}ms p90 ${cleanTurnStats?.p90}ms（${turnSamples} 轮，预热轮 ${round(warmup.ms)}ms）`)

    // 2) 造 1000 条事件的会话：一轮一轮真跑（真宿主、真事件日志），不手写日志文件。
    //    每轮事件数随 preset/技能目录不同会变，所以按实测值推算轮数，再按实际事件数收口。
    const created = await rpcOk(connection, 'session/create', { request: { cwd: workspace } })
    const sessionId = created.value.sessionId
    let events = 0
    let turns = 0
    let perTurn = 0
    const fixtureTurnMs = []
    const generationStartedAt = performance.now()
    while (events < targetEvents) {
      const turn = await runTurn(mux, connection, sessionId, `perf baseline turn ${turns + 1}`)
      if (turn.ended !== 'turn/end') throw new Error(`第 ${turns + 1} 轮没有正常结束：${turn.ended}`)
      fixtureTurnMs.push(round(turn.ms))
      turns++
      // 前 3 轮每轮实测一次事件数（得到每轮增量），之后每 5 轮对账一次；估计值快够数时
      // 一定实测一次，保证停在 ≥ 目标值（整轮追加，不可能正好 1000）。
      if (turns <= 3 || turns % 5 === 0 || events + perTurn >= targetEvents) {
        events = (await eventsPage(connection, sessionId)).count
        if (turns === 3) perTurn = Math.max(1, Math.round(events / turns))
      } else {
        events += perTurn
      }
      if (turns > 500) throw new Error('造会话超轮数上限')
    }
    const finalPage = await eventsPage(connection, sessionId)
    events = finalPage.count
    const generationMs = performance.now() - generationStartedAt
    notes.push(`会话 ${sessionId}：${events} 条事件 / ${turns} 轮，造数据 ${round(generationMs)}ms（${round(generationMs / turns)}ms/轮）`)
    notes.push(`session/events 整段（maxMessages=${5000}）响应体 ${finalPage.bytes} 字节，${events} 条记录`)

    // 2) RSS：打开这个大会话之后（follow 基线帧 + 整段事件都落到进程里）。
    const openStream = await followSession(mux, sessionId)
    const openedPage = await eventsPage(connection, sessionId)
    const openedRss = await sampleRss(host.child.pid, 3000)
    openStream.close()
    notes.push(`打开会话后 RSS 中位 ${openedRss.treeMedianKb}kB / 峰值(自身) ${openedRss.hwmSelfKb}kB，整段事件 ${openedPage.bytes} 字节`)

    // 长会话里继续对话的成本：造数据这一段每轮的真实耗时（同一进程、同一会话）。
    const headTurns = fixtureTurnMs.slice(0, 10)
    const tailTurns = fixtureTurnMs.slice(-10)
    mux.close()

    const result = {
      metric: 'session-and-turn',
      measuredAt: new Date().toISOString(),
      loadavg: { start: loadavgStart, end: loadavg() },
      host: { kind: 'zk', binary: path.relative(repoRoot, binPath) || binPath, bootMs: round(bootMs), urlMs: round(urlMs), probeMs: round(probe.ms) },
      model: { kind: 'fake-messages', chunkDelayMs: 0, script: 'text-only end_turn' },
      fixture: { sessionId, events, turns, targetEvents, generationMs: round(generationMs), eventsPageBytes: finalPage.bytes, eventsPerTurn: round(events / turns, 2) },
      rss: {
        idle: idleRss,
        afterOpenSession: { ...openedRss, eventsPageBytes: openedPage.bytes },
        deltaMedianKb: openedRss.treeMedianKb - idleRss.treeMedianKb,
        deltaPeakKb: openedRss.hwmSelfKb - idleRss.hwmSelfKb,
      },
      longSessionTurn: {
        turnsTotal: turns,
        headTurnsMs: headTurns,
        tailTurnsMs: tailTurns,
        headStats: roundedStats(headTurns),
        tailStats: roundedStats(tailTurns),
      },
      singleTurn: {
        runs: turnSamples,
        turnEndMs: turnLatencies,
        turnEndStats: roundedStats(turnLatencies),
        promptAckMs: promptLatencies,
        promptAckStats: roundedStats(promptLatencies),
        turnCpuMs: turnCpu,
        turnCpuStats: roundedStats(turnCpu.filter(value => value !== undefined)),
        warmupMs: round(warmup.ms),
      },
      notes,
    }
    emit(result, out)
  } finally {
    await stopHost(host)
    await mock.close()
    if (!keep) fs.rmSync(path.join(root, 'tmp'), { recursive: true, force: true })
  }
}

// ---------- 子命令：rpc ----------

async function rpcCommand() {
  const root = path.resolve(flags.root ?? path.join(repoRoot, '.local', 'perf', 'session'))
  const binPath = path.resolve(flags.bin ?? path.join(repoRoot, 'bin', 'zeokeel'))
  const out = flags.out ? path.resolve(flags.out) : undefined
  const home = path.resolve(flags.home ?? path.join(root, 'home'))
  const sessionId = flags.session
  const warmRuns = Number(flags.runs ?? 10)
  if (!sessionId) throw new Error('缺少 --session')
  if (!fs.existsSync(binPath)) throw new Error(`找不到宿主可执行文件 ${binPath}（先 make build）`)
  fs.mkdirSync(home, { recursive: true })
  const tmp = path.join(home, 'tmp')
  fs.mkdirSync(tmp, { recursive: true })

  // 全文搜索默认是关的：dsh-base/web-app 的 patch 层给 session-query-sqlite 配的是
  // `openAt: never`（`ctx.sessionQuery` 仍然挂着，精确读/标题/血缘可用；Search* 直接返回
  // SESSION_QUERY_SEARCH_DISABLED）。要量搜索延迟，就按部署方的正规做法用 --patch 覆盖
  // 那一层，并把派生索引落到本次 scratch 的持久文件上（默认 `:memory:`）。
  const indexPath = path.join(home, 'perf-query-index.db')
  const patchPath = path.join(root, 'search-on.patch.yml')
  fs.mkdirSync(root, { recursive: true })
  fs.writeFileSync(patchPath, `- id: session-query-sqlite\n  config:\n    path: '${indexPath}'\n    openAt: first-search\n`)
  // 冷索引：每次测量都从没有索引文件的状态起（等价「第一次搜索」）。
  for (const suffix of ['', '-wal', '-shm']) fs.rmSync(indexPath + suffix, { force: true })

  const loadavgStart = loadavg()
  const startedAt = performance.now()
  const host = startHost({ kind: 'zk', binPath, home, tmp, extraEnv: {}, extraArgs: ['--patch', patchPath] })
  const notes = []
  try {
    const { url, ms: urlMs } = await waitForLoginUrl(host, startedAt)
    const connection = await loginAndBase(url)
    await rpcOk(connection, 'session/list', { _request: {} })
    const bootMs = performance.now() - startedAt
    const idleRss = await sampleRss(host.child.pid, 3000)

    // 冷调用：本进程第一次。search#1 触发派生索引建库（openAt=first-search），
    // 所以「冷搜索」里含建索引成本，这是产品在启用了内容搜索的部署上的真实首搜成本。
    const cold = {}
    cold.list = await measureOnce(connection, 'session/list', { _request: {} })
    cold.events = await measureOnce(connection, 'session/events', {
      request: { address: { kind: 'session', sessionId }, maxMessages: 5000 },
    })
    cold.searchFirst = await measureOnce(connection, 'session/search', { request: { query: 'baseline' } })
    cold.searchSecond = await measureOnce(connection, 'session/search', { request: { query: 'reply' } })
    notes.push(`冷搜索（首次，含派生索引建库）${cold.searchFirst.ms}ms；第二次 ${cold.searchSecond.ms}ms`)
    notes.push(`session/events 冷调用响应体 ${cold.events.bytes} 字节`)

    // 暖调用：同一进程内重复，量稳态延迟。
    const warm = {}
    for (const [name, method, args] of [
      ['list', 'session/list', { _request: {} }],
      ['events', 'session/events', { request: { address: { kind: 'session', sessionId }, maxMessages: 5000 } }],
      ['search', 'session/search', { request: { query: 'baseline' } }],
    ]) {
      const samples = []
      let bytes = 0
      for (let index = 0; index < warmRuns; index++) {
        const result = await measureOnce(connection, method, args)
        samples.push(result.ms)
        bytes = result.bytes
      }
      warm[name] = { samples, stats: roundedStats(samples), bytes }
    }

    // 打开会话（follow 快照 + 整段事件）后的 RSS。
    const mux = await openMux(connection)
    const stream = await followSession(mux, sessionId)
    await eventsPage(connection, sessionId)
    const openedRss = await sampleRss(host.child.pid, 3000)
    stream.close()
    mux.close()

    const result = {
      metric: 'rpc-latencies',
      measuredAt: new Date().toISOString(),
      loadavg: { start: loadavgStart, end: loadavg() },
      host: { kind: 'zk', binary: path.relative(repoRoot, binPath) || binPath, bootMs: round(bootMs), urlMs: round(urlMs) },
      sessionId,
      searchConfig: { openAt: 'first-search', indexPath, patch: path.relative(repoRoot, patchPath) || patchPath },
      order: ['session/list', 'session/events(maxMessages=5000)', 'session/search#1(cold index build)', 'session/search#2', `warm x${warmRuns}`],
      cold,
      warm,
      rss: {
        idle: idleRss,
        afterOpenSession: openedRss,
        deltaMedianKb: openedRss.treeMedianKb - idleRss.treeMedianKb,
        deltaPeakKb: openedRss.hwmSelfKb - idleRss.hwmSelfKb,
      },
      notes,
    }
    emit(result, out)
  } finally {
    await stopHost(host)
  }
}

// ---------- 子命令：probe ----------

// probe 记录默认 profile 对 `session/search` 的回答（证明「默认关闭内容搜索」不是我们的
// 猜测，而是产品行为），同时量一次默认 profile 的启动与 RPC 延迟作对照。
async function probeCommand() {
  const root = path.resolve(flags.root ?? path.join(repoRoot, '.local', 'perf', 'session'))
  const binPath = path.resolve(flags.bin ?? path.join(repoRoot, 'bin', 'zeokeel'))
  const out = flags.out ? path.resolve(flags.out) : undefined
  const home = path.resolve(flags.home ?? path.join(root, 'home'))
  if (!fs.existsSync(binPath)) throw new Error(`找不到宿主可执行文件 ${binPath}（先 make build）`)
  const tmp = path.join(home, 'tmp')
  fs.mkdirSync(tmp, { recursive: true })

  const startedAt = performance.now()
  const host = startHost({ kind: 'zk', binPath, home, tmp })
  try {
    const { url, ms: urlMs } = await waitForLoginUrl(host, startedAt)
    const connection = await loginAndBase(url)
    const list = await rpcOk(connection, 'session/list', { _request: {} })
    const bootMs = performance.now() - startedAt
    const search = await rpc(connection, 'session/search', { request: { query: 'baseline' } })
    const result = {
      metric: 'default-profile-probe',
      measuredAt: new Date().toISOString(),
      host: { kind: 'zk', binary: path.relative(repoRoot, binPath) || binPath, urlMs: round(urlMs), bootMs: round(bootMs) },
      list: { ms: round(list.ms), sessions: Array.isArray(list.value?.sessions) ? list.value.sessions.length : undefined },
      search: { ok: search.ok, ms: round(search.ms), status: search.status, error: search.ok ? undefined : search.text },
      notes: ['默认 profile（dsh-base + dsh-web-app 的 openAt: never）下内容搜索是关闭的；上面的 error 是产品原文。'],
    }
    emit(result, out)
  } finally {
    await stopHost(host)
  }
}

// measureOnce 量一条一元调用，返回 { ms, bytes }。
async function measureOnce(connection, method, args) {
  const result = await rpc(connection, method, args)
  if (!result.ok) throw new Error(`${method} 失败：status=${result.status} ${result.text ?? ''}`)
  return { ms: round(result.ms), bytes: result.bytes }
}

// ---------- 输出 ----------

function emit(result, out) {
  const text = JSON.stringify(result, null, 2)
  if (out) {
    fs.mkdirSync(path.dirname(out), { recursive: true })
    fs.writeFileSync(out, text + '\n')
  }
  process.stdout.write(text + '\n')
}

function hostInfo() {
  const cpus = os.cpus()
  return { platform: os.platform(), release: os.release(), arch: os.arch(), cpuModel: cpus[0]?.model ?? 'unknown', cpuCount: cpus.length, totalMemKb: Math.round(os.totalmem() / 1024), loadavg: os.loadavg() }
}

const commands = { cold: coldCommand, session: sessionCommand, rpc: rpcCommand, probe: probeCommand }
if (!commands[command]) {
  console.error(`用法：node tools/perf/measure.mjs <cold|session|rpc> [--flags]\n环境：${JSON.stringify(hostInfo())}`)
  process.exit(2)
}
await commands[command]()