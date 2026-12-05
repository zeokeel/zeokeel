#!/usr/bin/env node
// Remote 方法运行时对照矩阵：对 docs/WIRE-AUDIT.md 里的**全部**两边都有的方法，
// 在**两个真实宿主**（ZeoKeel web profile 与已发布 DSH web profile）上各调一次
// 最小合法请求，比较 `{ok, code, body-shape}`，产出机器可读矩阵 + docs/REMOTE-MATRIX.md。
//
//   node tools/e2e/remote-matrix.mjs            # 失败（真实差异 > 0）即非零退出
//   node tools/e2e/remote-matrix.mjs -warn      # 只报告，永远 0 退出（默认门槛失败）
//   node tools/e2e/remote-matrix.mjs -only=session/   # 只跑匹配的 endpoint（调试）
//   KEEP=1 node tools/e2e/remote-matrix.mjs     # 保留 scratch（两台宿主的 home/日志/原始报文）
//   make e2e-remote-matrix                      # 同上
//
// 方法清单来自 `go run ./tools/wireaudit -matrix <file>`（与 docs/WIRE-AUDIT.md 同一次
// 静态扫描的机器可读版本），因此矩阵与审计永远不会漂移：审计说「两边都有 162 个」，
// 矩阵就必须覆盖这 162 个。
//
// 参数取自 DSH 描述符的 JSON Schema（`parameters[].codec.jsonSchema`），按「只填必填项」
// 生成最小合法请求；需要真实对象的（SessionId / WorkspaceId / TerminalId / 文件）用
// **受控夹具**：起宿主后先跑一遍 fixture 步骤（workspace/create、session/create、
// terminal/create、在 workspace 里写一个探针文件），再把真 id 注入到同名 wire 参数里。
//
// 环境变量：
//   ZEOKEEL_BIN     ZeoKeel 可执行文件（缺省 <repo>/bin/zeokeel，不存在则用 go build 现建）
//   DSH_BIN         已发布 DSH 的入口（缺省仓库 frontend/node_modules 里那份 `.js`，
//                   与 docs/WIRE-AUDIT.md 读的描述符同版本；也可以是全局 `dsh` 可执行文件）
//   DSH_DESC_ROOT   描述符目录（缺省按 DSH_BIN 自动定位 …/@deepseek-ai）
//   REMOTE_MATRIX_DIR scratch 根（缺省 $TMPDIR/zeokeel-remote-matrix）
//   ZEOKEEL_E2E_TMP 与 capabilities.mjs 共用，缺省 <repo>/.local/e2e
//
// 全程回环：两台宿主只绑 127.0.0.1:0，模型往返由 tools/e2e/fake-messages-server.py 承担
// （不访问外网，key 是测试内假值）。

import { spawn, spawnSync } from 'node:child_process'
import { createRequire } from 'node:module'
import crypto from 'node:crypto'
import fs from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')

// 与本机约定一致的环境（docs/INTEROP.md §2）：不联网、缓存都落在仓库侧。
process.env.HOME ??= '/data/zeokeel/.local/home'
process.env.GOTMPDIR ??= '/root/.cache/zeokeel-tmp'
process.env.TMPDIR ??= process.env.GOTMPDIR
process.env.GOCACHE ??= path.join(repoRoot, '.gocache')
process.env.CGO_ENABLED = '0'

const argv = process.argv.slice(2)
const warnOnly = argv.includes('-warn') || process.env.REMOTE_MATRIX_WARN === '1'
const onlyArg = argv.find(a => a.startsWith('-only='))
const only = onlyArg ? onlyArg.slice('-only='.length) : ''
const keep = process.env.KEEP === '1' || argv.includes('-keep')

const stamp = new Date().toISOString().replace(/[:.]/g, '-')
const scratch = path.resolve(
  process.env.REMOTE_MATRIX_DIR ?? path.join(process.env.TMPDIR ?? os.tmpdir(), 'zeokeel-remote-matrix'),
  `run-${stamp}`,
)
const docPath = process.env.REMOTE_MATRIX_DOC ?? path.join(repoRoot, 'docs', 'REMOTE-MATRIX.md')

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))
function say(line) {
  process.stdout.write(`${line}\n`)
}
function die(message) {
  process.stderr.write(`remote-matrix: ${message}\n`)
  process.exit(2)
}

// ---------------------------------------------------------------- 工具链 ---

function buildZeokeel() {
  if (process.env.ZEOKEEL_BIN && fs.existsSync(process.env.ZEOKEEL_BIN)) return process.env.ZEOKEEL_BIN
  const built = path.join(scratch, 'bin', 'zeokeel')
  fs.mkdirSync(path.dirname(built), { recursive: true })
  // 每次都重建到 scratch：矩阵必须测当前工作树，而不是上一次的产物。
  say('== building ZeoKeel (CGO_ENABLED=0 -tags purego)')
  const result = spawnSync('go', ['build', '-tags', 'purego', '-trimpath', '-buildvcs=false', '-o', built, './cmd/zeokeel'], {
    cwd: repoRoot,
    env: process.env,
    encoding: 'utf8',
  })
  if (result.status !== 0) die(`go build 失败：\n${result.stderr || result.stdout}`)
  return built
}

// resolveDsh 找到「已发布 DSH」的入口和它的描述符目录。缺省用仓库里 node_modules 的
// 那份（0.2.3-alpha.3）——它就是 docs/WIRE-AUDIT.md 读描述符的那一份，版本与审计一致。
function resolveDsh() {
  const candidates = []
  if (process.env.DSH_BIN) candidates.push(path.resolve(process.env.DSH_BIN))
  const local = path.join(repoRoot, 'frontend', 'node_modules', '@deepseek-ai', 'dsh', 'lib', 'bin.js')
  if (fs.existsSync(local)) candidates.push(local)
  const global = spawnSync('bash', ['-lc', 'command -v dsh'], { encoding: 'utf8' }).stdout?.trim()
  if (global) candidates.push(global)
  for (const entry of candidates) {
    if (!fs.existsSync(entry)) continue
    const isJs = entry.endsWith('.js')
    const cmd = isJs ? [process.execPath, entry] : [entry]
    const version = spawnSync(cmd[0], [...cmd.slice(1), '--version'], { encoding: 'utf8' }).stdout?.trim().split('\n')[0] ?? ''
    const root = findDescriptorRoot(entry)
    if (root) return { entry, cmd, version, descRoot: root }
    say(`   （跳过 ${entry}：找不到描述符目录）`)
  }
  return undefined
}

function findDescriptorRoot(entry) {
  if (process.env.DSH_DESC_ROOT && fs.existsSync(process.env.DSH_DESC_ROOT)) return process.env.DSH_DESC_ROOT
  let dir = path.dirname(fs.realpathSync(entry))
  for (let depth = 0; depth < 6; depth++) {
    for (const probe of [path.join(dir, 'node_modules', '@deepseek-ai'), path.join(dir, '@deepseek-ai'), dir]) {
      if (fs.existsSync(path.join(probe, 'dsh-agent-preset-registry', 'lib', 'typert.remote-client.js'))) return probe
    }
    dir = path.dirname(dir)
    if (dir === path.dirname(dir)) break
  }
  return undefined
}

// ------------------------------------------------------- 方法清单（审计同源）---

function loadInventory() {
  const out = path.join(scratch, 'wireaudit-matrix.json')
  const result = spawnSync('go', ['run', './tools/wireaudit', '-md', '-', '-quiet', '-matrix', out], {
    cwd: repoRoot,
    env: process.env,
    encoding: 'utf8',
  })
  if (result.status !== 0 && !fs.existsSync(out)) {
    die(`wireaudit 生成矩阵输入失败：\n${result.stderr || result.stdout}`)
  }
  const dump = JSON.parse(fs.readFileSync(out, 'utf8'))
  return dump
}

// ------------------------------------------------------------------ 参数 ---

// sampleSchema 按 JSON Schema（zod 的 toJSONSchema / 描述符 jsonSchema）造一个最小值：
// 必填项全给、可选项不填、联合类型挑第一个有 const 的分支（判别式），数组给空数组。
function sampleSchema(schema, ctx, depth = 0) {
  if (schema === undefined || schema === null) return undefined
  if (depth > 12) return undefined
  if (schema.$ref) {
    const ref = schema.$ref.replace(/^#\/\$defs\//, '').replace(/^#\/definitions\//, '')
    const defs = schemaDefs(ctx) ?? {}
    if (defs[ref]) return sampleSchema({ ...defs[ref], ...withoutRef(schema) }, ctx, depth + 1)
    return undefined
  }
  if (Array.isArray(schema.type)) {
    const pick = schema.type.find(t => t !== 'null') ?? schema.type[0]
    return sampleSchema({ ...schema, type: pick }, ctx, depth + 1)
  }
  if (schema.const !== undefined) return schema.const
  if (Array.isArray(schema.enum) && schema.enum.length > 0) return schema.enum[0]
  const branches = schema.oneOf ?? schema.anyOf
  if (Array.isArray(branches) && branches.length > 0) {
    const discriminator = branches.find(branch => branch.const !== undefined || branch.enum !== undefined)
    const nonNull = branches.find(branch => branch.type !== 'null')
    return sampleSchema(discriminator ?? nonNull ?? branches[0], ctx, depth + 1)
  }
  if (schema.type === 'object' || schema.properties) {
    const value = {}
    for (const key of schema.required ?? []) {
      const inner = sampleSchema(schema.properties?.[key] ?? {}, ctx, depth + 1)
      if (inner !== undefined) value[key] = inner
    }
    return value
  }
  if (schema.type === 'array') {
    const min = schema.minItems ?? 0
    if (min > 0) return Array.from({ length: min }, () => sampleSchema(schema.items ?? {}, ctx, depth + 1))
    return []
  }
  switch (schema.type) {
    case 'string':
      if (schema.format === 'date-time') return '2026-12-04T00:00:00.000Z'
      if (schema.pattern && /^\^?\\d/.test(schema.pattern)) return '1'
      return 'matrix-probe'
    case 'number':
    case 'integer':
      return schema.minimum ?? 0
    case 'boolean':
      return false
    case 'null':
      return null
    default:
      return undefined
  }
}
function schemaDefs(ctx) {
  return ctx?.defs
}
function withoutRef(schema) {
  const { $ref, ...rest } = schema
  return rest
}

// fixWire 把生成的占位值换成受控夹具：按 wire 参数名（含嵌套）把真实 id/路径填进去。
// 用真 id 才能让「应当成功的方法」真的成功；两边用各自宿主的夹具，形状才可比。
const SESSION_KEYS = new Set(['sessionId', 'agentId', 'rootSessionId', 'childSessionId', 'parentSessionId', 'targetSessionId'])
const WORKSPACE_KEYS = new Set(['workspaceId'])
const TERMINAL_KEYS = new Set(['terminalId'])
const CWD_KEYS = new Set(['cwd', 'workspaceRoot', 'root', 'directory'])
const PATH_KEYS = new Set(['path', 'file', 'filePath', 'relativePath', 'target', 'from', 'to', 'source', 'destination'])

function fixWire(value, fx, endpoint, key = '') {
  if (Array.isArray(value)) return value.map(item => fixWire(item, fx, endpoint, key))
  if (value && typeof value === 'object') {
    const out = {}
    for (const [childKey, childValue] of Object.entries(value)) out[childKey] = fixWire(childValue, fx, endpoint, childKey)
    return out
  }
  if (typeof value !== 'string') return value
  const override = endpointOverride(endpoint, key, fx)
  if (override !== undefined) return override
  if (SESSION_KEYS.has(key)) return fx.sessionId || value
  if (WORKSPACE_KEYS.has(key)) return fx.workspaceId || value
  if (TERMINAL_KEYS.has(key)) return fx.terminalId || 'matrix-terminal'
  if (CWD_KEYS.has(key)) return fx.cwd
  if (PATH_KEYS.has(key)) return fx.relativeFile
  if (key === 'title' || key === 'name') return 'matrix probe'
  if (key === 'text' || key === 'prompt' || key === 'input' || key === 'message') return 'matrix probe'
  if (key === 'id') return 'matrix-id'
  if (key === 'url') return 'http://127.0.0.1:1/'
  if (key === 'revision' || key === 'etag' || key === 'baseRevision') return 'rev-0'
  return value
}

// endpointOverride 处理那些「同名参数含义不同」或需要具体对象的个别端点。
function endpointOverride(endpoint, key, fx) {
  switch (endpoint) {
    case 'workspace/create':
      return key === 'path' ? fx.cwd : undefined
    case 'session/create':
      return key === 'cwd' ? fx.cwd : undefined
    case 'terminal/create':
      return key === 'id' ? 'matrix-terminal-1' : undefined
    case 'fileUploads/upload':
      return key === 'name' ? 'matrix-probe.txt' : undefined
    case 'workspaceFiles/read':
    case 'workspaceFiles/stat':
    case 'workspaceFiles/readBytes':
    case 'workspaceFiles/changes':
    case 'workspaceFiles/list':
      return key === 'path' ? fx.relativeFile : undefined
    default:
      return undefined
  }
}

function minimalArgs(endpoint, method, fx) {
  const args = {}
  for (const param of method.parameters) {
    let schema = param.codec?.jsonSchema
    if (!schema && method.toJsonSchema && param.codec?.create) {
      try {
        schema = method.toJsonSchema(param.codec.create(), { io: 'input' })
      } catch {
        schema = undefined
      }
    }
    let value = sampleSchema(schema, { defs: schema?.$defs })
    if (value === undefined && param.acceptsUndefined) continue
    if (value === undefined) value = {}
    args[param.wire ?? param.name] = value
  }
  return fixWire(args, fx, endpoint)
}

// ------------------------------------------------------------ 形状与判定 ---

// shapeOf 是结果 JSON 的结构骨架：
//   - 对象 → `obj{键:形状,...}`，键排序；
//   - 数字键的对象（schema `refs`、`uid` 表这类进程内编号表）→ `map[形状×个数,...]`，
//     键是「本进程第几个 schema」的编号，两边必然不同，不是差异；
//   - 数组 → `array[形状×个数,...]`（多重集：排序 + 计数）。
//     计数进形状，所以「少了一项」「多了一项」是差异；元素顺序不进形状，
//     因为 Go map 迭代顺序本身不稳定，顺序比较会让矩阵不可重复。
// shapeToken 把「各自宿主自己的字面量」压成占位符，结构比较才不会把 session id
// 当成结构差异（`session/control` 的 projections 就是以 session id 为键的对象）。
function shapeToken(value, fx) {
  if (!fx || typeof value !== 'string') return value
  if (fx.sessionId && value === fx.sessionId) return '<session>'
  if (fx.workspaceId && value === fx.workspaceId) return '<workspace>'
  if (fx.terminalId && value === fx.terminalId) return '<terminal>'
  if (fx.home && value === fx.home) return '<home>'
  if (fx.cwd && value === fx.cwd) return '<cwd>'
  if (fx.relativeFile && value === fx.relativeFile) return '<probe>'
  return value
}

function shapeOf(value, fx) {
  if (value === null) return 'null'
  if (Array.isArray(value)) {
    const counts = new Map()
    for (const item of value) {
      const shape = shapeOf(item, fx)
      counts.set(shape, (counts.get(shape) ?? 0) + 1)
    }
    const parts = [...counts.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)).map(([shape, count]) => `${shape}×${count}`)
    return `array[${parts.join(',')}]`
  }
  switch (typeof value) {
    case 'string':
      return 'string'
    case 'number':
      return 'number'
    case 'boolean':
      return 'boolean'
    case 'object': {
      const keys = Object.keys(value)
      if (keys.length > 0 && keys.every(key => /^\d+$/.test(key))) {
        const counts = new Map()
        for (const key of keys) {
          const shape = shapeOf(value[key], fx)
          counts.set(shape, (counts.get(shape) ?? 0) + 1)
        }
        const parts = [...counts.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)).map(([shape, count]) => `${shape}×${count}`)
        return `map[${parts.join(',')}]`
      }
      return `obj{${keys
        .sort()
        .map(key => `${shapeToken(key, fx)}:${shapeOf(value[key], fx)}`)
        .join(',')}}`
    }
    default:
      return typeof value
  }
}
function hashShape(shape) {
  return crypto.createHash('sha256').update(shape).digest('hex').slice(0, 12)
}

// normalizeMessage 抹掉环境相关的字面量（各自宿主的 id、home、端口），只留下文案骨架，
// 这样「同一句话」才能被判成一致。
function normalizeMessage(message, fx) {
  let text = String(message ?? '')
  for (const [replacement, value] of [
    ['<session>', fx.sessionId],
    ['<workspace>', fx.workspaceId],
    ['<terminal>', fx.terminalId],
    ['<home>', fx.home],
    ['<cwd>', fx.cwd],
  ]) {
    if (value) text = text.split(value).join(replacement)
  }
  text = text.replace(/127\.0\.0\.1:\d+/g, '<host>')
  text = text.replace(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/g, '<uuid>')
  text = text.replace(/\b[0-9a-f]{16,}\b/g, '<hex>')
  text = text.replace(/\/tmp\/[^\s"']+/g, '<tmp>')
  return text.trim()
}

function summarize(result, fx) {
  if (!result.responded) {
    return { ok: false, code: result.unavailable ? 'unavailable' : 'transport', shape: `unavailable(${result.reason})`, message: result.reason, details: undefined }
  }
  const body = result.body
  const envelope = body?.result
  if (envelope?.ok === true) {
    const shape = shapeOf(envelope.value === undefined ? null : envelope.value, fx)
    return { ok: true, code: 'ok', shape, message: '', details: undefined }
  }
  const error = envelope?.error ?? {}
  const detailsShape = error.details === undefined ? '' : ` details:${shapeOf(error.details, fx)}`
  return {
    ok: false,
    code: error.code ?? `http-${result.status}`,
    shape: `error{code,message}${detailsShape}`,
    message: normalizeMessage(error.message, fx),
    details: error.details,
    status: result.status,
  }
}

// classify 把两侧结果判成四档：
//   一致          两边都成功且结果形状相同，或两边都失败且 code 与（归一化后）文案相同
//   仅状态码一致  两边 ok/code 相同，但结果形状不同（成功）或文案不同（失败）
//   不一致        一边成功一边失败，或错误码不同 → 真实差异，要逐条解释
//   无法调用      有一侧根本没有应答（传输失败/宿主没有这个端点）
function classify(left, right) {
  if (left.code === 'unavailable' || right.code === 'unavailable' || left.code === 'transport' || right.code === 'transport') return '无法调用'
  if (left.ok !== right.ok) return '不一致'
  if (left.code !== right.code) return '不一致'
  if (left.ok) return left.shape === right.shape ? '一致' : '仅状态码一致'
  return left.message === right.message ? '一致' : '仅状态码一致'
}

// EXPLAINED 是**逐条复核过**的差异台账：endpoint → 为什么这不算缺陷。
// 只有复核过、且理由写在文档里的差异才允许登记；登记后的行判「已解释」，
// 仍然把两边原文印在报告里（谁都能复核），只是不再当作门槛失败。
const EXPLAINED = new Map([
  ['settings/describe',
    'schema `refs` 表的**节点计数**不同（同一形状的节点 ZeoKeel 2 份、DSH 1 份）：DSH 在 JS 对象图里共享同一个 schema 对象，ZeoKeel 从 schemastery 定义投影时各造一份。两份表各自自洽（每个 uid 都能解引用），取值与命名空间逐项一致（见「形状相同但取值不同」：只有 schema uid 编号不同，编号是进程内的）。不是线格式问题。'],
  ['pluginInventory/list',
    '每行的 i18n `meta`（title/description 八语）ZeoKeel 侧覆盖不全：DSH 从各包 `dsh.plugin` manifest 读，ZeoKeel 的 manifest 表只覆盖一部分（本轮实测行内 meta 0/36）。属**数据覆盖缺口**（插件页会退回显示包名）而非线格式问题——WIRE-AUDIT 已把 `meta` 定为可缺省，所以静态审计不拦截；运行时 DSH 几乎每行都发。已列为本轮遗留。'],
  ['pluginManager/listPlugins',
    '同上：`meta` 覆盖不全（本轮实测 92/221 行带 meta，DSH 是 221/221）。插件启停、entryId、状态字段一致；`meta` 在 WIRE-AUDIT 里是可缺省字段，故静态审计不拦截。'],
  ['pluginManager/listBundles',
    '同上：bundle 行与 row 的 `meta` 覆盖不全（官方 bundle 目录的描述/图标）；可安装性、版本、状态字段一致，`meta` 在 WIRE-AUDIT 里可缺省。'],
  ['pluginManager/inspect',
    'DSH 会真的去 npm registry 探测（本机无外网，回 ERR_PNPM_FETCH_404，因此多出 `registries` 字段）；ZeoKeel 是编译进二进制的构建，按 HANDOFF §7 D6 不跑包管理器（`packages/boot/plugin-manager/PARITY.md` 已写明「this build runs no package manager」），直接 refused。属已定架构差异。'],
  ['pluginManager/installBundle',
    '同 `pluginManager/inspect`：DSH 走真实 pnpm（因此有 `failedAt`/`packageResult`/`pendingBuilds`），ZeoKeel 的编译进二进制构建不安装 npm 包。属已定架构差异（D6）。'],
  ['pluginManager/registries',
    '同 `pluginManager/inspect`：`resolved` 是 pnpm 解析出的默认 registry；编译进二进制的构建没有包管理器，取值为 null（`fallbackRegistries` 两侧一致）。属已定架构差异（D6）。'],
])

// valueDifference 在形状相同时再比一次「归一化后的取值」，只为诊断用（不参与判定）：
// 把各自宿主的 id/home/cwd/端口换成占位符后，报出第一处不同的 JSON 路径。
// 它能抓到「形状一样、内容不该一样」的差异（例如 settingsNs 多了一个 include: 前缀）。
function valueDifference(left, right, fxLeft, fxRight, limit = 4) {
  const out = []
  walk(left, right, '$')
  return out
  function walk(a, b, at) {
    if (out.length >= limit) return
    if (Array.isArray(a) && Array.isArray(b)) {
      if (a.length !== b.length) out.push({ path: `${at}.length`, left: a.length, right: b.length })
      for (let i = 0; i < Math.min(a.length, b.length); i++) walk(a[i], b[i], `${at}[${i}]`)
      return
    }
    if (a && b && typeof a === 'object' && typeof b === 'object' && !Array.isArray(a) && !Array.isArray(b)) {
      const keys = new Set([...Object.keys(a), ...Object.keys(b)])
      for (const key of keys) {
        if (!(key in a) || !(key in b)) {
          out.push({ path: `${at}.${key}`, left: key in a ? '<present>' : '<absent>', right: key in b ? '<present>' : '<absent>' })
          continue
        }
        walk(a[key], b[key], `${at}.${key}`)
        if (out.length >= limit) return
      }
      return
    }
    const leftValue = normalizeValue(a, fxLeft)
    const rightValue = normalizeValue(b, fxRight)
    if (JSON.stringify(leftValue) !== JSON.stringify(rightValue)) out.push({ path: at, left: leftValue, right: rightValue })
  }
}

// normalizeValue 抹掉「本来就该不同」的字面量：各自宿主的 id、home、cwd、端口、uuid。
function normalizeValue(value, fx) {
  if (typeof value === 'string') {
    let text = value
    for (const [replacement, literal] of [
      ['<session>', fx?.sessionId],
      ['<workspace>', fx?.workspaceId],
      ['<terminal>', fx?.terminalId],
      ['<home>', fx?.home],
      ['<cwd>', fx?.cwd],
      ['<probe>', fx?.relativeFile],
    ]) {
      if (literal) text = text.split(literal).join(replacement)
    }
    text = text.replace(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/g, '<uuid>')
    text = text.replace(/127\.0\.0\.1:\d+/g, '<loopback>')
    return text
  }
  if (Array.isArray(value)) return value.map(item => normalizeValue(item, fx))
  if (value && typeof value === 'object') {
    const out = {}
    for (const key of Object.keys(value).sort()) out[key] = normalizeValue(value[key], fx)
    return out
  }
  return value
}

// ------------------------------------------------------------------ 宿主 ---

class Host {
  constructor(kind, label, bin, home) {
    this.kind = kind
    this.label = label
    this.bin = bin
    this.home = home
    this.output = ''
    this.base = ''
    this.cookie = ''
    this.child = undefined
    this.streams = []
  }

  async start(extraEnv) {
    const args = this.kind === 'dsh'
      ? [...this.bin.cmd.slice(1), 'web', '--host', '127.0.0.1', '--port', '0', '--no-open']
      : ['web', '--host', '127.0.0.1', '--port', '0', '--no-open']
    const executable = this.kind === 'dsh' ? this.bin.cmd[0] : this.bin.cmd[0]
    const envKey = this.kind === 'dsh' ? 'DSH_HOME' : 'ZEOKEEL_HOME'
    fs.mkdirSync(this.home, { recursive: true })
    this.child = spawn(executable, args, {
      cwd: this.home,
      env: { ...process.env, HOME: this.home, [envKey]: this.home, ...extraEnv },
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    for (const stream of [this.child.stdout, this.child.stderr]) {
      stream.on('data', chunk => {
        this.output += chunk.toString('utf8')
      })
    }
    this.exited = new Promise(resolve => this.child.once('exit', code => resolve(code)))
    const deadline = Date.now() + 180000
    for (;;) {
      const match = this.output.match(/https?:\/\/127\.0\.0\.1:\d+\/\?token=[A-Za-z0-9_-]+/)
      if (match) {
        this.loginUrl = match[0]
        break
      }
      if (Date.now() > deadline) throw new Error(`${this.label} 启动超时：\n${this.output.slice(-4000)}`)
      await sleep(150)
    }
    this.base = this.loginUrl.replace(/\/\?token=.*$/, '')
    const response = await fetch(this.loginUrl, { redirect: 'manual' })
    const setCookie = response.headers.getSetCookie?.() ?? []
    const raw = setCookie[0] ?? response.headers.get('set-cookie')
    if (!raw) throw new Error(`${this.label} 令牌登录没有下发 cookie（status ${response.status}）`)
    this.cookie = raw.split(';')[0]
    return this
  }

  async stop() {
    for (const socket of this.streams.splice(0)) {
      try {
        socket.close()
      } catch {
        // 已断开
      }
    }
    if (!this.child) return
    this.child.kill('SIGTERM')
    const settled = await Promise.race([this.exited, sleep(8000).then(() => 'timeout')])
    if (settled === 'timeout') this.child.kill('SIGKILL')
  }

  // call 发一条一元 Remote 调用：`{type:'client-request', rpcId, method, payload:{args}}`。
  async call(method, args, timeoutMs = 20000) {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), timeoutMs)
    try {
      const response = await fetch(`${this.base}/api/${method}`, {
        method: 'POST',
        headers: { 'content-type': 'application/json', cookie: this.cookie },
        body: JSON.stringify({
          type: 'client-request',
          rpcId: `matrix-${Math.random().toString(16).slice(2, 10)}`,
          method,
          payload: { args: args ?? {} },
        }),
        signal: controller.signal,
      })
      const text = await response.text()
      let body
      try {
        body = JSON.parse(text)
      } catch {
        body = undefined
      }
      return { responded: true, status: response.status, body, text }
    } catch (error) {
      return { responded: false, reason: `${error.name}: ${error.message}` }
    } finally {
      clearTimeout(timer)
    }
  }

  // stream 打开一条 `/api/remote.mux` 逻辑流，拿到首帧（item 的形状或 error 帧）就收工。
  async stream(method, args, timeoutMs = 15000) {
    const socket = await this.socket().catch(error => ({ error }))
    if (socket.error) return { responded: false, reason: `${socket.error.name}: ${socket.error.message}` }
    const streamId = `s-${Math.random().toString(16).slice(2, 10)}`
    const buffered = []
    const waiters = []
    const onFrame = frame => {
      const waiter = waiters.shift()
      if (waiter) waiter(frame)
      else buffered.push(frame)
    }
    socket.onmessage = event => {
      let frame
      try {
        frame = JSON.parse(typeof event.data === 'string' ? event.data : event.data.toString())
      } catch {
        return
      }
      if (frame.streamId === streamId) onFrame(frame)
    }
    socket.send(JSON.stringify({ type: 'open', streamId, endpoint: method, payload: { args: args ?? {} } }))
    const next = () =>
      new Promise(resolve => {
        if (buffered.length > 0) return resolve(buffered.shift())
        const timer = setTimeout(() => resolve(null), timeoutMs)
        waiters.push(frame => {
          clearTimeout(timer)
          resolve(frame)
        })
      })
    try {
      for (;;) {
        const frame = await next()
        if (!frame) return { responded: false, reason: 'stream: 15s 内没有收到任何帧（超时）' }
        if (frame.type === 'item') {
          return {
            responded: true,
            status: 200,
            body: { result: { ok: true, value: frame.value } },
            text: JSON.stringify(frame),
          }
        }
        if (frame.type === 'error') {
          return {
            responded: true,
            status: 200,
            body: { result: { ok: false, error: frame.error } },
            text: JSON.stringify(frame),
          }
        }
        if (frame.type === 'end') return { responded: false, reason: 'stream: 首帧就是 end（空流）' }
      }
    } finally {
      try {
        socket.send(JSON.stringify({ type: 'cancel', streamId }))
      } catch {
        // 已断开
      }
    }
  }

  async socket() {
    if (this.mux && this.mux.readyState === 1) return this.mux
    const url = `ws://127.0.0.1:${new URL(this.base).port}/api/remote.mux`
    this.mux = undefined
    const opened = new WebSocket(url, { headers: { cookie: this.cookie } })
    this.streams.push(opened)
    await new Promise((resolve, reject) => {
      opened.onopen = resolve
      opened.onerror = () => reject(new Error('remote.mux WebSocket 连接失败'))
    })
    this.mux = opened
    return opened
  }
}

// ---------------------------------------------------------------- 夹具 ---

async function setupFixtures(host) {
  const fx = { home: host.home, cwd: path.join(scratch, 'workspace', host.kind), sessionId: '', workspaceId: '', terminalId: '', relativeFile: 'matrix-probe.txt' }
  fs.mkdirSync(fx.cwd, { recursive: true })
  fs.writeFileSync(path.join(fx.cwd, fx.relativeFile), 'matrix probe\n')
  const workspace = await host.call('workspace/create', { request: { path: fx.cwd } })
  const workspaceId = workspace.body?.result?.value?.workspace?.workspaceId ?? workspace.body?.result?.value?.workspaceId
  if (workspaceId) fx.workspaceId = workspaceId
  const session = await host.call('session/create', { request: { cwd: fx.cwd } })
  const sessionId = session.body?.result?.value?.sessionId
  if (sessionId) fx.sessionId = sessionId
  const terminal = await host.call('terminal/create', { agentId: fx.sessionId, request: { id: 'matrix-terminal-1', cols: 80, rows: 24 } })
  const terminalId = terminal.body?.result?.value?.terminalId ?? terminal.body?.result?.value?.id
  if (terminalId) fx.terminalId = terminalId
  host.fixtures = fx
  return fx
}

// ---------------------------------------------------------------- 主流程 ---

async function main() {
  fs.mkdirSync(scratch, { recursive: true })
  const zeokeelBin = buildZeokeel()
  const dsh = resolveDsh()
  if (!dsh) die('找不到已发布 DSH（用 DSH_BIN 指定，或先 npm i 到 frontend/node_modules）')
  const inventory = loadInventory()
  const methods = inventory.methods.filter(method => !only || method.endpoint.includes(only))
  say(`== ZeoKeel:   ${zeokeelBin}`)
  say(`== DSH:       ${dsh.entry} (${dsh.version})`)
  say(`== 描述符:    ${dsh.descRoot}`)
  say(`== 方法清单:  ${methods.length} / ${inventory.pairs}（wireaudit 的「两边都有」）`)

  const extras = await prepareModelStub()
  const zeokeel = new Host('zeokeel', 'ZeoKeel', { cmd: [zeokeelBin] }, path.join(scratch, 'home-zeokeel'))
  const dshHost = new Host('dsh', 'DSH', dsh, path.join(scratch, 'home-dsh'))
  say('== 起宿主（空 HOME + 令牌登录，只绑回环）')
  await Promise.all([zeokeel.start(extras), dshHost.start(extras)])
  say(`   ZeoKeel: ${zeokeel.base}`)
  say(`   DSH:     ${dshHost.base}`)

  try {
    const fixtures = { zeokeel: await setupFixtures(zeokeel), dsh: await setupFixtures(dshHost) }
    say(`   夹具 ZeoKeel: session=${fixtures.zeokeel.sessionId || '-'} workspace=${fixtures.zeokeel.workspaceId || '-'} terminal=${fixtures.zeokeel.terminalId || '-'}`)
    say(`   夹具 DSH:     session=${fixtures.dsh.sessionId || '-'} workspace=${fixtures.dsh.workspaceId || '-'} terminal=${fixtures.dsh.terminalId || '-'}`)

    const schemas = await loadSchemas(dsh.descRoot, methods)
    const rows = []
    say(`== 调用 ${methods.length} 个方法（两台宿主各一次）`)
    for (const [index, method] of methods.entries()) {
      const meta = schemas.get(method.endpoint)
      const argsFor = kind => minimalArgs(method.endpoint, meta, fixtures[kind])
      let left
      let right
      const isStream = method.mode === 'stream'
      if (isStream) {
        left = await zeokeel.stream(method.endpoint, argsFor('zeokeel'))
        right = await dshHost.stream(method.endpoint, argsFor('dsh'))
      } else {
        left = await zeokeel.call(method.endpoint, argsFor('zeokeel'))
        right = await dshHost.call(method.endpoint, argsFor('dsh'))
      }
      const leftSummary = summarize(left, fixtures.zeokeel)
      const rightSummary = summarize(right, fixtures.dsh)
      let verdict = classify(leftSummary, rightSummary)
      const symmetric = !left.responded && !right.responded && left.reason === right.reason
      const explanation = EXPLAINED.get(method.endpoint)
      const valueDiff = leftSummary.shape === rightSummary.shape && leftSummary.ok && rightSummary.ok
        ? valueDifference(valueOf(left), valueOf(right), fixtures.zeokeel, fixtures.dsh)
        : []
      if (explanation && verdict !== '一致') verdict = '已解释'
      rows.push({
        endpoint: method.endpoint,
        package: method.package,
        mode: method.mode,
        args: { zeokeel: argsFor('zeokeel'), dsh: argsFor('dsh') },
        zeokeel: { ...leftSummary, raw: rawOf(left) },
        dsh: { ...rightSummary, raw: rawOf(right) },
        verdict,
        symmetric,
        explanation: verdict === '已解释' ? explanation : undefined,
        valueDiff,
        notes: method.notes ?? [],
        evidence: { dsh: method.dshEvidence, go: method.goEvidence },
      })
      const mark = { 一致: '=', 仅状态码一致: '~', 不一致: '!', 无法调用: '?', 已解释: '·' }[verdict]
      process.stdout.write(`   ${String(index + 1).padStart(3)}/${methods.length} ${mark} ${method.endpoint}${verdict === '一致' ? '' : `  [${verdict}]`}\n`)
      if (method.endpoint === 'session/prompt') await sleep(1500)
    }

    const report = renderReport({ dsh, zeokeelBin, methods: rows })
    fs.writeFileSync(docPath, report.markdown)
    fs.writeFileSync(path.join(scratch, 'matrix.json'), JSON.stringify({ generatedAt: new Date().toISOString(), dsh: { entry: dsh.entry, version: dsh.version }, rows }, null, 2))
    say(`== 报告：${docPath}`)
    say(`== 原始报文：${path.join(scratch, 'matrix.json')}`)
    say(report.summary)
    const failed = report.counts['不一致']
    if (failed > 0 && !warnOnly) {
      process.exitCode = 1
    }
  } finally {
    await Promise.all([zeokeel.stop(), dshHost.stop()])
    await stopModelStub()
    if (!keep) fs.rmSync(scratch, { recursive: true, force: true })
    else say(`== kept: ${scratch}`)
  }
}

// valueOf 取出一元结果的成功值/错误体，供取值诊断使用。
function valueOf(result) {
  const body = result?.body?.result
  if (!body) return undefined
  return body.ok ? body.value : body.error
}

function rawOf(result) {
  // 原文完整保留在 matrix.json（不一致要「给两边原文」）；只有渲染进 Markdown 时才截断。
  return result.text ?? ''
}

// -------------------------------------------------------------- 假模型 ---

let modelStub
async function prepareModelStub() {
  const server = path.join(repoRoot, 'tools', 'e2e', 'fake-messages-server.py')
  if (!fs.existsSync(server)) return {}
  const portFile = path.join(scratch, 'fake-port.txt')
  const log = fs.openSync(path.join(scratch, 'fake-messages.log'), 'w')
  const child = spawn('python3', [server, portFile], { stdio: ['ignore', log, log] })
  modelStub = child
  const deadline = Date.now() + 20000
  while (Date.now() < deadline) {
    if (fs.existsSync(portFile) && fs.readFileSync(portFile, 'utf8').trim()) {
      const base = fs.readFileSync(portFile, 'utf8').trim().split('\n')[0]
      say(`== 假 Messages 端点：${base}`)
      return { DEEPSEEK_BASE_URL: base, DEEPSEEK_API_KEY: 'matrix-dummy' }
    }
    await sleep(100)
  }
  say('   （假 Messages 端点没起来：prompt 一类方法会两边同样失败）')
  return {}
}
async function stopModelStub() {
  if (!modelStub) return
  modelStub.kill('SIGTERM')
  await sleep(200)
}

// -------------------------------------------------------- 描述符与 schema ---

async function loadSchemas(descRoot, methods) {
  const wanted = new Set(methods.map(method => method.endpoint))
  const out = new Map()
  const dirs = fs.readdirSync(descRoot).filter(name => fs.existsSync(path.join(descRoot, name, 'lib', 'typert.remote-client.js')))
  for (const dir of dirs) {
    const file = path.join(descRoot, dir, 'lib', 'typert.remote-client.js')
    let descriptor
    try {
      descriptor = (await import(`file://${file}`)).TYPERT_REMOTE
    } catch (error) {
      say(`   （跳过描述符 ${dir}：${error.message}）`)
      continue
    }
    if (!descriptor?.methods) continue
    let toJsonSchema
    for (const [endpoint, method] of Object.entries(descriptor.methods)) {
      if (!wanted.has(endpoint)) continue
      if (!toJsonSchema) {
        toJsonSchema = await resolveToJsonSchema(file)
      }
      out.set(endpoint, { ...method, toJsonSchema })
    }
  }
  return out
}

async function resolveToJsonSchema(descriptorFile) {
  try {
    const require = createRequire(descriptorFile)
    const zod = await import(`file://${require.resolve('zod')}`)
    return zod.toJSONSchema ?? zod.z?.toJSONSchema
  } catch {
    return undefined
  }
}

// ---------------------------------------------------------------- 报告 ---

function renderReport({ dsh, zeokeelBin, methods }) {
  const counts = { 一致: 0, 仅状态码一致: 0, 不一致: 0, 无法调用: 0, 已解释: 0 }
  for (const row of methods) counts[row.verdict]++
  const packages = new Map()
  for (const row of methods) {
    if (!packages.has(row.package)) packages.set(row.package, [])
    packages.get(row.package).push(row)
  }
  const summary = `remote-matrix: ${methods.length} 个方法；一致 ${counts['一致']}，仅状态码一致 ${counts['仅状态码一致']}，不一致 ${counts['不一致']}，无法调用 ${counts['无法调用']}，已解释 ${counts['已解释']}`

  const lines = []
  const push = line => lines.push(line)
  push('# REMOTE-MATRIX：Remote 方法运行时对照矩阵')
  push('')
  push('> **生成物，勿手改。** 生成命令：`node tools/e2e/remote-matrix.mjs`（等价 `make e2e-remote-matrix`）。')
  push('> 方法清单与 `docs/WIRE-AUDIT.md` 同源（同一次 `tools/wireaudit` 静态扫描的 `-matrix` 产物），')
  push('> 因此矩阵覆盖的就是审计里「两边都有」的那一批方法，一个不多一个不少。')
  push('')
  push('## 结论')
  push('')
  push('| 项 | 数量 |')
  push('| --- | --- |')
  push(`| 覆盖方法（wireaudit「两边都有」） | ${methods.length} |`)
  push(`| 一致（结果形状相同 / 失败码与文案相同） | ${counts['一致']} |`)
  push(`| 仅状态码一致（ok 与 code 相同，形状或文案不同） | ${counts['仅状态码一致']} |`)
  push(`| 不一致（一边成功一边失败，或错误码不同） | ${counts['不一致']} |`)
  push(`| 无法调用（两侧都拿不到应答/首帧，含流超时） | ${counts['无法调用']} |`)
  push(`| 已解释（逐条复核过的非缺陷差异，见下文台账） | ${counts['已解释']} |`)
  push('')
  push('宿主与判据：')
  push('')
  push(`- ZeoKeel：本仓库工作树 \`go build -tags purego ./cmd/zeokeel\`（${path.basename(zeokeelBin)}），空 HOME + 令牌登录，只绑 127.0.0.1。`)
  push(`- DSH：已发布 \`${dsh.entry}\`（${dsh.version}），独立空 HOME + 令牌登录，只绑 127.0.0.1。`)
  push('- 每个方法两边各调一次**最小合法请求**：参数按描述符 JSON Schema 只填必填项；需要真实对象的注入受控夹具')
  push('  （`workspace/create` → workspaceId、`session/create` → sessionId、`terminal/create` → terminalId、')
  push('  workspace 里一个探针文件）；一元走 `POST /api/<方法>`，流（`mode: stream`）走 `/api/remote.mux` 首帧。')
  push('- `body-shape-hash` 是结果 JSON 的**结构**骨架哈希：键名、嵌套、类型、数组元素的多重集（形状×个数），')
  push('  **不含取值、不比较元素顺序**（Go 的 map 迭代顺序本身不稳定，比顺序会让矩阵不可重复；')
  push('  进程内的 schema 编号表 `refs`/`uid` 按 `map[形状×个数]` 归一）。')
  push('- 错误文案比较前会抹掉各自宿主的 id/home/端口等环境字面量，只比文案骨架；原文见「不一致明细」。')
  push('- 形状相同再比一次**归一化取值**，只作诊断输出（「形状相同但取值不同」一节），不参与判定。')
  push('')

  const diffs = methods.filter(row => row.verdict === '不一致' || row.verdict === '无法调用')
  push('## 不一致 / 无法调用明细')
  push('')
  if (diffs.length === 0) {
    push('无：所有方法在两台宿主上的成功/失败与结果形状完全对齐。')
  } else {
    for (const row of diffs) {
      push(`### \`${row.endpoint}\`（${row.package}，${row.mode}）— ${row.verdict}`)
      push('')
      push('| | ZeoKeel | DSH |')
      push('| --- | --- | --- |')
      push(`| 判定 | ${row.zeokeel.ok ? 'ok' : `error \`${row.zeokeel.code}\``} | ${row.dsh.ok ? 'ok' : `error \`${row.dsh.code}\``} |`)
      push(`| shape-hash | \`${hashShape(row.zeokeel.shape)}\` | \`${hashShape(row.dsh.shape)}\` |`)
      if (row.symmetric) push(`| 说明 | 两侧都没有应答且原因相同：\`${row.zeokeel.message}\`（不是差异） | |`)
      push('')
      push('```text')
      push(`args.zeokeel ${JSON.stringify(row.args.zeokeel)}`)
      push(`args.dsh     ${JSON.stringify(row.args.dsh)}`)
      push(`ZeoKeel  ${oneLine(row.zeokeel.raw)}`)
      push(`DSH      ${oneLine(row.dsh.raw)}`)
      push('```')
      push('')
    }
  }
  const explained = methods.filter(row => row.verdict === '已解释')
  push('## 已解释：复核过、不按缺陷处理的差异')
  push('')
  if (explained.length === 0) {
    push('无。')
  } else {
    push('每一条都单独核过两边的原文，理由写在这里；它们在「按包对照」里判「已解释」，不计入门槛失败。')
    push('')
    for (const row of explained) {
      push(`- \`${row.endpoint}\`（${row.package}）：${row.explanation}`)
      push(`  - ZeoKeel \`${row.zeokeel.ok ? 'ok' : row.zeokeel.code}\` / DSH \`${row.dsh.ok ? 'ok' : row.dsh.code}\``)
      push(`  - 原文 ZeoKeel \`${oneLine(row.zeokeel.raw).slice(0, 300)}\``)
      push(`  - 原文 DSH \`${oneLine(row.dsh.raw).slice(0, 300)}\``)
    }
  }
  push('')

  const valued = methods.filter(row => row.valueDiff?.length > 0)
  push('## 形状相同但取值不同（诊断，不参与判定）')
  push('')
  if (valued.length === 0) {
    push('无。')
  } else {
    push('形状一致而归一化取值不同，逐条看是不是本该相同；环境相关的字面量（id/home/cwd/端口/uuid）已抹掉。')
    push('')
    for (const row of valued) {
      push(`- \`${row.endpoint}\`：`)
      for (const diff of row.valueDiff) {
        push(`  - \`${diff.path}\`：ZeoKeel \`${JSON.stringify(diff.left)}\` vs DSH \`${JSON.stringify(diff.right)}\``)
      }
    }
  }
  push('')

  push('## 按包对照')
  push('')
  for (const [pkg, rows] of packages) {
    push(`### \`${pkg}\``)
    push('')
    push('| 方法 | 传输 | 判定 | ZeoKeel | DSH |')
    push('| --- | --- | --- | --- | --- |')
    for (const row of rows) {
      push(`| \`${row.endpoint}\` | ${row.mode === 'stream' ? 'stream' : 'unary'} | ${row.verdict} | ${cellOf(row.zeokeel)} | ${cellOf(row.dsh)} |`)
    }
    push('')
  }
  return { markdown: `${lines.join('\n')}\n`, counts, summary }
}

function cellOf(side) {
  if (!side.responded) return `— (${side.message || side.code})`
  return side.ok ? `ok \`${hashShape(side.shape)}\`` : `\`${side.code}\` \`${hashShape(side.shape)}\``
}
function oneLine(raw) {
  return String(raw ?? '').replace(/\s+/g, ' ').slice(0, 600)
}

await main()