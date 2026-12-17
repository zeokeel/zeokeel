// 错误边界的诊断信息（第 12.10.6 节、ADR-260）：编号、模块下载失败识别、可复制的诊断文本。
// 诊断文本只含编号、时间、地址、错误名与消息、浏览器，不含页面数据；地址去掉片段与令牌类查询参数。

/** 诊断编号：`ZK-<毫秒时间 36 进制>-<4 位随机>`，员工报给 IT 时按它在浏览器控制台中检索。 */
export function newDiagnosticId(now: number = Date.now(), rand: () => number = Math.random): string {
  let tail = ''
  for (let i = 0; i < 4; i++) tail += Math.floor(rand() * 36).toString(36)
  // 同一毫秒内连续生成也不重复：随机部分不足以区分时追加计数
  const id = `ZK-${now.toString(36).toUpperCase()}-${tail.toUpperCase()}`
  if (id === lastId) return `${id}${(++seq).toString(36).toUpperCase()}`
  lastId = id
  return id
}
let lastId = ''
let seq = 0

const CHUNK_PATTERNS = [
  /Failed to fetch dynamically imported module/i,
  /Importing a module script failed/i,
  /error loading dynamically imported module/i,
  /Unable to preload CSS/i,
]

/** 前端模块下载失败：通常是新版本发布后，旧页面去取已不存在的按需模块，刷新即可。 */
export function isChunkLoadError(e: unknown): boolean {
  if (!(e instanceof Error)) return false
  if (e.name === 'ChunkLoadError') return true
  return CHUNK_PATTERNS.some((p) => p.test(e.message))
}

/** 一行错误摘要：Error 为 "名称: 消息"；路由错误响应为 "HTTP 状态"；其他转字符串。 */
export function crashSummary(e: unknown): string {
  if (e instanceof Error) return `${e.name}: ${e.message}`
  if (e && typeof e === 'object' && 'status' in e && typeof (e as { status: unknown }).status === 'number') {
    const r = e as { status: number; statusText?: string }
    return `HTTP ${r.status}${r.statusText ? ` ${r.statusText}` : ''}`
  }
  if (e === undefined || e === null) return '未知错误'
  return String(e)
}

const SECRET_PARAM = /token|code|state|secret|password|ticket|key|session/i

/** 地址脱敏：去掉片段，令牌类查询参数的值换成 "***"。 */
function safeHref(href: string): string {
  try {
    const u = new URL(href)
    u.hash = ''
    for (const k of [...u.searchParams.keys()]) if (SECRET_PARAM.test(k)) u.searchParams.set(k, '***')
    return u.toString()
  } catch {
    return href.split(/[?#]/)[0] ?? ''
  }
}

export interface DiagnosticInput {
  id: string
  error: unknown
  at: Date
  href: string
  userAgent: string
}

/** "复制诊断信息" 的文本（中文标签，员工直接粘贴给 IT）。 */
export function diagnosticText(d: DiagnosticInput): string {
  return [
    `诊断编号：${d.id}`,
    `时间：${d.at.toISOString()}`,
    `地址：${safeHref(d.href)}`,
    `错误：${crashSummary(d.error)}`,
    `浏览器：${d.userAgent}`,
  ].join('\n')
}
