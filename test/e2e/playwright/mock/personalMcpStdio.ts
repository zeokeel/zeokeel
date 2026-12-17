// 在电脑环境里运行的自定义连接（第 23.5.8 节，ADR-413～416）的模拟：platform.federation.mine.stdio.*。
// 安装在后台进行：添加后约 1.2 秒装好；命令里含 notfound → 安装失败（找不到这个包）。
import { type Args, type CallCtx, invalid, type MockBackend } from './backend.ts'
import type { MockMcpServer, PersonalMcpMock } from './personalMcp.ts'

export interface MockStdio {
  kind: 'npm' | 'uv' | 'python' | 'node' | 'command'
  commandLine: string
  package: string
  env: Record<string, string>
  installState: 'installing' | 'ready' | 'failed'
  readyAt: number
  installedAt: string | null
  lastStartedAt: string | null
  running: boolean
  lastExit: string | null
  offline: string[]
  timeoutSec: number
  slug: string
}

const STDIO_TOOLS = [
  { name: 'read_file', title: '读取文件', description: '读取工作区里的文件', readOnly: true },
  { name: 'list_dir', title: '列出目录', description: '列出目录内容', readOnly: true },
  { name: 'write_file', title: '写入文件', description: '写入文件内容', readOnly: false },
]

interface Parsed {
  kind?: MockStdio['kind']
  commandLine?: string
  package?: string
  title?: string
  env: Record<string, string>
  choices: string[]
  remoteUrl?: string
}

/** 简化的识别：npx / uvx / python -m / node / 其他命令；JSON 片段（可带 mcpServers）；网络地址。 */
export function parseStdio(input: string): Parsed {
  const text = input.trim()
  if (text.startsWith('{')) {
    let obj: Record<string, unknown>
    try {
      obj = JSON.parse(text) as Record<string, unknown>
    } catch {
      throw invalid('配置片段不是合法的 JSON', [])
    }
    const servers = (obj.mcpServers ?? obj.servers) as Record<string, Record<string, unknown>> | undefined
    const names = servers ? Object.keys(servers) : []
    const one = servers ? servers[names[0] ?? ''] : obj
    if (!one) throw invalid('配置片段里没有服务', [])
    if (typeof one.url === 'string') return { env: {}, choices: names, remoteUrl: one.url, title: names[0] }
    const line = [String(one.command ?? ''), ...((one.args as string[]) ?? [])].join(' ')
    const p = parseStdio(line)
    return { ...p, env: (one.env as Record<string, string>) ?? {}, choices: names, title: names[0] ?? p.title }
  }
  if (/^https?:\/\//.test(text)) return { env: {}, choices: [], remoteUrl: text }
  const argv = text.split(/\s+/)
  const cmd = argv[0] ?? ''
  if (cmd === 'npx') {
    const pkg = argv.slice(1).find((a) => !a.startsWith('-'))
    if (!pkg) throw invalid('npx 后面需要写包名', [])
    return { kind: 'npm', package: pkg, commandLine: text, title: pkg.split('/').pop(), env: {}, choices: [] }
  }
  if (cmd === 'uvx') {
    const pkg = argv[1] ?? ''
    return { kind: 'uv', package: pkg, commandLine: text, title: pkg, env: {}, choices: [] }
  }
  if (/^python3?$/.test(cmd) && argv[1] === '-m') {
    return { kind: 'python', package: argv[2] ?? '', commandLine: text, title: argv[2], env: {}, choices: [] }
  }
  if (cmd === 'node') return { kind: 'node', package: '', commandLine: text, title: 'node', env: {}, choices: [] }
  return { kind: 'command', package: '', commandLine: text, title: cmd.split('/').pop(), env: {}, choices: [] }
}

const needsInstall = (k: MockStdio['kind']) => k !== 'node' && k !== 'command'

export function stdioView(st: MockStdio) {
  return {
    kind: st.kind,
    commandLine: st.commandLine,
    package: st.package,
    envNames: Object.keys(st.env).sort(),
    installState: st.installState,
    installedAt: st.installedAt,
    lastStartedAt: st.lastStartedAt,
    running: st.running,
    lastExit: st.lastExit,
    lastExitAt: st.lastExit ? '2026-12-16T09:30:00Z' : null,
    installDir: `/mnt/workspace/.zeokeel/mcp/${st.slug}`,
    offline: st.offline,
    timeoutSec: st.timeoutSec,
    needsInstall: needsInstall(st.kind),
  }
}

/** 到了时间就结束安装（列表读取时推进）。 */
export function advanceStdio(s: MockMcpServer): void {
  const st = s.stdio
  if (st?.installState !== 'installing' || Date.now() < st.readyAt) return
  if (st.commandLine.includes('notfound')) {
    st.installState = 'failed'
    s.lastError = '找不到这个包：请检查包名是否写对；如果是公司内部的包，请联系管理员配置软件源'
    return
  }
  st.installState = 'ready'
  st.installedAt = '2026-12-16T09:00:00Z'
  st.lastStartedAt = new Date().toISOString()
  st.running = true
  s.tools = STDIO_TOOLS
  s.lastError = null
}

interface Helpers {
  view: (s: MockMcpServer, conv?: string) => unknown
  mine: (ctx: CallCtx, id: unknown) => MockMcpServer
  needAllowed: () => void
  newId: () => string
}

function envOf(a: unknown, old: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [k, v] of Object.entries((a as Record<string, string | null>) ?? {})) {
    if (v === null) {
      if (k in old) out[k] = old[k] as string
    } else out[k] = v
  }
  return out
}

export function installPersonalMcpStdio(b: MockBackend, m: PersonalMcpMock, h: Helpers): void {
  b.on('platform.federation.mine.stdio.parse', (a: Args) => {
    const p = parseStdio(String(a.input ?? ''))
    if (p.remoteUrl) return { env: {}, choices: p.choices, remoteUrl: p.remoteUrl, title: p.title ?? '' }
    return {
      ...p,
      needsInstall: needsInstall(p.kind ?? 'command'),
      installDir: '/mnt/workspace/.zeokeel/mcp/<短名>',
    }
  })
  b.on('platform.federation.mine.stdio.add', (a: Args, ctx) => {
    h.needAllowed()
    const p = parseStdio(String(a.input ?? ''))
    if (p.remoteUrl) throw invalid('这是网络地址的连接，请选择「网络地址」方式添加', [])
    const title = String(a.title ?? '').trim() || p.title || '连接'
    const slug = title.toLowerCase().replace(/[^a-z0-9]/g, '') || 'files'
    const s: MockMcpServer = {
      id: h.newId(),
      ownerId: ctx.user.id,
      title,
      url: '',
      transport: 'stdio',
      enabled: true,
      token: '',
      headers: {},
      tools: [],
      lastError: null,
      off: new Set(),
      createdAt: '2026-12-16T09:00:00Z',
      stdio: {
        kind: p.kind ?? 'command',
        commandLine: p.commandLine ?? '',
        package: p.package ?? '',
        env: { ...p.env, ...envOf(a.env, {}) },
        installState: 'installing',
        readyAt: Date.now() + 1200,
        installedAt: null,
        lastStartedAt: null,
        running: false,
        lastExit: null,
        offline: (a.offline as string[]) ?? [],
        timeoutSec: Number(a.timeoutSec ?? 60),
        slug,
      },
    }
    m.servers.push(s)
    return h.view(s)
  })
  b.on('platform.federation.mine.stdio.update', (a: Args, ctx) => {
    const s = h.mine(ctx, a.id)
    const st = s.stdio
    if (!st) throw invalid('这个连接不是在电脑环境里运行的连接', [])
    if (typeof a.title === 'string') s.title = a.title
    if (a.env) st.env = envOf(a.env, st.env)
    if (typeof a.input === 'string') {
      const p = parseStdio(a.input)
      st.kind = p.kind ?? 'command'
      st.commandLine = p.commandLine ?? a.input
      st.package = p.package ?? ''
      st.installState = 'installing'
      st.readyAt = Date.now() + 1200
      st.running = false
      s.lastError = null
    }
    return h.view(s)
  })
  b.on('platform.federation.mine.stdio.reinstall', (a: Args, ctx) => {
    h.needAllowed()
    const s = h.mine(ctx, a.id)
    if (!s.stdio) throw invalid('这个连接不是在电脑环境里运行的连接', [])
    s.stdio.installState = 'installing'
    s.stdio.readyAt = Date.now() + 1200
    s.stdio.running = false
    s.lastError = null
    return h.view(s)
  })
  // 重新启动没能启动的连接（不重新安装）；需要安装的连接提示重新安装
  b.on('platform.federation.mine.stdio.restart', (a: Args, ctx) => {
    h.needAllowed()
    const s = h.mine(ctx, a.id)
    if (!s.stdio) throw invalid('这个连接不是在电脑环境里运行的连接', [])
    if (needsInstall(s.stdio.kind)) throw invalid('这个连接需要先安装，请点「重新安装」', [])
    s.stdio.installState = 'installing'
    s.stdio.readyAt = Date.now() + 1200
    s.stdio.running = false
    s.lastError = null
    return h.view(s)
  })
  b.on('platform.federation.mine.stdio.logs', (a: Args, ctx) => {
    const s = h.mine(ctx, a.id)
    const st = s.stdio
    const failed = st?.installState === 'failed'
    return {
      id: s.id,
      installLog: `$ npm install --no-audit --no-fund --prefix /mnt/workspace/.zeokeel/mcp/${st?.slug}/npm ${st?.package}\n${
        failed
          ? `npm error code E404\nnpm error 404 Not Found - GET https://registry.example/${st?.package}`
          : 'added 12 packages in 3s'
      }\n`,
      runLog: st?.lastStartedAt
        ? `[12-16 09:00:01] 启动：npm exec --offline --yes -- ${st.package}\nSecure MCP Filesystem Server running on stdio\n`
        : '',
      live: true,
    }
  })
}

/** 预置一个装好的、在电脑环境里运行的连接。 */
export function seedStdioMcp(m: PersonalMcpMock, ownerId: string, o: Partial<MockStdio> = {}): MockMcpServer {
  const s: MockMcpServer = {
    id: `0193c0de-0000-7000-9000-${String(m.servers.length + 1).padStart(12, '0')}`,
    ownerId,
    title: '文件助手',
    url: '',
    transport: 'stdio',
    enabled: true,
    token: '',
    headers: {},
    tools: STDIO_TOOLS,
    lastError: null,
    off: new Set(),
    createdAt: '2026-12-16T09:00:00Z',
    stdio: {
      kind: 'npm',
      commandLine: 'npx -y @modelcontextprotocol/server-filesystem /mnt/workspace',
      package: '@modelcontextprotocol/server-filesystem',
      env: { API_KEY: 'x' },
      installState: 'ready',
      readyAt: 0,
      installedAt: '2026-12-16T09:00:00Z',
      lastStartedAt: new Date(Date.now() - 2 * 3600_000).toISOString(),
      running: false,
      lastExit: '电脑环境空闲回收时关闭（下次使用时自动启动）',
      offline: [],
      timeoutSec: 60,
      slug: 'files',
      ...o,
    },
  }
  m.servers.push(s)
  return s
}
