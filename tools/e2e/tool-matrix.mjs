// 模型工具面的运行时对照：ZeoKeel 与已发布 DSH 各起一次**真实 web profile**，
// 用回环假 Messages 端点截下「模型请求体里的 tools 数组」，再逐字段比对。
//
//   make e2e-tool-matrix            # 构建 bin/zeokeel 后跑，报告写 docs/TOOL-MATRIX.md
//   node tools/e2e/tool-matrix.mjs  # 同上；出现**真实缺陷**即非零退出
//   KEEP=1 node tools/e2e/tool-matrix.mjs       # 保留临时树（两侧 home、日志、请求体）
//   ZK_TOOL_MATRIX_MODES=default,plan node ...  # 只跑部分模式
//   ZK_TOOL_MATRIX_MD=/dev/null node ...        # 只跑不落报告
//
// 为什么必须「运行时」取：工具面的顺序、描述原文、input_schema 细节，以及 plan 模式
// 与 agent preset 对目录的影响，全是运行时组合出来的（Loader 行顺序 + preset 声明 +
// 会话状态），读源码只能看到片段。脚本对两侧用**同一段流程**取同一种证据：
//
//   空 HOME → 起 `--profile web` → 令牌登录 → session/create（cwd=同一 workspace）
//   → （plan 模式先跑一轮让 Agent 存在，再 `/plan`）→ 发一轮 prompt（假模型先调一次
//   read，再收尾）→ 记下**每一步请求**的 tools 数组 → 关宿主。
//
// 每一步都记（不止第一步），所以「分批/数量」也是运行时事实：同一轮里第二步的工具
// 目录是否与第一步相同、plan 模式是否只多 exit_plan_mode、preset 是否换掉整份目录。
//
// 差异分三类（docs/TOOL-MATRIX.md 逐条标注）：
//   无差异          —— 逐字节相同（本机 HOME/工作区/端口这类两侧必然不同的串先归一化）
//   有意 Go 差异    —— ACCEPTED 表里登记过的偏差（带 PARITY 出处），不影响退出码
//   真实缺陷        —— 既非登记偏差也未在 ACCEPTED 里解释；脚本非零退出，须修根因
// 另有一节「DSH 版本偏移」：已发布 DSH 自己就有多个版本在跑（0.2.2-rc.5 与
// 0.2.3-alpha.3），把两个 DSH 相互比出的差异单列，避免把版本差异误记成 ZeoKeel 的账。
//
// 环境：
//   ZEOKEEL_BIN            被测宿主（默认 <repo>/bin/zeokeel）
//   DSH_BIN                参照用的已发布 DSH（默认自动找：全局 dsh + 本仓 frontend
//                          依赖里的发布产物；参照默认取与 frontend 依赖**同版本**的那份）
//   ZK_TOOL_MATRIX_DSH_EXTRA 逗号分隔的额外 DSH（多一列版本对照）
//   ZK_TOOL_MATRIX_REF     指定参照宿主的 label（见运行首行打印）
//   ZEOKEEL_E2E_TMP        临时根（默认 <repo>/.local/e2e）
//   KEEP=1                 保留临时树
import { spawn } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { startMessagesMock } from './messages-mock.mjs'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const binPath = path.resolve(repoRoot, process.env.ZEOKEEL_BIN ?? path.join('bin', 'zeokeel'))
const stamp = new Date().toISOString().replace(/[:.]/g, '-')
const tmpRoot = process.env.ZEOKEEL_E2E_TMP ?? path.join(repoRoot, '.local', 'e2e')
const runRoot = path.join(tmpRoot, `tool-matrix-${stamp}`)
const workspaceDir = path.join(runRoot, 'workspace')
const helloPath = path.join(workspaceDir, 'hello.txt')
const mcpServerPath = path.join(runRoot, 'mcp-echo-server.mjs')

const fakeKey = 'sk-e2e-tool-matrix-fake'
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

// 模式矩阵：
//   default —— 默认会话（默认 preset）；
//   plan    —— `/plan` 计划模式（exit_plan_mode 以 tool_addition 注入，占位在 tools 末尾）；
//   minimal —— 一个 agent preset；
//   ptc     —— 另一个 preset（「只给 run_code + 生成 SDK」的呈现形态）；
//   mcp     —— 默认会话 + 一个本地回环 stdio MCP server（工具名/顺序/描述/inputSchema
//              都由 MCP server 提供，是工具面里最容易被实现差异影响的一块）；
//   mcp-lazy —— 同一个 server 但 `toolLoading: on-demand`：模型只看到「加载器」工具，
//              加载器的 parameters 是宿主自己声明的（另一处容易漂的 schema）。
const ALL_MODES = ['default', 'plan', 'minimal', 'ptc', 'mcp', 'mcp-lazy']
// PRESET_MODES 里的模式通过 session/create 的 agentPreset 选择（其余模式用默认 preset）。
const PRESET_MODES = new Set(['minimal', 'ptc'])
const modes = (process.env.ZK_TOOL_MATRIX_MODES ?? ALL_MODES.join(','))
  .split(',')
  .map(value => value.trim())
  .filter(Boolean)

const CLASS = {
  SAME: '无差异',
  PARITY: '有意 Go 差异',
  DEFECT: '真实缺陷',
  ERROR: '取证失败',
}

// FIXED_DEFECTS 记录**本轮对照发现并已修掉**的真实缺陷：报告是生成物，留不下历史，
// 所以已修条目写在这里，renderMarkdown 会把它们排成「已修」一节（修完的差异不会再出现在
// 上面的比对里，这一节是它的台账）。
const FIXED_DEFECTS = [
  {
    tools: '`list_mcp_resources` / `list_mcp_resource_templates` / `read_mcp_resource`',
    field: '`input_schema.additionalProperties`',
    detail:
      'ZeoKeel 的参数 schema 是手写字面量，多了 `"additionalProperties": false`；DSH 的 `parameters` 记录经投影只产出 `{type, properties, required}`（隐式开放对象）。' +
      '模型因此看到比 DSH 更严的 schema（多一个非法参数会被客户端挡掉而不是交给工具执行）。',
    fix: '`packages/mcp/mcp-resources/tools.go`：三个工具的 parameters 改走 `tools.ParameterSchemaSpecToJsonSchema` 投影，不再手写 JSON。',
  },
  {
    tools: '`mcp__<server>__load_tools`（`toolLoading: on-demand` 的加载器）',
    field: '`input_schema`（同类的字面量漂移：多了 `additionalProperties: false`，且 `description`/`items` 键序与投影不一致）',
    detail: '同一根因的另一处：加载器工具的 parameters 也是手写字面量。',
    fix: '`packages/mcp/mcp-client/tool_loading.go`：改为投影产出（静态 schema 用 `mustEncodeParameters` 在包初始化时算一次）。',
  },
]

// ACCEPTED 是「已知且有意的偏差」登记表：键是 `工具名` 或 `工具名|字段`，
// 未登记的差异一律按真实缺陷处理（脚本非零退出）。每条都要能指到 PARITY/源码依据。
const ACCEPTED = []

let mock = null

// pendingToolCalls 是假模型的“本轮还要发哪些工具调用”队列：取证轮排两个 read
// （第一个成功、第二个参数非法），所以同一轮里会出现三个请求，既能看出工具目录在步与步
// 之间是否变化，也能比对成功与失败两条工具结果的 meta；预热轮排空（直接收尾，只为让
// commands/execute 找得到活着的 Agent）。
const pendingToolCalls = { queue: [] }

// ---------- 基础工具 ----------


function versionOf(bin, args) {
  return new Promise(resolve => {
    const child = spawn(bin, [...args, '--version'], { stdio: ['ignore', 'pipe', 'pipe'] })
    let output = ''
    child.stdout.on('data', chunk => {
      output += chunk.toString('utf8')
    })
    child.stderr.on('data', chunk => {
      output += chunk.toString('utf8')
    })
    child.once('error', () => resolve(''))
    child.once('exit', () => resolve(output.trim().split('\n')[0] ?? ''))
  })
}

// frontendDshVersion 读 ZeoKeel 内嵌前端所对应的 DSH 发布版本（参照版本的口径）。
function frontendDshVersion() {
  for (const relative of ['frontend/node_modules/@deepseek-ai/dsh/package.json', 'frontend/package.json']) {
    const file = path.join(repoRoot, relative)
    if (!fs.existsSync(file)) continue
    try {
      const parsed = JSON.parse(fs.readFileSync(file, 'utf8'))
      if (relative.endsWith('dsh/package.json')) return parsed.version ?? null
      const pinned = parsed.dependencies?.['@deepseek-ai/dsh'] ?? parsed.devDependencies?.['@deepseek-ai/dsh']
      if (typeof pinned === 'string') return pinned.replace(/^[~^]/, '')
    } catch {
      // 忽略，继续找下一个
    }
  }
  return null
}

// detectDshBinaries 找可用的已发布 DSH：全局 CLI + 本仓 frontend 依赖里的发布产物 + 额外指定。
function detectDshBinaries() {
  const found = []
  const explicit = process.env.DSH_BIN
  if (explicit) found.push({ label: `dsh:${explicit}`, bin: explicit, args: [], version: null })
  if (found.length === 0) {
    for (const candidate of ['/root/.nvm/versions/node/v24.16.0/bin/dsh', '/usr/local/bin/dsh', '/usr/bin/dsh']) {
      if (fs.existsSync(candidate)) {
        found.push({ label: 'dsh[global]', bin: candidate, args: [], version: null })
        break
      }
    }
    const local = path.join(repoRoot, 'frontend', 'node_modules', '@deepseek-ai', 'dsh', 'lib', 'bin.js')
    if (fs.existsSync(local)) {
      found.push({ label: 'dsh[frontend-dep]', bin: process.execPath, args: [local], version: null })
    }
  }
  const extra = (process.env.ZK_TOOL_MATRIX_DSH_EXTRA ?? '')
    .split(',')
    .map(value => value.trim())
    .filter(Boolean)
  for (const value of extra) {
    if (found.some(row => row.bin === value)) continue
    found.push({ label: `dsh[extra:${path.basename(value)}]`, bin: value, args: [], version: null })
  }
  return found
}

// ---------- 宿主进程 ----------

// startHost 起一个真实 web profile 宿主：HOME 指向本次运行的空目录，
// 模型凭据指回本机假端点（不触外网、不用真 key）。
function startHost(entry, homeDir, logLabel) {
  const homeVar = entry.kind === 'zeokeel' ? 'ZEOKEEL_HOME' : 'DSH_HOME'
  const args = [...entry.args, '--profile', 'web', '--host', '127.0.0.1', '--port', '0', '--no-open']
  const child = spawn(entry.bin, args, {
    cwd: repoRoot,
    env: {
      ...process.env,
      HOME: homeDir,
      [homeVar]: homeDir,
      TMPDIR: path.join(runRoot, 'tmp'),
      XDG_CACHE_HOME: path.join(homeDir, '.cache'),
      DEEPSEEK_BASE_URL: mock.baseURL,
      DEEPSEEK_API_KEY: fakeKey,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  let output = ''
  const append = chunk => {
    output += chunk.toString('utf8')
  }
  child.stdout.on('data', append)
  child.stderr.on('data', append)
  const exited = new Promise(resolve => child.once('exit', (code, signal) => resolve({ code, signal })))
  const logFile = path.join(runRoot, `${logLabel}.log`)
  fs.writeFileSync(logFile, '')
  const flush = () => fs.writeFileSync(logFile, output)
  return { child, output: () => output, exited, flush, logFile }
}

async function waitForLoginUrl(host, timeoutMs = 180000) {
  const deadline = Date.now() + timeoutMs
  for (;;) {
    const match = host.output().match(/https?:\/\/127\.0\.0\.1:\d+\/\?token=[A-Za-z0-9_-]+/)
    if (match) return match[0]
    if (Date.now() > deadline) {
      throw new Error(`等待宿主打印登录地址超时；宿主输出：\n${host.output().slice(-2000)}`)
    }
    await sleep(100)
  }
}

async function loginCookie(loginUrl) {
  const response = await fetch(loginUrl, { redirect: 'manual' })
  const setCookie = response.headers.getSetCookie?.() ?? []
  const raw = setCookie.length > 0 ? setCookie[0] : response.headers.get('set-cookie')
  if (!raw) throw new Error(`令牌登录没有下发会话 cookie（HTTP ${response.status}）`)
  return raw.split(';')[0]
}

async function stopHost(host) {
  if (!host) return
  host.flush()
  host.child.kill('SIGTERM')
  const settled = await Promise.race([host.exited, sleep(10000).then(() => 'timeout')])
  if (settled === 'timeout') host.child.kill('SIGKILL')
}

// ---------- Remote 一元调用 ----------

function makeCaller(baseUrl, cookie) {
  return async function call(method, args) {
    const response = await fetch(`${baseUrl}/api/${method}`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', cookie },
      body: JSON.stringify({
        type: 'client-request',
        rpcId: `tool-matrix-${method}-${Math.random().toString(16).slice(2, 8)}`,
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
}

const okOf = envelope => envelope?.body?.result?.ok === true

// ---------- 一次捕获 ----------

function recordedTools(body) {
  // tool_addition 是「本轮中途才加入目录」的工具（plan 模式的 exit_plan_mode 就是这么
  // 出现的）：它不在 tools 数组里，而是在消息块里随请求带上。原样留着比对。
  const additions = []
  for (const message of Array.isArray(body?.messages) ? body.messages : []) {
    for (const block of Array.isArray(message?.content) ? message.content : []) {
      if (block?.type === 'tool_addition') additions.push(block)
    }
  }
  return {
    tools: Array.isArray(body?.tools) ? body.tools : [],
    toolAdditions: additions,
    toolChoice: body?.tool_choice ?? null,
    parallelToolCalls: body?.parallel_tool_calls ?? null,
    maxTokens: body?.max_tokens ?? null,
    model: body?.model ?? null,
  }
}

// captureOne 取一个 (宿主 × 模式) 的工具面：每一“步”一条记录。
async function captureOne(entry, mode) {
  const shortLabel = entry.label.replace(/[^a-zA-Z0-9]+/g, '-').replace(/^-|-$/g, '')
  const label = `${shortLabel}-${mode}`
  const homeDir = path.join(runRoot, `home-${label}`)
  fs.mkdirSync(homeDir, { recursive: true })
  const result = {
    kind: entry.kind,
    host: entry.label,
    version: entry.version,
    mode,
    ok: false,
    presets: null,
    agentPreset: null,
    error: null,
    homeDir,
    steps: [],
  }
  let host = null
  try {
    host = startHost(entry, homeDir, label)
    const loginUrl = await waitForLoginUrl(host)
    const baseUrl = loginUrl.split('/?token=')[0]
    const cookie = await loginCookie(loginUrl)
    const call = makeCaller(baseUrl, cookie)

    // 预设名录（上下文：两侧是否 compose 了同一份 roster）
    const listed = await call('agentPresets/list', {})
    if (okOf(listed)) {
      const rows = listed.body.result.value?.presets ?? []
      result.presets = rows.map(row => ({
        id: row.id ?? row.agentPreset ?? null,
        isDefault: row.isDefault ?? row.default ?? null,
      }))
    }

    // mcp 模式：先经设置注册一个本地回环 stdio MCP server（工具面由它提供），
    // 两侧写的是同一份 server 定义，所以 MCP 工具的名字/顺序/描述可以直接比。
    if (mode === 'mcp' || mode === 'mcp-lazy') {
      const described = await call('settings/describe', null)
      const namespace = described.body?.result?.value?.namespaces?.find(item => item.ns === 'mcp-manager')
      if (namespace === undefined) throw new Error('设置里没有 mcp-manager 命名空间')
      const registered = await call('settings/update', {
        ns: 'mcp-manager',
        patch: {
          servers: {
            'tool-matrix-echo': {
              transport: 'stdio',
              command: process.execPath,
              args: [mcpServerPath],
              enabled: true,
              toolLoading: mode === 'mcp-lazy' ? 'on-demand' : 'eager',
            },
          },
        },
        expectedRevision: namespace.revision,
      })
      if (!okOf(registered)) throw new Error(`MCP server 注册被拒：${JSON.stringify(registered.body?.result ?? registered.text).slice(0, 300)}`)
    }

    const createArgs = { request: { cwd: workspaceDir } }
    if (PRESET_MODES.has(mode)) createArgs.request.agentPreset = mode
    const created = await call('session/create', createArgs)
    if (!okOf(created)) {
      throw new Error(`session/create 被拒：${JSON.stringify(created.body?.result ?? created.text).slice(0, 400)}`)
    }
    const sessionId = created.body.result.value.sessionId
    result.agentPreset = created.body.result.value.agentPreset ?? null

    const prompt = text =>
      call('session/prompt', {
        request: {
          requestId: `tm-${Date.now()}-${Math.random().toString(16).slice(2, 6)}`,
          sessionId,
          mode: 'queue',
          content: [{ type: 'text', text }],
        },
      })

    // mcp 模式：MCP 客户端起得有快有慢，先跑若干轮纯文本预热，直到假端点看到的工具清单里
    // 出现 MCP 工具；预热轮不调工具（queue 为空），只用来等挂载完成。
    if (mode === 'mcp' || mode === 'mcp-lazy') {
      pendingToolCalls.queue = []
      const wanted = mode === 'mcp-lazy' ? 'mcp__tool-matrix-echo__load_tools' : 'mcp__tool-matrix-echo__echo'
      let ready = false
      for (let attempt = 0; attempt < 15 && !ready; attempt += 1) {
        const warm = await prompt('预热：等 MCP 工具挂上。')
        if (!okOf(warm)) throw new Error(`MCP 预热 prompt 被拒：${JSON.stringify(warm.body?.result ?? warm.text).slice(0, 300)}`)
        await waitForQuiet(mock, mock.requests.length, 800)
        const seen = mock.requests
          .flatMap(record => (record.body?.tools ?? []).map(tool => tool.name))
        ready = seen.includes(wanted)
        if (!ready) await sleep(1000)
      }
      if (!ready) throw new Error(`MCP 工具 ${wanted} 没有出现在工具清单里（server 未挂上）`)
    }

    // plan 模式要先有活着的 Agent 才能执行 /plan（commands/execute 的 agent lookup）。
    if (mode === 'plan') {
      pendingToolCalls.queue = []
      const warm = await prompt('先跑一轮，建立 Agent。')
      if (!okOf(warm)) throw new Error(`预热 prompt 被拒：${JSON.stringify(warm.body?.result ?? warm.text).slice(0, 300)}`)
      await waitForQuiet(mock, mock.requests.length)
      const planned = await call('commands/execute', { agentId: sessionId, line: '/plan', submittedAttachments: [] })
      if (!okOf(planned)) throw new Error(`/plan 被拒：${JSON.stringify(planned.body?.result ?? planned.text).slice(0, 300)}`)
    }

    const before = mock.requests.length
    // 四步工具调用，覆盖「成功/失败/搜索类」三类工具结果（presenter/meta 的运行时可观测
    // 部分就是 tool/result 的 meta 与失败身份）：
    //   1 成功读文件（meta 有 path/offset/lines/totalLines）
    //   2 故意用错参数名（走 INVALID_ARGS 错误路径）
    //   3 grep（meta 有匹配集）
    //   4 glob（meta 有路径集）
    pendingToolCalls.queue = [
      { name: 'read', input: { file_path: helloPath } },
      { name: 'read', input: { path: helloPath } },
      { name: 'grep', input: { pattern: 'hello', include: '*.txt' } },
      { name: 'glob', input: { pattern: '**/*.txt' } },
    ]
    const accepted = await prompt(`工具清单对照取证：请在 hello.txt 上走一遍。\n\n<!--tool-matrix-${label}-->`)
    if (!okOf(accepted)) throw new Error(`session/prompt 被拒：${JSON.stringify(accepted.body?.result ?? accepted.text).slice(0, 300)}`)
    await waitForSteps(mock, before, 5)
    const turnRequests = mock.requests.slice(before)
    // 取证落盘：每条请求的摘要（不含完整消息体，体积可控），便于事后解释「为什么只有一步」。
    fs.writeFileSync(
      path.join(runRoot, `requests-${label}.json`),
      JSON.stringify(
        turnRequests.map((record, index) => ({
          index,
          method: record.method,
          path: record.path,
          tools: (record.body?.tools ?? []).length,
          messages: (record.body?.messages ?? []).length,
          blockTypes: (record.body?.messages ?? []).flatMap(message =>
            (Array.isArray(message?.content) ? message.content : []).map(block => block?.type ?? typeof block),
          ),
          usage: record.body?.messages?.length ?? 0,
        })),
        null,
        1,
      ),
    )
    if (process.env.KEEP === '1') {
      fs.writeFileSync(path.join(runRoot, `bodies-${label}.json`), JSON.stringify(turnRequests.map(record => record.body), null, 1))
    }
    result.steps = turnRequests
      .filter(record => (record.body?.tools ?? []).length > 0)
      .map((record, index) => ({ step: index, ...recordedTools(record.body) }))
    if (result.steps.length === 0) throw new Error('假端点没有收到任何带 tools 的请求（模型请求没发出去？）')

    // 工具事件（tool/call + tool/result）：这一层是「presenter/meta」里运行时能观测到的
    // 部分——调用参数与结果 meta 是 UI 卡片和回放渲染的素材，两侧必须同形。
    const events = await call('session/events', { request: { address: { kind: 'session', sessionId } } })
    if (okOf(events)) {
      const records = events.body.result.value?.records ?? []
      result.journal = records.map(record => record.event).filter(Boolean)
    }
    result.ok = true
  } catch (error) {
    result.error = String(error?.message ?? error)
  } finally {
    await stopHost(host)
  }
  return result
}

// waitForQuiet 等到假端点安静下来（预热轮只需要它跑完，不断言内容）。
async function waitForQuiet(mock, from, quietMs = 1200, timeoutMs = 30000) {
  const deadline = Date.now() + timeoutMs
  let lastCount = -1
  let quietSince = null
  while (Date.now() < deadline) {
    const count = mock.requests.length
    if (count > from && count === lastCount) {
      quietSince ??= Date.now()
      if (Date.now() - quietSince >= quietMs) return
    } else if (count !== lastCount) {
      quietSince = null
    }
    lastCount = count
    await sleep(100)
  }
}

// waitForSteps 等到截获到 need 个带 tools 的请求（宿主实现不同可能只走一步，不算错）。
async function waitForSteps(mock, from, need, timeoutMs = 45000) {
  const deadline = Date.now() + timeoutMs
  const countWithTools = () =>
    mock.requests.slice(from).filter(record => (record.body?.tools ?? []).length > 0).length
  while (Date.now() < deadline) {
    if (countWithTools() >= need) {
      await sleep(400)
      return true
    }
    await sleep(100)
  }
  return false
}

// ---------- 归一化与比对 ----------

// normalizeText 抹平两侧必然不同的本机串：HOME、工作区、假端点端口。
function normalizeText(text, homeDir) {
  let out = text
  if (homeDir) out = out.split(homeDir).join('<HOME>')
  out = out.split(workspaceDir).join('<WORKSPACE>')
  if (mock?.baseURL) out = out.split(mock.baseURL).join('<MODEL_BASE>')
  out = out.replace(/127\.0\.0\.1:\d{2,5}/g, '127.0.0.1:<PORT>')
  return out
}

function deepNormalize(value, homeDir) {
  if (typeof value === 'string') return normalizeText(value, homeDir)
  if (Array.isArray(value)) return value.map(item => deepNormalize(item, homeDir))
  if (value && typeof value === 'object') {
    const out = {}
    for (const [key, item] of Object.entries(value)) out[key] = deepNormalize(item, homeDir)
    return out
  }
  return value
}

// canonicalize 把 JSON Schema 归一化成键序无关的稳定形态（语义等价判断的基础）。
function canonicalize(value) {
  if (Array.isArray(value)) return value.map(canonicalize)
  if (value && typeof value === 'object') {
    const out = {}
    for (const key of Object.keys(value).sort()) out[key] = canonicalize(value[key])
    return out
  }
  return value
}

const stableString = value => JSON.stringify(canonicalize(value))
const sameJson = (left, right) => stableString(left) === stableString(right)

// normalizeCaptures 先归一化再比对（HOME 路径里含宿主标签，必须每侧用自己的 home）。
function normalizeCaptures(captures) {
  for (const row of captures) {
    for (const step of row.steps ?? []) {
      step.toolAdditions = deepNormalize(step.toolAdditions ?? [], row.homeDir)
      step.tools = step.tools.map(tool => ({
        name: tool.name,
        description: tool.description ?? '',
        input_schema: deepNormalize(tool.input_schema ?? null, row.homeDir),
        defer_loading: tool.defer_loading,
        keys: Object.keys(tool).sort().join(','),
      }))
    }
  }
}

function firstCharDiff(left, right) {
  const a = [...left]
  const b = [...right]
  const limit = Math.min(a.length, b.length)
  for (let index = 0; index < limit; index += 1) if (a[index] !== b[index]) return index
  return a.length === b.length ? -1 : limit
}

function excerpt(text, at, radius = 80) {
  const points = [...text]
  const start = Math.max(0, at - radius)
  const end = Math.min(points.length, at + radius)
  return `${start > 0 ? '…' : ''}${points.slice(start, end).join('')}${end < points.length ? '…' : ''}`
}

// comparePair 逐字段比对同一个模式的 ZeoKeel 与参照 DSH。
function comparePair(left, right, labels = { left: 'ZeoKeel', right: 'DSH' }) {
  const entries = []
  const leftName = labels.left
  const rightName = labels.right
  const leftTools = left.steps[0]?.tools ?? []
  const rightTools = right.steps[0]?.tools ?? []
  const leftNames = leftTools.map(tool => tool.name)
  const rightNames = rightTools.map(tool => tool.name)

  // 1 名称集合与顺序
  if (!sameJson(leftNames, rightNames)) {
    const missing = rightNames.filter(name => !leftNames.includes(name))
    const extra = leftNames.filter(name => !rightNames.includes(name))
    const sameSet = missing.length === 0 && extra.length === 0
    const detail = sameSet
      ? `顺序不同：\n  ${leftName}（${leftNames.length}）：${leftNames.join(' → ')}\n  ${rightName}（${rightNames.length}）：${rightNames.join(' → ')}`
      : [
          missing.length > 0 ? `${rightName} 有、${leftName} 无：${missing.join(',')}` : '',
          extra.length > 0 ? `${leftName} 多出：${extra.join(',')}` : '',
        ]
          .filter(Boolean)
          .join('\n')
    entries.push({ kind: '名称/顺序', field: 'names', detail, missing, extra, sameSet })
  }

  // 2 每个共同工具的定义（name 之外的每个字段）
  for (const name of leftNames.filter(item => rightNames.includes(item))) {
    const mine = leftTools.find(tool => tool.name === name)
    const theirs = rightTools.find(tool => tool.name === name)
    const fields = []
    if (mine.description !== theirs.description) fields.push('description')
    if (!sameJson(mine.input_schema, theirs.input_schema)) fields.push('input_schema')
    else if (JSON.stringify(mine.input_schema ?? null) !== JSON.stringify(theirs.input_schema ?? null)) fields.push('input_schema(键序)')
    if (JSON.stringify(mine.defer_loading ?? null) !== JSON.stringify(theirs.defer_loading ?? null)) fields.push('defer_loading')
    if (mine.keys !== theirs.keys) fields.push(`字段集(${mine.keys} vs ${theirs.keys})`)
    if (fields.length === 0) continue
    let detail = ''
    if (fields.includes('description') || fields.includes('input_schema') || fields.includes('input_schema(键序)')) {
      const at = firstCharDiff(mine.description, theirs.description)
      detail = at >= 0
        ? `description 首个差异在第 ${at} 字\n  ${leftName}：${excerpt(mine.description, at)}\n  ${rightName}：${excerpt(theirs.description, at)}`
        : `description 相同，input_schema 不同\n  ${leftName}：${stableString(mine.input_schema).slice(0, 500)}\n  ${rightName}：${stableString(theirs.input_schema).slice(0, 500)}`
    }
    entries.push({ kind: `工具 ${name}`, field: `tool:${fields.join(',')}`, fields, detail })
  }

  // 2b 后续每一步的工具面（第 1 步已在上面逐工具比过；这里逐字节比整份数组，
  //    含该步的 tool_choice/tool_addition，防止「只有后面某一步不一样」被漏掉）。
  const stepsOf = row => (row.steps ?? []).map(step => ({
    tools: step.tools,
    toolChoice: step.toolChoice ?? null,
    parallelToolCalls: step.parallelToolCalls ?? null,
    toolAdditions: step.toolAdditions ?? [],
  }))
  const leftSteps = stepsOf(left)
  const rightSteps = stepsOf(right)
  for (let index = 1; index < Math.max(leftSteps.length, rightSteps.length); index += 1) {
    const mine = leftSteps[index]
    const theirs = rightSteps[index]
    if (stableString(mine) === stableString(theirs)) continue
    entries.push({
      kind: `第 ${index + 1} 步工具面`,
      field: `step:${index}`,
      detail:
        `  ${leftName}：${mine === undefined ? '（没有这一步）' : `${mine.tools.length} 工具 / tool_choice ${stableString(mine.toolChoice)}`}` +
        `\n  ${rightName}：${theirs === undefined ? '（没有这一步）' : `${theirs.tools.length} 工具 / tool_choice ${stableString(theirs.toolChoice)}`}`,
    })
    // 后续步骤通常是同一处差异的重复（整份数组都不同），只报第一处，报告才读得下去。
    if (index + 1 < Math.max(leftSteps.length, rightSteps.length)) {
      entries.push({ kind: '后续步骤工具面', field: `step:${index}+`, detail: '  同一处差异在本次轮次的后续步骤里持续（不再逐条展开）。' })
    }
    break
  }

  // 3 分批/数量：同一轮里每一步的工具数
  const shape = row => (row.steps ?? []).map((step, index) => `${index + 1}:${step.tools.length}`).join(' ')
  if (shape(left) !== shape(right)) {
    entries.push({ kind: '分批/数量', field: 'batching', detail: `每步工具数\n  ${leftName}：${shape(left)}\n  ${rightName}：${shape(right)}` })
  }

  // 4 本轮中途注入的工具（messages 里的 tool_addition 块）
  const additions = row => stableString(row.steps[0]?.toolAdditions ?? [])
  if (additions(left) !== additions(right)) {
    entries.push({
      kind: '工具注入（tool_addition）',
      field: 'tool_additions',
      detail: `  ${leftName}：${additions(left).slice(0, 600)}\n  ${rightName}：${additions(right).slice(0, 600)}`,
    })
  }

  // 5 工具事件（presenter/meta 的运行时可观测部分）
  const leftEvents = stableString(toolEvents(left))
  const rightEvents = stableString(toolEvents(right))
  if (leftEvents !== rightEvents) {
    const detailHead = (text) => text.slice(0, 900)
    entries.push({
      kind: '工具事件（tool/call + tool/result）',
      field: 'tool_events',
      detail: `  ${leftName}：${detailHead(leftEvents)}\n  ${rightName}：${detailHead(rightEvents)}`,
    })
  }

  // 6 tool_choice 一类请求字段
  const choice = row => stableString({ tool_choice: row.steps[0]?.toolChoice ?? null, parallel_tool_calls: row.steps[0]?.parallelToolCalls ?? null })
  if (choice(left) !== choice(right)) {
    entries.push({ kind: 'tool_choice', field: 'tool_choice', detail: `  ${leftName}：${choice(left)}\n  ${rightName}：${choice(right)}` })
  }

  return { entries, leftTools, rightTools }
}

// toolEvents 从会话时间线里摘出工具事件（tool/call 与 tool/result），抹掉两侧必然不同的
// callId / seq / 时间戳，只留可比的字段（name、arguments、error、meta、结果块类型）。
function toolEvents(row) {
  const calls = []
  const results = []
  for (const event of row.journal ?? []) {
    if (event.type === 'tool/call') {
      let parsed = null
      try {
        parsed = JSON.parse(event.data?.arguments ?? 'null')
      } catch {
        parsed = event.data?.arguments ?? null
      }
      calls.push({ name: event.data?.name ?? null, arguments: deepNormalize(parsed, row.homeDir) })
    } else if (event.type === 'tool/result') {
      const message = event.data?.message ?? {}
      const blocks = (Array.isArray(message.content) ? message.content : []).map(block => {
        const out = { type: block?.type ?? null }
        if (typeof block?.text === 'string') {
          out.text = normalizeText(block.text, row.homeDir)
        }
        return out
      })
      results.push({
        error: deepNormalize(event.data?.error ?? null, row.homeDir),
        meta: deepNormalize(event.data?.meta ?? null, row.homeDir),
        blocks,
      })
    }
  }
  return { calls, results }
}

// selfTest 给比对器做一次“注射检查”：构造两份只差一处的小捕获，断言比对照样报得出来。
// 没有这一步，「全绿」可能只是比对器没在干活。
function selfTest() {
  const tool = (name, description, schema) => ({ name, description, input_schema: schema, keys: 'description,input_schema,name' })
  const row = tools => ({
    kind: 'synthetic',
    host: 'synthetic',
    mode: 'default',
    homeDir: '/tmp/synthetic-home',
    ok: true,
    steps: [{ step: 0, tools, toolAdditions: [], toolChoice: null, parallelToolCalls: null }],
    journal: [],
  })
  const base = [tool('alpha', 'Alpha tool.', { properties: { a: { type: 'string' } }, type: 'object' }), tool('beta', 'Beta tool.', { type: 'object' })]
  const cases = [
    { name: '完全一致时不报差异', left: row(structuredClone(base)), right: row(structuredClone(base)), want: 0 },
    {
      name: 'description 改动被报出',
      left: row(structuredClone(base)),
      right: row([{ ...structuredClone(base[0]), description: 'Alpha tool!' }, structuredClone(base[1])]),
      want: 1,
      wantKind: '工具 alpha',
    },
    {
      name: 'schema 改动被报出',
      left: row(structuredClone(base)),
      right: row([structuredClone(base[0]), { ...structuredClone(base[1]), input_schema: { type: 'object', properties: { b: { type: 'number' } } } }]),
      want: 1,
      wantKind: '工具 beta',
    },
    {
      name: '顺序不同被报出',
      left: row(structuredClone(base)),
      right: row([structuredClone(base[1]), structuredClone(base[0])]),
      want: 1,
      wantKind: '名称/顺序',
    },
    {
      // 少一个工具同时会体现在「名称/顺序」和「分批/数量」两条上（每步工具数变了）。
      name: '缺工具被报出',
      left: row(structuredClone(base)),
      right: row([structuredClone(base[0])]),
      want: 2,
      wantKind: '名称/顺序',
    },
  ]
  const results = []
  for (const testCase of cases) {
    const compared = comparePair(testCase.left, testCase.right)
    const ok = compared.entries.length === testCase.want && (testCase.wantKind === undefined || compared.entries.some(entry => entry.kind === testCase.wantKind))
    results.push({ name: testCase.name, ok, entries: compared.entries.map(entry => entry.kind) })
  }
  return results
}

// acceptedFor 查 ACCEPTED 登记表：先按 `工具名|字段`，再按 `工具名`，最后按 `字段`。
function acceptedFor(kind, field) {
  const tool = kind.startsWith('工具 ') ? kind.slice('工具 '.length) : null
  const candidates = []
  if (tool && field) candidates.push(`${tool}|${field}`)
  if (tool) candidates.push(tool)
  if (field) candidates.push(field)
  candidates.push(kind)
  for (const key of candidates) {
    const hit = ACCEPTED.find(row => row.key === key)
    if (hit) return hit
  }
  return null
}

// ---------- 报告 ----------

function renderMarkdown(report) {
  const lines = []
  const push = (...items) => lines.push(...items)
  push('# 工具清单与 schema 的运行时对照', '')
  push('> 由 `make e2e-tool-matrix`（`tools/e2e/tool-matrix.mjs`）生成，勿手改。')
  push('> 取证：两侧各起**真实 web profile**，用回环假 Messages 端点截获模型请求体里的 `tools` 数组，逐字段比对。')
  push('')
  push(`生成时间：${report.generatedAt}`)
  push('')
  push('对照对象：')
  for (const row of report.hosts) push(`- ${row.role}：\`${row.label}\`${row.version ? `（${row.version}）` : ''}`)
  push('')
  push('（ZeoKeel 的 `--version` 报的是它对标的 DSH 版本，不是自己的产品版本号。）')
  push('')
  push(`差异归类用到的登记表在脚本的 \`ACCEPTED\` 里；未登记的差异一律算**真实缺陷**（脚本非零退出）。`)
  push('')

  // 结论
  push('## 结论', '')
  push(`- ZeoKeel 工具数：${report.summary.zeokeelTools}（\`${report.summary.primaryMode}\` 模式）`)
  push(`- 参照 DSH 工具数：${report.summary.referenceTools}（${report.summary.referenceLabel} ${report.summary.referenceVersion ?? ''}）`)
  push(`- 名称与顺序：${report.summary.orderSame ? '逐位一致' : '不一致（见下表）'}`)
  push(`- 无差异：${report.summary.same} 组；有意 Go 差异：${report.summary.parity} 条；真实缺陷：${report.summary.defects} 条`)
  push('')

  push('## 总览', '')
  push('| 模式 | ZeoKeel 工具数 | 参照 DSH 工具数 | 名称与顺序 | 描述/schema | 分批 | 注入 | 结果 meta | tool_choice | 结论 |')
  push('| --- | ---: | ---: | --- | --- | --- | --- | --- | --- | --- |')
  for (const row of report.pairs) {
    if (row.status === CLASS.ERROR) {
      push(`| \`${row.mode}\` | — | — | — | — | — | — | — | — | ${CLASS.ERROR}：${row.error ?? ''} |`)
      continue
    }
    const nameEntry = row.entries.find(entry => entry.kind === '名称/顺序')
    const defEntries = row.entries.filter(entry => entry.kind.startsWith('工具 '))
    const batchEntry = row.entries.find(entry => entry.kind === '分批/数量')
    const injectionEntry = row.entries.find(entry => entry.kind === '工具注入（tool_addition）')
    const eventEntry = row.entries.find(entry => entry.kind === '工具事件（tool/call + tool/result）')
    const choiceEntry = row.entries.find(entry => entry.kind === 'tool_choice')
    push(
      `| \`${row.mode}\` | ${row.leftCount} | ${row.rightCount} | ${nameEntry ? '不同' : '一致'} | ` +
        `${nameEntry ? '—' : defEntries.length === 0 ? '逐字节一致' : `${defEntries.length} 个工具不同`} | ` +
        `${batchEntry ? '不同' : '一致'} | ${injectionEntry ? '不同' : '一致'} | ${eventEntry ? '不同' : '一致'} | ${choiceEntry ? '不同' : '一致'} | ${row.status} |`,
    )
  }
  push('')

  // 工具 × 一致性（按参照顺序，ZeoKeel 专属的排在末尾）
  for (const row of report.pairs) {
    if (row.status === CLASS.ERROR) continue
    push(`## 工具 × 一致性 · 模式 \`${row.mode}\``, '')
    push(`参照：${report.summary.referenceLabel}；两侧每步工具数：ZeoKeel ${row.leftShapes} / DSH ${row.rightShapes}`)
    push('')
    const order = [...(row.rightTools ?? []).map(tool => tool.name)]
    for (const tool of row.leftTools ?? []) if (!order.includes(tool.name)) order.push(tool.name)
    push('| 顺序 | 工具 | DSH 位次 | ZeoKeel 位次 | defer_loading | description | input_schema | 结论 |')
    push('| ---: | --- | ---: | ---: | --- | --- | --- | --- |')
    order.forEach((name, index) => {
      const rightIndex = (row.rightTools ?? []).findIndex(tool => tool.name === name)
      const leftIndex = (row.leftTools ?? []).findIndex(tool => tool.name === name)
      const entry = row.entries.find(item => item.kind === `工具 ${name}`)
      const fields = entry?.fields ?? []
      const verdict = leftIndex < 0 ? '**ZeoKeel 缺**' : rightIndex < 0 ? '**ZeoKeel 多出**' : entry ? `${entry.resolution}` : '一致'
      const mineDefer = leftIndex < 0 ? null : (row.leftTools[leftIndex].defer_loading === true)
      const theirsDefer = rightIndex < 0 ? null : (row.rightTools[rightIndex].defer_loading === true)
      const deferCell = mineDefer === null || theirsDefer === null
        ? '—'
        : mineDefer === theirsDefer
          ? (mineDefer ? 'true（延迟加载）' : 'false')
          : (fields.includes('defer_loading') ? '**不同**' : '不同')
      push(
        `| ${index + 1} | \`${name}\` | ${rightIndex < 0 ? '—' : rightIndex + 1} | ${leftIndex < 0 ? '—' : leftIndex + 1} | ${deferCell} | ` +
          `${leftIndex < 0 || rightIndex < 0 ? '—' : fields.includes('description') ? '不同' : '逐字节一致'} | ` +
          `${leftIndex < 0 || rightIndex < 0 ? '—' : fields.includes('input_schema') ? '不同' : fields.includes('input_schema(键序)') ? '语义等价（键序不同）' : '逐字节一致'} | ${verdict} |`,
      )
    })
    const orderEntry = row.entries.find(entry => entry.kind === '名称/顺序')
    if (orderEntry && orderEntry.sameSet) push('', '集合一致、顺序不同（见「差异原文」）。')
    push('')
  }

  // presenter / meta 的运行时可观测层
  push('## presenter / meta', '')
  push('`presentCall` / `presentResult`（工具声明的卡片渲染意图）**不在模型请求里**：wire 请求的 tool 对象只有')
  push('`name`、`description`、`input_schema`（以及可选的 `defer_loading`）。两者在两侧都只被声明、没有运行时消费者，')
  push('所以这一层用三个**可运行时观测**的替身来对照：')
  push('')
  push('1. `defer_loading` 与 `tool_addition` 块（本轮中途注入的工具，plan 模式就是这样加入 `exit_plan_mode` 的）；')
  push('2. `tool/result` 事件的 `meta`（工具私有回放素材，UI 卡片与回放渲染都读它）；')
  push('3. `tool/result` 的失败身份（`error.name` / `error.code`）与结果文本块。')
  push('')
  push('| 模式 | 工具调用（按发生顺序） | ZeoKeel 结果 meta | 与参照一致 |')
  push('| --- | --- | --- | --- |')
  for (const row of report.pairs) {
    if (row.status === CLASS.ERROR) continue
    const calls = (row.toolCalls ?? []).map(call => `\`${call.name}\``).join(' → ')
    const metas = (row.resultMetas ?? []).map(meta => (meta === null ? '（无 meta）' : `\`${meta}\``)).join('；')
    const eventEntry = row.entries.find(entry => entry.kind === '工具事件（tool/call + tool/result）')
    push(`| \`${row.mode}\` | ${calls || '—'} | ${metas || '—'} | ${eventEntry ? '**不同**' : '一致'} |`)
  }
  push('')

  // 边界
  push('## 取证边界', '')
  push('- 覆盖：默认会话、`/plan` 计划模式、`minimal` 与 `ptc` 两个 agent preset（`ptc` 是「只给 `run_code` + 生成 SDK」的呈现形态）。')
  push('- 每次取证都跑同一轮四步工具调用（成功读取、非法参数、grep、glob），所以工具事件与 meta 是真实执行结果。')
  push('- 归一化：两侧各自的 HOME、工作区绝对路径、回环端口替换成占位符后再逐字节比（描述里会带这些本机串）。')
  push('- 不覆盖：MCP server 注册的工具（需要两侧配置同一份 server 列表）、第三方插件加的工具、用户自定义 skill 目录。')
  push('- 不覆盖：请求体里 `tools` 之外的部分（system 提示、messages、thinking 等，属线格式审计）。')
  push('')

  // 差异原文
  const withEntries = report.pairs.filter(row => row.status !== CLASS.ERROR && row.entries.length > 0)
  push('## 差异原文', '')
  if (withEntries.length === 0) push('逐字段无差异。', '')
  for (const row of withEntries) {
    push(`### 模式 \`${row.mode}\`（${row.status}）`, '')
    for (const entry of row.entries) {
      push(`- **${entry.kind}**${entry.resolution ? ` → ${entry.resolution}` : ''}`)
      if (entry.detail) push('  ```', ...entry.detail.split('\n').map(line => `  ${line}`), '  ```')
    }
    push('')
  }

  // 已修缺陷台账
  if (FIXED_DEFECTS.length > 0) {
    push('## 已修的真实缺陷（本轮对照发现，已修）', '')
    push('这些差异在**修完之后**已经不再出现于上面的比对里；留着是为了让台账可查。', '')
    push('| # | 工具 | 差异字段 | 现象与影响 | 修法（最小根因） |')
    push('| ---: | --- | --- | --- | --- |')
    FIXED_DEFECTS.forEach((row, index) => {
      push(`| ${index + 1} | ${row.tools} | ${row.field} | ${row.detail} | ${row.fix} |`)
    })
    push('')
  }

  // 登记表
  push('## 登记表（ACCEPTED）', '')
  if (ACCEPTED.length === 0) {
    push('（空：当前没有任何登记偏差，所有差异都必须为 0。）')
  } else {
    push('| 键 | 类别 | 说明 | 依据 |')
    push('| --- | --- | --- | --- |')
    for (const row of ACCEPTED) push(`| \`${row.key}\` | ${row.class} | ${row.note} | ${row.ref ?? '—'} |`)
  }
  push('')

  // 版本偏移
  push('## DSH 版本偏移（参照自身多版本）', '')
  if (report.skew.length === 0) {
    push('只有一个参照版本，无版本偏移。')
  } else {
    for (const row of report.skew) {
      push(`### \`${row.labelA}\` vs \`${row.labelB}\` · 模式 \`${row.mode}\``, '')
      if (row.error) {
        push(`取证失败：${row.error}`, '')
        continue
      }
      push(`两侧每步工具数：${row.shapesA} / ${row.shapesB}；差异 ${row.entries.length} 条。`, '')
      for (const entry of row.entries) {
        push(`- **${entry.kind}**${entry.fields ? `（${entry.fields.join('、')}）` : ''}`)
        if (entry.detail) push('  ```', ...entry.detail.split('\n').map(line => `  ${line}`), '  ```')
      }
      push('')
    }
  }

  // 预设名录
  push('## Agent preset 名录（运行时）', '')
  push('| 宿主 | 模式 | `agentPresets/list` | 本次 session 的 preset |')
  push('| --- | --- | --- | --- |')
  for (const row of report.captures) {
    push(
      `| ${row.host} | \`${row.mode}\` | ${row.presets === null ? '（无该 Remote）' : row.presets.map(preset => `${preset.id}${preset.isDefault ? '（默认）' : ''}`).join(', ') || '（空）'} | ${row.agentPreset ?? '—'} |`,
    )
  }
  push('')
  push('## 复现', '')
  push('```sh')
  push('make e2e-tool-matrix                 # 全模式')
  push('ZK_TOOL_MATRIX_MODES=default make e2e-tool-matrix')
  push('KEEP=1 node tools/e2e/tool-matrix.mjs # 保留临时树与截获的请求体')
  push('```')
  push('')
  return `${lines.join('\n')}\n`
}

// ---------- main ----------

async function main() {
  if (!fs.existsSync(binPath)) {
    console.error(`tool-matrix: 找不到宿主可执行文件 ${binPath}（先 make build，或设 ZEOKEEL_BIN）`)
    process.exitCode = 2
    return
  }
  fs.mkdirSync(workspaceDir, { recursive: true })
  fs.mkdirSync(path.join(runRoot, 'tmp'), { recursive: true })
  fs.writeFileSync(helloPath, 'hello from the tool matrix\n')
  fs.writeFileSync(mcpServerPath, MCP_ECHO_SERVER)

  mock = await startMessagesMock({
    toolFilePath: helloPath,
    chunkDelayMs: 0,
    // 每一步都照常应答：带 tools 且尚无 tool_result → 调一次 read；拿到结果 → 收尾。
    script: body => {
      const hasTools = Array.isArray(body?.tools) && body.tools.length > 0
      if (!hasTools) return { chunks: [{ text: 'tool-matrix: 无工具请求。' }], stopReason: 'end_turn' }
      // 本轮要发哪些工具调用由 captureOne 排好。不能用「messages 里有没有 tool_result」
      // 判断：那一轮之前的工具结果会一直留在历史里，永远为真。
      const next = pendingToolCalls.queue.shift()
      if (next === undefined) return { chunks: [{ text: 'tool-matrix: 收尾。' }], stopReason: 'end_turn' }
      return { chunks: [{ toolUse: next }], stopReason: 'tool_use' }
    },
  })

  // 比对器自检：失败说明脚本本身坏了（不是两侧不一致），直接退出 2。
  const selfTests = selfTest()
  for (const result of selfTests) {
    if (!result.ok) {
      console.error(`tool-matrix: 比对器自检失败：${result.name}（实际条目 ${result.entries.join('、') || '无'}）`)
      process.exitCode = 2
      await mock.close()
      return
    }
  }
  console.log(`tool-matrix: 比对器自检 ${selfTests.length}/${selfTests.length} 通过`)

  const targetVersion = frontendDshVersion()
  const hosts = [{ label: 'zeokeel', kind: 'zeokeel', bin: binPath, args: [], version: null }]
  for (const entry of detectDshBinaries()) hosts.push({ ...entry, kind: 'dsh' })
  for (const entry of hosts) entry.version = entry.version ?? (await versionOf(entry.bin, entry.args))

  const dshHosts = hosts.filter(entry => entry.kind === 'dsh')
  if (dshHosts.length === 0) {
    console.error('tool-matrix: 没有找到已发布 DSH（设 DSH_BIN）')
    process.exitCode = 2
    return
  }
  const explicitRef = process.env.ZK_TOOL_MATRIX_REF
  const reference =
    (explicitRef && dshHosts.find(entry => entry.label === explicitRef)) ||
    dshHosts.find(entry => targetVersion !== null && entry.version === targetVersion) ||
    dshHosts[0]

  console.log(`tool-matrix: 被测 zeokeel ${path.relative(repoRoot, binPath)}`)
  for (const entry of dshHosts) {
    console.log(`tool-matrix: 已发布 DSH ${entry.label} = ${entry.version}${entry === reference ? '（参照）' : ''}`)
  }
  if (targetVersion !== null) console.log(`tool-matrix: 前端依赖对应 DSH 版本 ${targetVersion}`)
  console.log(`tool-matrix: 模式 ${modes.join(', ')}`)
  console.log(`tool-matrix: 临时树 ${runRoot}`)

  const captures = []
  for (const entry of hosts) {
    for (const mode of modes) {
      const started = Date.now()
      const captured = await captureOne(entry, mode)
      captures.push(captured)
      const seconds = ((Date.now() - started) / 1000).toFixed(1)
      if (captured.ok) {
        console.log(
          `ok   ${captured.host} × ${mode}：${captured.steps.map(step => `${step.tools.length} 工具`).join(' → ')}（${seconds}s）`,
        )
      } else {
        console.log(`FAIL ${captured.host} × ${mode}：${captured.error}（${seconds}s）`)
      }
    }
  }
  normalizeCaptures(captures)

  const pairs = []
  for (const mode of modes) {
    const left = captures.find(row => row.kind === 'zeokeel' && row.mode === mode)
    const right = captures.find(row => row.kind === 'dsh' && row.host === reference.label && row.mode === mode)
    if (!left || !right) continue
    if (!left.ok || !right.ok) {
      pairs.push({
        mode,
        status: CLASS.ERROR,
        error: !left.ok ? `ZeoKeel：${left.error}` : `DSH：${right.error}`,
        leftTools: [],
        rightTools: [],
        entries: [],
      })
      continue
    }
    const compared = comparePair(left, right)
    for (const entry of compared.entries) {
      const accepted = acceptedFor(entry.kind, entry.field)
      entry.resolution = accepted ? `${accepted.class}（${accepted.note}）` : CLASS.DEFECT
      entry.accepted = accepted
    }
    const status = compared.entries.length === 0
      ? CLASS.SAME
      : compared.entries.every(entry => entry.accepted !== null)
        ? CLASS.PARITY
        : CLASS.DEFECT
    const observed = toolEvents(left)
    pairs.push({
      mode,
      status,
      toolCalls: observed.calls,
      resultMetas: observed.results.map(result => (result.meta === null || result.meta === undefined ? null : JSON.stringify(result.meta).slice(0, 120))),
      leftCount: compared.leftTools.length,
      rightCount: compared.rightTools.length,
      leftShapes: (left.steps ?? []).map((step, index) => `${index + 1}:${step.tools.length}`).join(' '),
      rightShapes: (right.steps ?? []).map((step, index) => `${index + 1}:${step.tools.length}`).join(' '),
      leftTools: compared.leftTools,
      rightTools: compared.rightTools,
      entries: compared.entries,
    })
  }

  // DSH 版本偏移：其它 DSH 与参照互比（与 ZeoKeel 无关，只是解释差异来源）
  const skew = []
  for (const entry of dshHosts.filter(row => row !== reference)) {
    for (const mode of modes) {
      const other = captures.find(row => row.host === entry.label && row.mode === mode)
      const right = captures.find(row => row.host === reference.label && row.mode === mode)
      if (!other || !right) continue
      if (!other.ok || !right.ok) {
        skew.push({ labelA: entry.label, labelB: reference.label, mode, error: '一侧取证失败', entries: [] })
        continue
      }
      const compared = comparePair(other, right, { left: entry.label, right: reference.label })
      skew.push({
        labelA: entry.label,
        labelB: reference.label,
        mode,
        shapesA: (other.steps ?? []).map((step, index) => `${index + 1}:${step.tools.length}`).join(' '),
        shapesB: (right.steps ?? []).map((step, index) => `${index + 1}:${step.tools.length}`).join(' '),
        entries: compared.entries,
      })
    }
  }

  const countEntries = () => pairs.reduce((total, row) => total + (row.entries?.length ?? 0), 0)
  const defects = pairs.filter(row => row.status === CLASS.DEFECT).reduce((total, row) => total + row.entries.filter(entry => entry.accepted === null).length + (row.status === CLASS.ERROR ? 1 : 0), 0)
  const mainMode = modes.includes('default') ? 'default' : modes[0]
  const mainPair = pairs.find(row => row.mode === mainMode)
  const mainLeft = captures.find(row => row.kind === 'zeokeel' && row.mode === mainMode)
  const mainRight = captures.find(row => row.host === reference.label && row.mode === mainMode)
  const nameEntry = mainPair?.entries.find(entry => entry.kind === '名称/顺序')

  const report = {
    generatedAt: new Date().toISOString(),
    modes,
    hosts: hosts.map(entry => ({
      label: entry.label,
      version: entry.version,
      role: entry.kind === 'zeokeel' ? '被测 ZeoKeel' : entry === reference ? '参照已发布 DSH' : '另一版已发布 DSH（版本偏移对照）',
    })),
    summary: {
      primaryMode: mainMode,
      zeokeelTools: mainLeft?.steps?.[0]?.tools.length ?? 0,
      referenceLabel: reference.label,
      referenceVersion: reference.version,
      referenceTools: mainRight?.steps?.[0]?.tools.length ?? 0,
      orderSame: nameEntry === undefined,
      same: pairs.filter(row => row.status === CLASS.SAME).length,
      parity: pairs.reduce((total, row) => total + (row.entries ?? []).filter(entry => entry.accepted !== null).length, 0),
      defects,
      entries: countEntries(),
    },
    pairs,
    skew,
    captures: captures.map(row => ({ host: row.host, version: row.version, mode: row.mode, ok: row.ok, error: row.error, presets: row.presets, agentPreset: row.agentPreset })),
  }

  const jsonPath = process.env.ZK_TOOL_MATRIX_JSON ?? path.join(runRoot, 'tool-matrix.json')
  fs.writeFileSync(jsonPath, JSON.stringify({ ...report, detail: captures }, null, 1))
  const mdTarget = process.env.ZK_TOOL_MATRIX_MD ?? path.join(repoRoot, 'docs', 'TOOL-MATRIX.md')
  if (mdTarget !== '/dev/null' && mdTarget !== '') fs.writeFileSync(mdTarget, renderMarkdown(report))
  console.log(`tool-matrix: 机器可读 ${jsonPath}`)
  if (mdTarget !== '/dev/null' && mdTarget !== '') console.log(`tool-matrix: 报告 ${path.relative(repoRoot, mdTarget)}`)

  console.log('')
  for (const row of pairs) {
    if (row.status === CLASS.ERROR) {
      console.log(`${CLASS.ERROR}：模式 ${row.mode} —— ${row.error}`)
      continue
    }
    console.log(
      `${row.mode}：${row.status}（ZeoKeel ${row.leftCount} / DSH ${row.rightCount} 工具）` +
        (row.entries.length === 0 ? '' : `\n${row.entries.map(entry => `  - ${entry.kind} → ${entry.resolution}`).join('\n')}`),
    )
  }
  if (skew.length > 0) {
    console.log(`\nDSH 版本偏移（参照 ${reference.label} ${reference.version}）：`)
    for (const row of skew) {
      console.log(`  ${row.labelA} vs ${row.labelB} × ${row.mode}：${row.error ?? `${row.entries.length} 条差异`}`)
    }
  }

  if (process.env.KEEP === '1' || defects > 0) console.log(`tool-matrix: 保留临时树 ${runRoot}`)
  else fs.rmSync(runRoot, { recursive: true, force: true })
  await mock.close()
  if (defects > 0) {
    console.error(`tool-matrix: ${defects} 条真实缺陷（既非登记偏差，也非版本偏移）`)
    process.exitCode = 1
  }
}

// MCP_ECHO_SERVER 是最小的 MCP stdio server（initialize / tools/list / tools/call），
// 只实现协议必需帧，不访问网络、不落盘——mcp 模式用它把「MCP 提供的工具面」喂给两侧。
const MCP_ECHO_SERVER = `#!/usr/bin/env node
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
    send({ jsonrpc: '2.0', id, result: { protocolVersion: '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'tool-matrix-echo', version: '1.0.0' } } })
    return
  }
  if (method === 'tools/list') {
    send({ jsonrpc: '2.0', id, result: { tools: [
      { name: 'echo', description: 'Echo the given text.', inputSchema: { type: 'object', properties: { text: { type: 'string', description: 'Text to echo.' } }, required: ['text'] } },
      { name: 'add', description: 'Add two numbers.', inputSchema: { type: 'object', properties: { a: { type: 'number' }, b: { type: 'number' } }, required: ['a', 'b'] } },
    ] } })
    return
  }
  if (method === 'tools/call') {
    const args = params?.arguments ?? {}
    const text = params?.name === 'add' ? String((args.a ?? 0) + (args.b ?? 0)) : 'echo: ' + (args.text ?? '')
    send({ jsonrpc: '2.0', id, result: { content: [ { type: 'text', text: text } ], isError: false } })
    return
  }
  if (method === 'ping') { send({ jsonrpc: '2.0', id, result: {} }); return }
  send({ jsonrpc: '2.0', id, error: { code: -32601, message: 'method not found: ' + method } })
}
`

main().catch(async error => {
  console.error(error?.stack ?? String(error))
  try {
    await mock?.close()
  } catch {
    // 忽略
  }
  process.exitCode = 2
})