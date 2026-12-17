// /admin/models/billing 的纯逻辑与能力调用参数（platform.billing.*，第 10.13、20.5 节）。
// 可见范围读 platform.me.permissions.billing（ADR-232、237，后端 handler 同样裁剪）：
//   full（平台管理员）：全部账户/价目/用量，可设预算、充值、调整、改价、导出对账 CSV；
//   dept（分级管理员）：所辖部门账户与用量 + 本人账户/用量；仅能调低所辖部门预算；充值/调整/价目/导出不可用；
//   readonly（审计员）：全部账户与用量只读，任何写操作服务端拒绝；self：只看本人。
import type { ApiClient, BillingAccess } from '@zeokeel/api-client'
import { downloadText } from '@zeokeel/ui'
import {
  formatCost,
  formatTokens,
  purposeKey,
  type UsageItem,
  type UsageTotals,
  usageTotals,
} from '../../shared/usageLogic.ts'

export type { UsageItem, UsageTotals }
export { formatCost, formatTokens, purposeKey, usageTotals }

type Caller = Pick<ApiClient, 'call'>

/** 计费界面范围：platform.me.permissions.billing（ADR-232、237）：full 全部可写、dept 所辖部门、readonly 只读、self 本人。 */
export type BillingRole = BillingAccess

export type BillingOwnerType = 'org' | 'department' | 'user'

export interface BillingAccount {
  id: string
  ownerType: BillingOwnerType | (string & {})
  ownerId: string
  period: string
  budget: number
  used: number
  carryOver: number
  updatedAt: string
}

export interface BillingAccountListOutput {
  items: BillingAccount[]
}

export interface BillingPrice {
  modelId: string
  inputPerMtok: number
  outputPerMtok: number
  cacheReadPerMtok?: number | null
  /** 缓存写入单价；空为按输入价（ADR-281）。 */
  cacheWritePerMtok?: number | null
  currency: string
  effectiveFrom: string
  effectiveTo?: string | null
}

export interface BillingPriceListOutput {
  items: BillingPrice[]
}

export interface BillingUsageOutput {
  items: UsageItem[]
  nextCursor?: string
}

export interface BillingExportOutput {
  csv: string
  rows: number
  bytes: number
  sha256: string
}

export interface BillingRange {
  from: string
  to: string
}

/** 用量/导出的时间范围预设：本月（默认，对账自然月）、近 7 天、近 30 天；均 ≤ 93 天导出上限。 */
export const BILLING_RANGES = ['month', 'd7', 'd30'] as const
export type BillingRangeKind = (typeof BILLING_RANGES)[number]
export const DEFAULT_BILLING_RANGE: BillingRangeKind = 'month'
/** 每页明细条数（后端允许 1–500）。 */
export const BILLING_USAGE_LIMIT = 50

export const BILLING_ACCOUNTS_KEY = ['platform.billing.account.list'] as const
export const BILLING_PRICES_KEY = ['platform.billing.price.list'] as const

function pad2(n: number): string {
  return n < 10 ? `0${n}` : String(n)
}

/** 当前账期（UTC，YYYY-MM）。账期与用量按 UTC 边界（后端 OpenBillingPeriod 同口径）。 */
export function currentPeriodMonth(now: number): string {
  const d = new Date(now)
  return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}`
}

/** 账户 period（YYYY-MM-DD 或 YYYY-MM）→ 账期月 YYYY-MM。 */
export function periodMonth(period: string): string {
  return /^\d{4}-\d{2}/.test(period) ? period.slice(0, 7) : period
}

/** 时间范围：[from, to)；本月从账期首日 00:00 UTC 起；近 N 天从当前时刻回溯。 */
export function billingRange(kind: BillingRangeKind, now: number): BillingRange {
  const to = new Date(now).toISOString()
  if (kind === 'month') return { from: `${currentPeriodMonth(now)}-01T00:00:00.000Z`, to }
  const days = kind === 'd7' ? 7 : 30
  return { from: new Date(now - days * 86_400_000).toISOString(), to }
}

/** 用量查询键：带固定 baseNow 时纳入查询键，翻页/切换筛选复用同一时间窗口（与 /me/usage 的 baseNow 模式一致）。 */
export function billingUsageKey(kind: BillingRangeKind, baseNow?: number): readonly (string | number)[] {
  return baseNow === undefined
    ? ['platform.billing.usage.query', 'admin', kind]
    : ['platform.billing.usage.query', 'admin', kind, baseNow]
}

/** 用量查询参数（from/to/limit/cursor）：同一 kind + baseNow 下翻页 from/to 恒定（不随翻页漂移）。 */
export function billingUsageArgs(
  kind: BillingRangeKind,
  baseNow: number,
  cursor?: string,
): { from: string; to: string; limit: number; cursor?: string } {
  const { from, to } = billingRange(kind, baseNow)
  return {
    from,
    to,
    limit: BILLING_USAGE_LIMIT,
    ...(cursor ? { cursor } : {}),
  }
}

/** 对账导出参数：与当前展示的用量列表使用同一 kind + baseNow 固定窗口。 */
export function billingExportArgs(kind: BillingRangeKind, baseNow: number): BillingRange {
  return billingRange(kind, baseNow)
}

export function csvFilename(range: BillingRange): string {
  return `billing-usage-${range.from.slice(0, 10)}_${range.to.slice(0, 10)}.csv`
}

export interface AccountBudgetState {
  /** 可用额度基数：预算 + 组织结转（部门/用户忽略 carryOver）。 */
  limit: number
  available: number
  /** 执行率百分比（0–100，向下取整前四舍五入；超支封顶 100）。 */
  percent: number
  state: 'ok' | 'warning' | 'exhausted' | 'empty'
}

/** 账户预算执行状态：可用额度 = 预算 + 组织结转 - 已用；≥80% 预警，≥100% 用尽/超支，无预算为空。 */
export function accountBudgetState(
  a: Pick<BillingAccount, 'ownerType' | 'budget' | 'used' | 'carryOver'>,
): AccountBudgetState {
  const limit = a.budget + (a.ownerType === 'org' ? a.carryOver : 0)
  const available = limit - a.used
  let state: AccountBudgetState['state']
  if (limit <= 0) state = a.used > 0 ? 'exhausted' : 'empty'
  else if (a.used >= limit) state = 'exhausted'
  else if (a.used >= 0.8 * limit) state = 'warning'
  else state = 'ok'
  const percent = limit > 0 ? Math.min(100, Math.round((a.used / limit) * 100)) : a.used > 0 ? 100 : 0
  return { limit, available, percent, state }
}

const OWNER_RANK: Readonly<Record<string, number>> = { org: 0, department: 1, user: 2 }

/** 当前账期的部门账户（用于部门预算执行排行）：按已用降序，其次预算降序、ownerId。 */
export function deptAccountsFor(accounts: readonly BillingAccount[], month: string): BillingAccount[] {
  return accounts
    .filter((a) => a.ownerType === 'department' && periodMonth(a.period) === month)
    .slice()
    .sort((a, b) => b.used - a.used || b.budget - a.budget || a.ownerId.localeCompare(b.ownerId))
}

export function orgAccountFor(accounts: readonly BillingAccount[], month: string): BillingAccount | undefined {
  return accounts.find((a) => a.ownerType === 'org' && periodMonth(a.period) === month)
}

export function ownUserAccountFor(
  accounts: readonly BillingAccount[],
  month: string,
  userId: string | undefined,
): BillingAccount | undefined {
  if (!userId) return undefined
  return accounts.find((a) => a.ownerType === 'user' && a.ownerId === userId && periodMonth(a.period) === month)
}

/** 账户列表排序：账期倒序 → 组织/部门/用户 → 已用降序 → id。 */
export function sortAccounts(accounts: readonly BillingAccount[]): BillingAccount[] {
  return accounts.slice().sort((a, b) => {
    if (a.period !== b.period) return a.period < b.period ? 1 : -1
    const ra = OWNER_RANK[a.ownerType] ?? 9
    const rb = OWNER_RANK[b.ownerType] ?? 9
    if (ra !== rb) return ra - rb
    if (a.used !== b.used) return b.used - a.used
    return a.id.localeCompare(b.id)
  })
}

export type AccountAction = 'topup' | 'set_budget' | 'adjust'

/**
 * 账户行可执行操作（按钮可见性；最终限制仍由后端强制）：
 * full 全部；dept 仅所辖部门账户的「设置预算」；readonly（审计员）/ self 只读。
 */
export function accountActions(
  role: BillingRole,
  account: Pick<BillingAccount, 'ownerType' | 'ownerId'>,
  scopeDepts?: ReadonlySet<string>,
): AccountAction[] {
  if (role === 'full') return ['topup', 'set_budget', 'adjust']
  if (role === 'dept' && account.ownerType === 'department' && scopeDepts?.has(account.ownerId)) {
    return ['set_budget']
  }
  return []
}

// ---------- 表单校验与参数构造 ----------

export type AmountError = 'required' | 'invalid' | 'negative' | 'zero' | 'positive'
export type AmountMode = 'budget' | 'topup' | 'adjust'

const AMOUNT_RE = /^-?\d+(\.\d{1,6})?$/

/** 金额解析（最多 6 位小数，与后端 numeric(14,6) 一致）；按用途校验符号。 */
export function parseAmount(
  text: string,
  mode: AmountMode,
): { ok: true; value: number } | { ok: false; error: AmountError } {
  const t = text.trim()
  if (t === '') return { ok: false, error: 'required' }
  if (!AMOUNT_RE.test(t)) return { ok: false, error: 'invalid' }
  const value = Number(t)
  if (!Number.isFinite(value)) return { ok: false, error: 'invalid' }
  if (mode === 'budget' && value < 0) return { ok: false, error: 'negative' }
  if (mode === 'topup' && value <= 0) return { ok: false, error: 'positive' }
  if (mode === 'adjust' && value === 0) return { ok: false, error: 'zero' }
  return { ok: true, value }
}

export type FundInput = {
  accountId: string
  amount: number
  note?: string
}

export interface FundFormErrors {
  amount?: AmountError
  note?: 'tooLong'
}

/** 充值/调整预算表单 → 能力参数；备注可选、最长 500 字符（按字符数）。 */
export function fundPayload(
  mode: 'topup' | 'adjust',
  accountId: string,
  amountText: string,
  note: string,
): { ok: true; input: FundInput } | { ok: false; errors: FundFormErrors } {
  const errors: FundFormErrors = {}
  const parsed = parseAmount(amountText, mode)
  if (!parsed.ok) errors.amount = parsed.error
  const trimmed = note.trim()
  if ([...trimmed].length > 500) errors.note = 'tooLong'
  if (!parsed.ok || errors.note) return { ok: false, errors }
  return {
    ok: true,
    input: { accountId, amount: parsed.value, ...(trimmed ? { note: trimmed } : {}) },
  }
}

export type BudgetTarget =
  | { kind: 'org' }
  | { kind: 'new'; ownerType: 'department' | 'user'; ownerId?: string | undefined }
  | { kind: 'account'; account: Pick<BillingAccount, 'ownerType' | 'ownerId' | 'period'> }

export type BudgetInput = {
  ownerType: string
  ownerId?: string
  period: string
  budget: number
}

export interface BudgetFormErrors {
  budget?: AmountError
  owner?: 'required'
}

/** 设置预算表单 → 能力参数：组织/新账户用当前账期；已有账户沿用其账期；新账户必须选主体。 */
export function budgetPayload(
  target: BudgetTarget,
  budgetText: string,
  currentPeriod: string,
): { ok: true; input: BudgetInput } | { ok: false; errors: BudgetFormErrors } {
  const errors: BudgetFormErrors = {}
  const parsed = parseAmount(budgetText, 'budget')
  if (!parsed.ok) errors.budget = parsed.error
  let ownerType: string
  let ownerId: string | undefined
  let period: string
  if (target.kind === 'org') {
    ownerType = 'org'
    period = currentPeriod
  } else if (target.kind === 'new') {
    ownerType = target.ownerType
    ownerId = target.ownerId
    period = currentPeriod
    if (!ownerId) errors.owner = 'required'
  } else {
    ownerType = target.account.ownerType
    ownerId = target.account.ownerId
    period = target.account.period
  }
  if (!parsed.ok || errors.owner) return { ok: false, errors }
  return {
    ok: true,
    input: { ownerType, ...(ownerId ? { ownerId } : {}), period, budget: parsed.value },
  }
}

export interface PriceForm {
  modelId: string
  inputPerMtok: string
  outputPerMtok: string
  cacheReadPerMtok: string
  /** 缓存写入单价（ADR-281）；空为按输入价。 */
  cacheWritePerMtok?: string
  currency: string
}

export type PriceInput = {
  modelId: string
  inputPerMtok: number
  outputPerMtok: number
  cacheReadPerMtok?: number
  cacheWritePerMtok?: number
  currency: string
}

export interface PriceFormErrors {
  modelId?: 'required'
  inputPerMtok?: 'required' | 'invalid'
  outputPerMtok?: 'required' | 'invalid'
  cacheReadPerMtok?: 'invalid'
  cacheWritePerMtok?: 'invalid'
  currency?: 'invalid'
}

const RATE_RE = /^\d+(\.\d{1,4})?$/

function parseRate(text: string): { ok: true; value: number } | { ok: false; error: 'required' | 'invalid' } {
  const t = text.trim()
  if (t === '') return { ok: false, error: 'required' }
  if (!RATE_RE.test(t)) return { ok: false, error: 'invalid' }
  const value = Number(t)
  if (!Number.isFinite(value)) return { ok: false, error: 'invalid' }
  return { ok: true, value }
}

/**
 * 价目表单 → platform.billing.price.set 参数：单价 0–4 位小数；缓存价留空表示按输入价；币种 3 位大写；
 * 不发送 effectiveFrom（首批仅支持立即生效）；改价会关闭当前区间并开新区间。
 */
export function pricePayload(
  form: PriceForm,
): { ok: true; input: PriceInput } | { ok: false; errors: PriceFormErrors } {
  const errors: PriceFormErrors = {}
  const modelId = form.modelId.trim()
  if (modelId === '') errors.modelId = 'required'
  const input = parseRate(form.inputPerMtok)
  if (!input.ok) errors.inputPerMtok = input.error
  const output = parseRate(form.outputPerMtok)
  if (!output.ok) errors.outputPerMtok = output.error
  let cache: number | undefined
  if (form.cacheReadPerMtok.trim() !== '') {
    const parsedCache = parseRate(form.cacheReadPerMtok)
    if (parsedCache.ok) cache = parsedCache.value
    else errors.cacheReadPerMtok = 'invalid'
  }
  let cacheWrite: number | undefined
  if ((form.cacheWritePerMtok ?? '').trim() !== '') {
    const parsed = parseRate(form.cacheWritePerMtok ?? '')
    if (parsed.ok) cacheWrite = parsed.value
    else errors.cacheWritePerMtok = 'invalid'
  }
  const currency = form.currency.trim().toUpperCase()
  if (!/^[A-Z]{3}$/.test(currency)) errors.currency = 'invalid'
  if (
    errors.modelId ||
    errors.inputPerMtok ||
    errors.outputPerMtok ||
    errors.cacheReadPerMtok ||
    errors.cacheWritePerMtok ||
    errors.currency
  ) {
    return { ok: false, errors }
  }
  if (!input.ok || !output.ok) return { ok: false, errors }
  return {
    ok: true,
    input: {
      modelId,
      inputPerMtok: input.value,
      outputPerMtok: output.value,
      ...(cache !== undefined ? { cacheReadPerMtok: cache } : {}),
      ...(cacheWrite !== undefined ? { cacheWritePerMtok: cacheWrite } : {}),
      currency,
    },
  }
}

// ---------- 能力调用参数 ----------

export async function fetchBillingAccounts(
  client: Caller,
  opts: { signal?: AbortSignal } = {},
): Promise<BillingAccountListOutput> {
  return client.call<BillingAccountListOutput>(
    'platform.billing.account.list',
    {},
    opts.signal ? { signal: opts.signal } : {},
  )
}

export async function fetchBillingPrices(
  client: Caller,
  opts: { signal?: AbortSignal } = {},
): Promise<BillingPriceListOutput> {
  return client.call<BillingPriceListOutput>(
    'platform.billing.price.list',
    {},
    opts.signal ? { signal: opts.signal } : {},
  )
}

export async function fetchBillingUsage(
  client: Caller,
  opts: { from: string; to: string; cursor?: string; limit?: number; signal?: AbortSignal },
): Promise<BillingUsageOutput> {
  const args: Record<string, unknown> = {
    from: opts.from,
    to: opts.to,
    limit: opts.limit ?? BILLING_USAGE_LIMIT,
  }
  if (opts.cursor) args.cursor = opts.cursor
  return client.call<BillingUsageOutput>(
    'platform.billing.usage.query',
    args,
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 导出对账 CSV（同步返回 csv 文本；Blob 下载在页面侧完成）。 */
export async function exportBillingUsage(
  client: Caller,
  range: BillingRange,
  opts: { idempotencyKey?: string } = {},
): Promise<BillingExportOutput> {
  return client.call<BillingExportOutput>('platform.billing.usage.export', { from: range.from, to: range.to }, opts)
}

export async function setAccountBudget(
  client: Caller,
  input: BudgetInput,
  opts: { idempotencyKey?: string } = {},
): Promise<BillingAccount> {
  return client.call<BillingAccount>('platform.billing.account.set_budget', input, opts)
}

export async function topupAccount(
  client: Caller,
  input: FundInput,
  opts: { idempotencyKey?: string } = {},
): Promise<BillingAccount> {
  return client.call<BillingAccount>('platform.billing.account.topup', input, opts)
}

export async function adjustAccount(
  client: Caller,
  input: FundInput,
  opts: { idempotencyKey?: string } = {},
): Promise<BillingAccount> {
  return client.call<BillingAccount>('platform.billing.account.adjust', input, opts)
}

export async function setModelPrice(
  client: Caller,
  input: PriceInput,
  opts: { idempotencyKey?: string } = {},
): Promise<BillingPrice> {
  return client.call<BillingPrice>('platform.billing.price.set', input, opts)
}

/** 下载 CSV（仅浏览器；SSR/测试环境无 document 时安全跳过，实现见 @zeokeel/ui downloadText）。 */
export function downloadCsvFile(filename: string, csv: string): void {
  downloadText(filename, csv, 'text/csv;charset=utf-8')
}
