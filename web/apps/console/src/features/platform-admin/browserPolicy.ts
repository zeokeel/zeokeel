// 浏览器插件站点黑名单（platform.browser.policy.get / set，第 20.6.5、16.8 节）。
// 校验规则与后端 NormalizeBrowserSiteBlocklist 对齐：主机名或 *. 后缀、仅小写字母/数字/连字符/点、
// 归一化大小写与尾点、去重保序、最多 1000 条；留空是合法的空名单（硬禁止项始终生效）。
import { type ApiClient, ApiError } from '@zeokeel/api-client'
import type { BrowserDeployInfo } from './browserDeploy.ts'

type Caller = Pick<ApiClient, 'call'>

/** platform.browser.policy.get 的输出。 */
export interface BrowserPolicy {
  siteBlocklist: string[]
  /** 代码级硬禁止协议前缀（只读展示，不可配置或放宽）。 */
  hardForbidden: string[]
  /** 当前名单是否等于默认的银行、支付、政府类站点名单。 */
  isDefault: boolean
  defaultSiteBlocklist: string[]
  /** 企业统一部署（组策略）信息（ADR-475）；旧平台没有该字段。 */
  deploy?: BrowserDeployInfo
}

/** platform.browser.policy.set 的输入：siteBlocklist 与 restoreDefault 互斥。 */
export interface BrowserPolicySetInput {
  siteBlocklist?: string[]
  restoreDefault?: boolean
}

export const MAX_BLOCKLIST = 1000
export const POLICY_QUERY_KEY = ['platform.browser.policy.get'] as const

export interface BlocklistProblem {
  /** 输入文本中的行号（从 1 开始）。 */
  line: number
  raw: string
  reason: 'invalid'
}

export interface BlocklistParseResult {
  /** 归一化、去重后的合法条目（保持输入顺序）。 */
  entries: string[]
  problems: BlocklistProblem[]
  /** 去重后的条目超过 1000 条。 */
  tooMany: boolean
}

const FORBIDDEN_CHARS = /[\s/\\@?#:%*]/

/** 归一化并校验单个主机名（不含通配前缀）；非法返回 null。非 ASCII 主机名交给后端做 IDN 归一化。 */
function normalizeHost(raw: string): string | null {
  const host = raw.trim().toLowerCase().replace(/\.+$/, '')
  if (host === '' || host.length > 253) return null
  if (FORBIDDEN_CHARS.test(host)) return null
  // 非 ASCII（IDN）：浏览器端不做 punycode 转换，交给后端归一化与最终校验
  // 非 ASCII 字符（IDN）：交给后端做 punycode 归一化与最终校验
  if ([...host].some((c) => c.charCodeAt(0) > 0x7f)) return host
  for (const label of host.split('.')) {
    if (label.length === 0 || label.length > 63) return null
    if (label.startsWith('-') || label.endsWith('-')) return null
    if (!/^[a-z0-9-]+$/.test(label)) return null
  }
  return host
}

/** 归一化单条黑名单条目：`*.` 通配后缀或普通主机名；非法返回 null。 */
export function normalizeBlockEntry(raw: string): string | null {
  const s = raw.trim()
  if (s === '') return null
  let suffix = false
  let rest = s
  if (rest.startsWith('*.')) {
    suffix = true
    rest = rest.slice(2)
  }
  const host = normalizeHost(rest)
  if (!host) return null
  return suffix ? `*.${host}` : host
}

/** 多行输入 → 条目、行内错误与超限标记。空行忽略；重复条目去重；非法条目按行号报告。 */
export function parseBlocklistText(text: string): BlocklistParseResult {
  const entries: string[] = []
  const problems: BlocklistProblem[] = []
  const seen = new Set<string>()
  const lines = text.split(/\r?\n/)
  for (let i = 0; i < lines.length; i++) {
    const raw = (lines[i] ?? '').trim()
    if (raw === '') continue
    const entry = normalizeBlockEntry(raw)
    if (!entry) {
      problems.push({ line: i + 1, raw, reason: 'invalid' })
      continue
    }
    if (seen.has(entry)) continue
    seen.add(entry)
    entries.push(entry)
  }
  return { entries, problems, tooMany: entries.length > MAX_BLOCKLIST }
}

/** 已保存的名单 → 多行文本（回填编辑框）。 */
export function formatBlocklistText(entries: readonly string[]): string {
  return entries.join('\n')
}

export function blocklistSaveInput(entries: readonly string[]): BrowserPolicySetInput {
  return { siteBlocklist: [...entries] }
}

export function restoreDefaultInput(): BrowserPolicySetInput {
  return { restoreDefault: true }
}

function sameBlocklist(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i])
}

/** 保存请求是否已落库：用于「保存成功但推送失败」时核对读回的策略。 */
export function policyMatchesPayload(payload: BrowserPolicySetInput, policy: BrowserPolicy): boolean {
  const expected = payload.restoreDefault ? policy.defaultSiteBlocklist : (payload.siteBlocklist ?? [])
  return sameBlocklist(expected, policy.siteBlocklist)
}

/**
 * 判断一次保存失败是否属于「已保存但推送失败」：后端返回 unavailable（且可带 details.saved=true），
 * 或读回的策略已等于本次提交的名单。其它错误（如 403 / 校验失败）返回 false。
 */
export function isSavedPushFailure(
  error: unknown,
  payload: BrowserPolicySetInput,
  refreshed?: BrowserPolicy | null,
): boolean {
  if (!(error instanceof ApiError) || error.code !== 'unavailable') return false
  if (error.details?.saved === true) return true
  return !!refreshed && policyMatchesPayload(payload, refreshed)
}

/** 读取站点黑名单（任何登录用户可读；保存仅平台管理员）。 */
export function browserPolicyQuery(client: Caller) {
  return {
    queryKey: POLICY_QUERY_KEY,
    queryFn: async ({ signal }: { signal?: AbortSignal } = {}): Promise<BrowserPolicy> =>
      client.call<BrowserPolicy>('platform.browser.policy.get', {}, { signal }),
  }
}

/** 保存替换后的站点黑名单（Confirm=human，由 api-client 的确认对话框负责）。 */
export async function saveBrowserPolicy(
  client: Caller,
  input: BrowserPolicySetInput,
  opts: { idempotencyKey?: string } = {},
): Promise<BrowserPolicy> {
  return client.call<BrowserPolicy>('platform.browser.policy.set', { ...input }, opts)
}

/** 恢复默认站点黑名单（Confirm=human）。 */
export async function restorePolicy(client: Caller, opts: { idempotencyKey?: string } = {}): Promise<BrowserPolicy> {
  return client.call<BrowserPolicy>('platform.browser.policy.set', { restoreDefault: true }, opts)
}
