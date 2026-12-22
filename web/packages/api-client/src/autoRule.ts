// 助理 "总是允许" 规则（第 21.8.5 节，ADR-264～266）：
// - 员工：platform.assistant.auto_rule.options / create（从确认卡设置）、list / revoke / hits（设置页 /me/assistant-rules）；
// - 管理员：platform.assistant.auto_rule.policy.get / set（功能开关、可自动执行的最高风险、全员规则数量）。
// 这些能力只在界面暴露，助理本身不能给自己设规则。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type MutOpts = { idempotencyKey?: string; signal?: AbortSignal }

export type AutoRuleScope = 'object' | 'capability'
export type AutoRuleMaxRisk = 'low' | 'medium'

export interface AutoRuleScopeOption {
  scope: AutoRuleScope
  /** 业务标签，例如 "客户关系管理 · 新建/修改客户"。 */
  label: string
  /** 这个范围覆盖的操作标题。 */
  covers: string[]
}

export interface AutoRuleOptions {
  eligible: boolean
  /** 不可设时的原因（disabled / risk / verb / confirm / platform / query / decided / unavailable）。 */
  reason?: string
  scopes: AutoRuleScopeOption[]
  days?: number[]
  defaultDays?: number
}

export interface AutoRule {
  id: string
  scope: AutoRuleScope
  label: string
  covers: string[]
  createdAt?: string
  expiresAt?: string | null
  expired?: boolean
  lastUsedAt?: string | null
  useCount?: number
  /** create：同一范围已有规则时为 true（延长了有效期）。 */
  extended?: boolean
}

export interface AutoRulePolicy {
  enabled: boolean
  maxRisk: AutoRuleMaxRisk
  /** 助理免确认（ADR-500）：员工自己的助理任务不再弹授权与确认卡；旧平台不返回。 */
  autoApprove?: boolean
}

export interface AutoRuleHit {
  at: string
  title: string
  capabilityId?: string
  taskId?: string
  conversationId?: string
}

/** 确认卡能否设 "总是允许"、可选范围与有效期。 */
export async function getAutoRuleOptions(
  client: Caller,
  confirmationId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<AutoRuleOptions> {
  return client.call<AutoRuleOptions>(
    'platform.assistant.auto_rule.options',
    { confirmationId },
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 把确认卡上的这类操作设为总是允许（同一范围已有时延长有效期）。 */
export async function createAutoRule(
  client: Caller,
  input: { confirmationId: string; scope: AutoRuleScope; days: number },
  opts: MutOpts = {},
): Promise<AutoRule> {
  return client.call<AutoRule>('platform.assistant.auto_rule.create', { ...input }, opts)
}

/** 本人的规则（含已过期、不含已撤销）与管理员策略。 */
export async function listAutoRules(
  client: Caller,
  opts: { signal?: AbortSignal } = {},
): Promise<{ items: AutoRule[]; policy: AutoRulePolicy }> {
  return client.call<{ items: AutoRule[]; policy: AutoRulePolicy }>(
    'platform.assistant.auto_rule.list',
    {},
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 撤销一条规则（之后同类操作重新请员工确认）。 */
export async function revokeAutoRule(
  client: Caller,
  ruleId: string,
  opts: MutOpts = {},
): Promise<{ ruleId: string; revoked: boolean }> {
  return client.call<{ ruleId: string; revoked: boolean }>('platform.assistant.auto_rule.revoke', { ruleId }, opts)
}

/** 一条规则最近的自动执行记录。 */
export async function listAutoRuleHits(
  client: Caller,
  ruleId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<{ items: AutoRuleHit[] }> {
  return client.call<{ items: AutoRuleHit[] }>(
    'platform.assistant.auto_rule.hits',
    { ruleId },
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 管理员：策略与全员规则数量（不含规则内容）。 */
export async function getAutoRulePolicy(
  client: Caller,
  opts: { signal?: AbortSignal } = {},
): Promise<AutoRulePolicy & { activeRules: number; users: number }> {
  return client.call<AutoRulePolicy & { activeRules: number; users: number }>(
    'platform.assistant.auto_rule.policy.get',
    {},
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 管理员：开关与最高风险。 */
export async function setAutoRulePolicy(
  client: Caller,
  input: Partial<AutoRulePolicy>,
  opts: MutOpts = {},
): Promise<AutoRulePolicy> {
  return client.call<AutoRulePolicy>('platform.assistant.auto_rule.policy.set', { ...input }, opts)
}

export type AutoRuleReasonKey = 'disabled' | 'risk' | 'always_confirm' | 'decided' | 'other'

/** 不可设规则的原因 → 文案键。 */
export function autoRuleReasonKey(reason: string | undefined): AutoRuleReasonKey {
  switch (reason) {
    case 'disabled':
    case 'risk':
    case 'decided':
      return reason
    case 'verb':
    case 'confirm':
    case 'platform':
    case 'query':
      return 'always_confirm'
    default:
      return 'other'
  }
}
