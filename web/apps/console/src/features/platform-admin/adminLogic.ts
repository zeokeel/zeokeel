import type {
  AuditOutcome,
  AuditQueryInput,
  ClientPolicy,
  ClientPolicyEntry,
  IdpCreateInput,
  IdpKind,
  IdpUpdateInput,
  JobStatus,
  LdapConfig,
  OAuthClientCreateInput,
  OidcConfig,
  SystemStatusOutput,
} from '@zeokeel/api-client'

export type JsonObjectResult = { ok: true; value: Record<string, unknown> } | { ok: false }

/** 解析配置文本：空文本为 {}；只接受 JSON 对象。 */
export function parseJsonObject(text: string): JsonObjectResult {
  if (text.trim() === '') return { ok: true, value: {} }
  try {
    const v = JSON.parse(text) as unknown
    if (v && typeof v === 'object' && !Array.isArray(v)) return { ok: true, value: v as Record<string, unknown> }
  } catch {
    // 下面返回失败
  }
  return { ok: false }
}

export interface AuditForm {
  app?: string
  userId?: string
  capabilityId?: string
  outcome?: AuditOutcome
  range?: [string, string] | null
}

/** 审计查询条件 → platform.audit.query 的输入。 */
export function auditArgs(f: AuditForm, limit: number, cursor?: string): AuditQueryInput {
  const out: AuditQueryInput = {}
  for (const k of ['app', 'userId', 'capabilityId'] as const) {
    const v = f[k]?.trim()
    if (v) out[k] = v
  }
  if (f.outcome) out.outcome = f.outcome
  if (f.range) {
    out.from = f.range[0]
    out.to = f.range[1]
  }
  out.limit = limit
  if (cursor) out.cursor = cursor
  return out
}

export const canRetryJob = (s: JobStatus | (string & {})) => s === 'failed' || s === 'cancelled'
export const canCancelJob = (s: JobStatus | (string & {})) => s === 'queued' || s === 'running'

/** 任务进度（任意 JSON）→ 百分比：0–1 的小数或 0–100 的数字，{percent} 或 {done, total}；其他结构返回 undefined。 */
export function jobPercent(p: unknown): number | undefined {
  if (typeof p === 'number') return Math.round(p <= 1 ? p * 100 : p)
  if (!p || typeof p !== 'object') return undefined
  const o = p as Record<string, unknown>
  if (typeof o.percent === 'number') return Math.round(o.percent)
  if (typeof o.done === 'number' && typeof o.total === 'number' && o.total > 0)
    return Math.round((o.done / o.total) * 100)
  return undefined
}

/** 任务列表的可选列：所有行都没有进度、都没有可执行的操作（下载导出、重试、取消）时隐藏对应列。 */
export function jobOptionalColumns(items: ReadonlyArray<{ kind: string; status: string; progress?: unknown }>): {
  progress: boolean
  actions: boolean
} {
  return {
    progress: items.some((j) => jobPercent(j.progress) !== undefined),
    actions: items.some(
      (j) => canRetryJob(j.status) || canCancelJob(j.status) || (j.kind === 'app.export' && j.status === 'succeeded'),
    ),
  }
}

/** 实例角色：未上报时按默认配置 [api, worker]（第 3.4 节）。 */
const instanceRoles = (i: { roles?: string[] }) => (i.roles && i.roles.length > 0 ? i.roles : ['api', 'worker'])

/**
 * 系统汇总状态：没有存活的 api 实例或没有存活的 worker 实例为 down；
 * 有失联实例（其余实例仍可服务）或 24 小时内有失败任务为 degraded。
 * 超过 10 分钟未上报的实例已由后端排除并清理（第 11.6 节），不影响状态。
 */
export function overallStatus(s: Pick<SystemStatusOutput, 'instances' | 'jobs'>): 'ok' | 'degraded' | 'down' {
  const alive = s.instances.filter((i) => i.alive)
  const serving = (role: string) => alive.some((i) => instanceRoles(i).includes(role))
  if (!serving('api') || !serving('worker')) return 'down'
  if (alive.length < s.instances.length) return 'degraded'
  if (s.jobs.some((j) => (j.failed24h ?? 0) > 0)) return 'degraded'
  return 'ok'
}

export interface IdpForm {
  name: string
  kind: IdpKind
  enabled: boolean
  /** 密钥：编辑时留空表示不修改。 */
  secret?: string
}

/** 身份源表单 → platform.idp.create（editing = 'new'）或 platform.idp.update 的输入。 */
export function idpInput(editing: 'new', f: IdpForm, config: Record<string, unknown>): IdpCreateInput
export function idpInput(editing: string, f: IdpForm, config: Record<string, unknown>): IdpCreateInput | IdpUpdateInput
export function idpInput(
  editing: string,
  f: IdpForm,
  config: Record<string, unknown>,
): IdpCreateInput | IdpUpdateInput {
  const secret = f.secret ? { secret: f.secret } : {}
  if (editing === 'new') return { name: f.name, kind: f.kind, enabled: f.enabled, config, ...secret }
  return { id: editing, name: f.name, enabled: f.enabled, config, ...secret }
}

export interface OAuthClientForm {
  name: string
  kind: 'registered' | 'service'
  /** 每行一个回调地址（registered）。 */
  redirectUris?: string
  confidential?: boolean
  /** JWKS JSON 文本（service 使用 private_key_jwt 时）。 */
  jwks?: string
}

/** 客户端表单 → platform.oauth.client.create 的输入；jwks 不是合法 JSON 时抛出 SyntaxError。 */
export function oauthClientInput(f: OAuthClientForm): OAuthClientCreateInput {
  const out: OAuthClientCreateInput = { name: f.name.trim(), kind: f.kind }
  if (f.kind === 'registered') {
    out.redirectUris = (f.redirectUris ?? '')
      .split(/\r?\n/)
      .map((u) => u.trim())
      .filter(Boolean)
    if (f.confidential) out.confidential = true
  } else if (f.jwks?.trim()) {
    out.jwks = JSON.parse(f.jwks) as { keys: Record<string, unknown>[] }
  }
  return out
}

/** 客户端访问策略表单 → platform.oauth.client.policy.update 的输入；null 表示清除。 */
export function policyInput(
  clientId: string,
  f: { apps?: string[]; maxStage: ClientPolicyEntry['maxStage'] } | null,
): ClientPolicy {
  if (!f) return { clientId, policy: null }
  const policy: ClientPolicyEntry = { maxStage: f.maxStage }
  if (f.apps && f.apps.length > 0) policy.apps = f.apps
  return { clientId, policy }
}

/** 新建身份源时的配置模板（字段与默认值同后端 platform/idpconfig.go，规格第 9.1.1 节）。 */
export function idpConfigTemplate(kind: IdpKind): OidcConfig | LdapConfig {
  if (kind === 'ldap')
    return { url: '', baseDn: '', bindDn: '', userFilter: '(&(objectClass=person)(uid={username}))', attributes: {} }
  return { issuer: '', clientId: '', scopes: ['openid', 'profile', 'email'], claims: { subject: 'sub' } }
}
