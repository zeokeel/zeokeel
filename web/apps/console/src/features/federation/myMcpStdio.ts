// 在员工电脑环境里运行的自定义连接（第 23.5.8 节，ADR-413～416）：表单与状态的纯逻辑。

import type { PersonalMcpServer, StdioInfo, StdioKind } from './myMcp.ts'

export interface EnvRow {
  name: string
  value: string
  /** 编辑时：已保存的变量，值为空表示保留原值。 */
  keep?: boolean
}

export interface StdioDraft {
  title: string
  /** 启动命令或粘贴的配置片段。 */
  input: string
  /** 片段里有多个服务时选哪一个。 */
  pick: string
  env: EnvRow[]
  /** 离线安装包：工作区里的相对路径，一行一个。 */
  offline: string
  timeoutSec: number | null
}

/** stdio.parse 的结果。 */
export interface StdioParse {
  kind?: StdioKind
  commandLine?: string
  package?: string
  needsInstall?: boolean
  installDir?: string
  title?: string
  env: Record<string, string>
  choices: string[]
  remoteUrl?: string
}

export interface StdioLogs {
  id: string
  installLog: string
  runLog: string
  live?: boolean
}

export const STDIO_DEFAULT_TIMEOUT = 60

export function emptyStdioDraft(): StdioDraft {
  return { title: '', input: '', pick: '', env: [], offline: '', timeoutSec: null }
}

export function stdioDraftFromServer(s: PersonalMcpServer): StdioDraft {
  const st = s.stdio
  return {
    title: s.title,
    input: st?.commandLine ?? '',
    pick: '',
    env: (st?.envNames ?? []).map((name) => ({ name, value: '', keep: true })),
    offline: (st?.offline ?? []).join('\n'),
    timeoutSec: st && st.timeoutSec !== STDIO_DEFAULT_TIMEOUT ? st.timeoutSec : null,
  }
}

const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/

/** 环境变量行 → 对象；空行忽略；保留原值的行为 null。名称非法、平台保留（ZEOKEEL_）或重复时返回 null。 */
export function envObject(rows: readonly EnvRow[]): Record<string, string | null> | null {
  const out: Record<string, string | null> = {}
  for (const r of rows) {
    const name = r.name.trim()
    if (!name && !r.value) continue
    if (!ENV_NAME.test(name) || name.toUpperCase().startsWith('ZEOKEEL_') || name in out) return null
    out[name] = r.keep && r.value === '' ? null : r.value
  }
  return out
}

export function offlineList(text: string): string[] {
  const out: string[] = []
  for (const line of text.split('\n')) {
    const v = line.trim()
    if (v && !out.includes(v)) out.push(v)
  }
  return out
}

/** 把粘贴片段里识别出的环境变量并入表格（员工已填的名称不覆盖；空白行去掉）。 */
export function mergeParsedEnv(rows: readonly EnvRow[], env: Record<string, string>): EnvRow[] {
  const kept = rows.filter((r) => r.name.trim() || r.value)
  const names = new Set(kept.map((r) => r.name.trim()))
  const added = Object.entries(env)
    .filter(([k]) => !names.has(k))
    .map(([name, value]) => ({ name, value }))
  return [...kept, ...added]
}

/** 表单错误（i18n 键）。 */
export function stdioErrors(d: StdioDraft): Partial<Record<'input' | 'env' | 'timeout', string>> {
  const e: Partial<Record<'input' | 'env' | 'timeout', string>> = {}
  if (!d.input.trim()) e.input = 'myMcp.stdio.err.input'
  if (envObject(d.env) === null) e.env = 'myMcp.stdio.err.env'
  if (d.timeoutSec !== null && (d.timeoutSec < 5 || d.timeoutSec > 600)) e.timeout = 'myMcp.stdio.err.timeout'
  return e
}

export function stdioAddArgs(d: StdioDraft): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  if (d.title.trim()) out.title = d.title.trim()
  out.input = d.input.trim()
  if (d.pick) out.pick = d.pick
  const env = envObject(d.env)
  if (env && Object.keys(env).length > 0) out.env = env
  const off = offlineList(d.offline)
  if (off.length > 0) out.offline = off
  if (d.timeoutSec !== null) out.timeoutSec = d.timeoutSec
  return out
}

export function stdioUpdateArgs(d: StdioDraft, s: PersonalMcpServer): Record<string, unknown> {
  const st = s.stdio
  const out: Record<string, unknown> = { id: s.id }
  if (d.title.trim() && d.title.trim() !== s.title) out.title = d.title.trim()
  if (d.input.trim() !== (st?.commandLine ?? '')) {
    out.input = d.input.trim()
    if (d.pick) out.pick = d.pick
  }
  out.env = envObject(d.env) ?? {}
  const off = offlineList(d.offline)
  if (off.join('\n') !== (st?.offline ?? []).join('\n')) out.offline = off
  const timeout = d.timeoutSec ?? STDIO_DEFAULT_TIMEOUT
  if (timeout !== (st?.timeoutSec ?? STDIO_DEFAULT_TIMEOUT)) out.timeoutSec = timeout
  return out
}

/** 卡片上的运行情况：运行中（启动时间）/ 未运行（上次启动与结束原因）/ 还没启动过。 */
export function stdioRunText(st: StdioInfo): { key: string; at?: string; exit?: string } {
  if (st.running && st.lastStartedAt) return { key: 'myMcp.stdio.running', at: st.lastStartedAt }
  if (st.lastStartedAt) {
    return { key: 'myMcp.stdio.stopped', at: st.lastStartedAt, ...(st.lastExit ? { exit: st.lastExit } : {}) }
  }
  return { key: 'myMcp.stdio.neverStarted' }
}

/** 失败时的状态标签与标题：需要安装的说"安装失败 / 没有装好"；直接运行已有程序的没有安装这一步，说"启动失败 / 没能启动"。 */
export function stdioFailKeys(st: Pick<StdioInfo, 'needsInstall'>): { label: string; title: string } {
  return st.needsInstall
    ? { label: 'myMcp.stdio.installFailed', title: 'myMcp.stdio.failedTitle' }
    : { label: 'myMcp.stdio.startFailed', title: 'myMcp.stdio.startFailedTitle' }
}
