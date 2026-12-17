import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  accountActions,
  accountBudgetState,
  adjustAccount,
  BILLING_ACCOUNTS_KEY,
  BILLING_PRICES_KEY,
  type BillingAccount,
  type BillingPrice,
  billingExportArgs,
  billingRange,
  billingUsageArgs,
  billingUsageKey,
  budgetPayload,
  csvFilename,
  currentPeriodMonth,
  deptAccountsFor,
  exportBillingUsage,
  fetchBillingAccounts,
  fetchBillingPrices,
  fetchBillingUsage,
  formatCost,
  fundPayload,
  orgAccountFor,
  ownUserAccountFor,
  parseAmount,
  periodMonth,
  pricePayload,
  setAccountBudget,
  setModelPrice,
  sortAccounts,
  topupAccount,
} from './billingLogic.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fake(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  } as unknown as ApiClient
  return { client, calls }
}

const NOW = Date.parse('2026-12-15T08:00:00Z')
const MONTH = '2026-12'

const account = (over: Partial<BillingAccount> = {}): BillingAccount => ({
  id: 'acc-1',
  ownerType: 'department',
  ownerId: 'dept-1',
  period: '2026-12-01',
  budget: 100,
  used: 50,
  carryOver: 0,
  updatedAt: '2026-12-15T07:00:00Z',
  ...over,
})

describe('账期与时间范围', () => {
  it('当前账期与账期规范化（UTC）', () => {
    expect(currentPeriodMonth(NOW)).toBe(MONTH)
    expect(currentPeriodMonth(Date.parse('2026-01-03T00:00:00Z'))).toBe('2026-01')
    expect(periodMonth('2026-12-01')).toBe(MONTH)
    expect(periodMonth('2026-12')).toBe(MONTH)
    expect(periodMonth('weird')).toBe('weird')
  })

  it('billingRange：本月从账期首日 00:00 UTC 起；近 7/30 天从当前时刻回溯；to 为当前时刻', () => {
    expect(billingRange('month', NOW)).toEqual({
      from: '2026-12-01T00:00:00.000Z',
      to: '2026-12-15T08:00:00.000Z',
    })
    expect(billingRange('d7', NOW)).toEqual({
      from: '2026-12-08T08:00:00.000Z',
      to: '2026-12-15T08:00:00.000Z',
    })
    expect(billingRange('d30', NOW)).toEqual({
      from: '2026-11-15T08:00:00.000Z',
      to: '2026-12-15T08:00:00.000Z',
    })
    expect(billingRange('month', Date.parse('2026-01-03T00:00:00Z')).from).toBe('2026-01-01T00:00:00.000Z')
    expect(csvFilename({ from: '2026-12-01T00:00:00.000Z', to: '2026-12-15T08:00:00.000Z' })).toBe(
      'billing-usage-2026-12-01_2026-12-15.csv',
    )
  })
})

describe('用量固定窗口（baseNow）：翻页不漂移、导出与列表同窗口', () => {
  it('查询键纳入 baseNow；翻页复用同一 from/to；对账导出与当前列表同一窗口；换 baseNow 后窗口才变化', () => {
    expect(billingUsageKey('month', NOW)).toEqual(['platform.billing.usage.query', 'admin', 'month', NOW])
    expect(billingUsageKey('month', NOW)).not.toEqual(billingUsageKey('month'))
    expect(billingUsageKey('month', NOW)).not.toEqual(billingUsageKey('month', NOW + 1))
    expect(billingUsageKey('d7', NOW)).not.toEqual(billingUsageKey('month', NOW))

    const page1 = billingUsageArgs('d7', NOW)
    const page2 = billingUsageArgs('d7', NOW, 'c2')
    expect(page1).toEqual({
      from: '2026-12-08T08:00:00.000Z',
      to: '2026-12-15T08:00:00.000Z',
      limit: 50,
    })
    // 翻页只带 cursor；from/to 与首页完全一致（不因时间前进而漂移）
    expect(page2).toEqual({ from: page1.from, to: page1.to, limit: 50, cursor: 'c2' })
    expect(billingUsageArgs('d30', NOW).from).toBe('2026-11-15T08:00:00.000Z')
    expect(billingUsageArgs('month', NOW).from).toBe('2026-12-01T00:00:00.000Z')

    // 导出参数与当前展示窗口一致（同一 baseNow）
    expect(billingExportArgs('d7', NOW)).toEqual({ from: page1.from, to: page1.to })
    expect(billingExportArgs('month', NOW)).toEqual(billingRange('month', NOW))

    // 刷新/时间前进后 baseNow 更新 → d7 的 from 才随之前移
    const later = billingUsageArgs('d7', NOW + 60_000)
    expect(later.from).toBe('2026-12-08T08:01:00.000Z')
    expect(later.to).toBe('2026-12-15T08:01:00.000Z')
    expect(billingExportArgs('d7', NOW + 60_000)).toEqual({ from: later.from, to: later.to })
    expect(billingUsageKey('d7', NOW + 60_000)).not.toEqual(billingUsageKey('d7', NOW))
  })
})

describe('账户预算状态、排序与角色', () => {
  it('accountBudgetState：可用额度 = 预算 + 组织结转 - 已用；80% 预警、用尽/超支、未设预算', () => {
    expect(accountBudgetState(account({ budget: 100, used: 50, carryOver: 0 }))).toEqual({
      limit: 100,
      available: 50,
      percent: 50,
      state: 'ok',
    })
    expect(accountBudgetState(account({ budget: 100, used: 80 }))).toMatchObject({ percent: 80, state: 'warning' })
    expect(accountBudgetState(account({ budget: 100, used: 100 }))).toMatchObject({
      available: 0,
      percent: 100,
      state: 'exhausted',
    })
    expect(accountBudgetState(account({ budget: 100, used: 110 }))).toMatchObject({
      available: -10,
      percent: 100,
      state: 'exhausted',
    })
    // 组织账户计入结转；部门账户忽略 carryOver（后端恒 0，前端防御）
    expect(accountBudgetState(account({ ownerType: 'org', budget: 100, used: 100, carryOver: 20 }))).toMatchObject({
      limit: 120,
      available: 20,
      percent: 83,
      state: 'warning',
    })
    expect(accountBudgetState(account({ budget: 100, used: 100, carryOver: 20 }))).toMatchObject({
      limit: 100,
      state: 'exhausted',
    })
    expect(accountBudgetState(account({ budget: 0, used: 0 }))).toEqual({
      limit: 0,
      available: 0,
      percent: 0,
      state: 'empty',
    })
    expect(accountBudgetState(account({ budget: 0, used: 5 }))).toMatchObject({
      available: -5,
      percent: 100,
      state: 'exhausted',
    })
  })

  it('deptAccountsFor：只取当前账期部门账户，按已用降序；orgAccountFor / ownUserAccountFor 按账期与归属', () => {
    const items = [
      account({ id: 'org', ownerType: 'org', ownerId: 'org-1', budget: 100, used: 10, carryOver: 5 }),
      account({ id: 'd1', ownerType: 'department', ownerId: 'dept-1', used: 20 }),
      account({ id: 'd2', ownerType: 'department', ownerId: 'dept-2', used: 40 }),
      account({ id: 'd-old', ownerType: 'department', ownerId: 'dept-1', period: '2026-11-01', used: 99 }),
      account({ id: 'u1', ownerType: 'user', ownerId: 'user-1', used: 5 }),
    ]
    expect(deptAccountsFor(items, MONTH).map((a) => a.id)).toEqual(['d2', 'd1'])
    expect(orgAccountFor(items, MONTH)?.id).toBe('org')
    expect(orgAccountFor(items, '2026-11')).toBeUndefined()
    expect(ownUserAccountFor(items, MONTH, 'user-1')?.id).toBe('u1')
    expect(ownUserAccountFor(items, MONTH, 'user-2')).toBeUndefined()
    // 账户列表：账期倒序 → 组织 → 部门 → 用户 → 已用降序
    const sorted = sortAccounts([
      account({ id: 'u', ownerType: 'user', ownerId: 'user-1', used: 1 }),
      account({ id: 'd', ownerType: 'department', ownerId: 'dept-1', used: 9 }),
      account({ id: 'org', ownerType: 'org', ownerId: 'org-1', used: 2 }),
      account({ id: 'old', ownerType: 'org', ownerId: 'org-1', period: '2026-11-01' }),
    ])
    expect(sorted.map((a) => a.id)).toEqual(['org', 'd', 'u', 'old'])
  })

  it('行操作按 permissions.billing：full 可充值/设预算/调整；dept 仅所辖部门可设预算；readonly / self 只读', () => {
    const dept = account({ ownerType: 'department', ownerId: 'dept-1' })
    const own = account({ ownerType: 'user', ownerId: 'user-1' })
    expect(accountActions('full', dept)).toEqual(['topup', 'set_budget', 'adjust'])
    expect(accountActions('full', own)).toEqual(['topup', 'set_budget', 'adjust'])
    const scope = new Set(['dept-1'])
    expect(accountActions('dept', dept, scope)).toEqual(['set_budget'])
    expect(accountActions('dept', account({ ownerType: 'department', ownerId: 'dept-2' }), scope)).toEqual([])
    expect(accountActions('dept', own, scope)).toEqual([])
    expect(accountActions('readonly', dept, scope)).toEqual([])
    expect(accountActions('self', own)).toEqual([])
  })
})

describe('金额与表单校验', () => {
  it('parseAmount：预算/充值/调整的格式与符号规则', () => {
    expect(parseAmount('100', 'budget')).toEqual({ ok: true, value: 100 })
    expect(parseAmount(' 12.345678 ', 'budget')).toEqual({ ok: true, value: 12.345678 })
    expect(parseAmount('0', 'budget')).toEqual({ ok: true, value: 0 })
    expect(parseAmount('', 'budget')).toEqual({ ok: false, error: 'required' })
    expect(parseAmount('-1', 'budget')).toEqual({ ok: false, error: 'negative' })
    expect(parseAmount('1.1234567', 'budget')).toEqual({ ok: false, error: 'invalid' })
    expect(parseAmount('abc', 'budget')).toEqual({ ok: false, error: 'invalid' })
    expect(parseAmount('0', 'topup')).toEqual({ ok: false, error: 'positive' })
    expect(parseAmount('-5', 'topup')).toEqual({ ok: false, error: 'positive' })
    expect(parseAmount('5', 'topup')).toEqual({ ok: true, value: 5 })
    expect(parseAmount('0', 'adjust')).toEqual({ ok: false, error: 'zero' })
    expect(parseAmount('-5', 'adjust')).toEqual({ ok: true, value: -5 })
    expect(parseAmount('2.5', 'adjust')).toEqual({ ok: true, value: 2.5 })
  })

  it('fundPayload：充值/调整参数 + 备注长度；失败返回字段错误', () => {
    expect(fundPayload('topup', 'acc-1', '10', ' 示例充值 ')).toEqual({
      ok: true,
      input: { accountId: 'acc-1', amount: 10, note: '示例充值' },
    })
    expect(fundPayload('adjust', 'acc-1', '-5', '')).toEqual({
      ok: true,
      input: { accountId: 'acc-1', amount: -5 },
    })
    expect(fundPayload('topup', 'acc-1', '0', '')).toEqual({ ok: false, errors: { amount: 'positive' } })
    expect(fundPayload('adjust', 'acc-1', '0', '')).toEqual({ ok: false, errors: { amount: 'zero' } })
    expect(fundPayload('topup', 'acc-1', '', 'x'.repeat(501))).toEqual({
      ok: false,
      errors: { amount: 'required', note: 'tooLong' },
    })
  })

  it('budgetPayload：组织/新账户/已有账户三种目标；新账户必须选主体；预算不能为负', () => {
    expect(budgetPayload({ kind: 'org' }, '100', MONTH)).toEqual({
      ok: true,
      input: { ownerType: 'org', period: MONTH, budget: 100 },
    })
    expect(budgetPayload({ kind: 'new', ownerType: 'department', ownerId: 'dept-1' }, '30.5', MONTH)).toEqual({
      ok: true,
      input: { ownerType: 'department', ownerId: 'dept-1', period: MONTH, budget: 30.5 },
    })
    expect(budgetPayload({ kind: 'new', ownerType: 'user' }, '30', MONTH)).toEqual({
      ok: false,
      errors: { owner: 'required' },
    })
    expect(
      budgetPayload(
        { kind: 'account', account: account({ ownerType: 'department', ownerId: 'dept-9', period: '2026-11-01' }) },
        '99',
        MONTH,
      ),
    ).toEqual({
      ok: true,
      input: { ownerType: 'department', ownerId: 'dept-9', period: '2026-11-01', budget: 99 },
    })
    expect(budgetPayload({ kind: 'org' }, '-1', MONTH)).toEqual({ ok: false, errors: { budget: 'negative' } })
    expect(budgetPayload({ kind: 'org' }, '', MONTH)).toEqual({ ok: false, errors: { budget: 'required' } })
  })

  it('pricePayload：模型必填、单价 0–4 位小数、缓存价可空、币种 3 位大写；不发送 effectiveFrom（仅立即生效）', () => {
    expect(
      pricePayload({
        modelId: ' deepseek-v4 ',
        inputPerMtok: '2',
        outputPerMtok: '8.5',
        cacheReadPerMtok: '',
        currency: 'cny',
      }),
    ).toEqual({
      ok: true,
      input: { modelId: 'deepseek-v4', inputPerMtok: 2, outputPerMtok: 8.5, currency: 'CNY' },
    })
    expect(
      pricePayload({
        modelId: 'm',
        inputPerMtok: '0',
        outputPerMtok: '0',
        cacheReadPerMtok: '0.25',
        currency: 'USD',
      }),
    ).toEqual({
      ok: true,
      input: { modelId: 'm', inputPerMtok: 0, outputPerMtok: 0, cacheReadPerMtok: 0.25, currency: 'USD' },
    })
    expect(
      pricePayload({ modelId: '', inputPerMtok: '', outputPerMtok: '-1', cacheReadPerMtok: 'x', currency: 'CN' }),
    ).toEqual({
      ok: false,
      errors: {
        modelId: 'required',
        inputPerMtok: 'required',
        outputPerMtok: 'invalid',
        cacheReadPerMtok: 'invalid',
        currency: 'invalid',
      },
    })
    expect(
      pricePayload({
        modelId: 'm',
        inputPerMtok: '1.12345',
        outputPerMtok: '2',
        cacheReadPerMtok: '',
        currency: 'CNY',
      }),
    ).toEqual({ ok: false, errors: { inputPerMtok: 'invalid' } })
  })
})

describe('计费能力调用参数（platform.billing.*）', () => {
  it('账户/价目/用量/导出查询参数与查询键', async () => {
    const { client, calls } = fake({
      'platform.billing.account.list': () => ({ items: [account()] }),
      'platform.billing.price.list': () => ({ items: [] }),
      'platform.billing.usage.query': () => ({ items: [], nextCursor: 'c2' }),
      'platform.billing.usage.export': () => ({ csv: 'id\n1', rows: 1, bytes: 4, sha256: 'a'.repeat(64) }),
    })
    expect(BILLING_ACCOUNTS_KEY).toEqual(['platform.billing.account.list'])
    expect(BILLING_PRICES_KEY).toEqual(['platform.billing.price.list'])
    expect(billingUsageKey('month')).toEqual(['platform.billing.usage.query', 'admin', 'month'])
    expect(billingUsageKey('d7')).not.toEqual(billingUsageKey('month'))
    await fetchBillingAccounts(client)
    await fetchBillingPrices(client)
    const ac = new AbortController()
    const usage = await fetchBillingUsage(client, {
      from: '2026-12-01T00:00:00.000Z',
      to: '2026-12-15T08:00:00.000Z',
      cursor: 'c1',
      signal: ac.signal,
    })
    expect(usage.nextCursor).toBe('c2')
    await exportBillingUsage(client, { from: '2026-12-01T00:00:00.000Z', to: '2026-12-15T08:00:00.000Z' })
    expect(calls).toEqual([
      { cap: 'platform.billing.account.list', args: {}, opts: {} },
      { cap: 'platform.billing.price.list', args: {}, opts: {} },
      {
        cap: 'platform.billing.usage.query',
        args: {
          from: '2026-12-01T00:00:00.000Z',
          to: '2026-12-15T08:00:00.000Z',
          limit: 50,
          cursor: 'c1',
        },
        opts: { signal: ac.signal },
      },
      {
        cap: 'platform.billing.usage.export',
        args: { from: '2026-12-01T00:00:00.000Z', to: '2026-12-15T08:00:00.000Z' },
        opts: {},
      },
    ])
  })

  it('写操作：set_budget / topup / adjust / price.set 透传幂等键（428 确认由 api-client 处理）', async () => {
    const { client, calls } = fake({
      'platform.billing.account.set_budget': () => account(),
      'platform.billing.account.topup': () => account({ budget: 110 }),
      'platform.billing.account.adjust': () => account({ budget: 95 }),
      'platform.billing.price.set': () => ({}) as BillingPrice,
    })
    await setAccountBudget(
      client,
      { ownerType: 'department', ownerId: 'dept-1', period: MONTH, budget: 80 },
      { idempotencyKey: 'k1' },
    )
    await topupAccount(client, { accountId: 'acc-1', amount: 10, note: '充值' }, { idempotencyKey: 'k2' })
    await adjustAccount(client, { accountId: 'acc-1', amount: -5 }, { idempotencyKey: 'k3' })
    await setModelPrice(
      client,
      { modelId: 'm', inputPerMtok: 2, outputPerMtok: 8, currency: 'CNY' },
      { idempotencyKey: 'k4' },
    )
    expect(calls.map((c) => [c.cap, c.args, c.opts])).toEqual([
      [
        'platform.billing.account.set_budget',
        { ownerType: 'department', ownerId: 'dept-1', period: MONTH, budget: 80 },
        { idempotencyKey: 'k1' },
      ],
      ['platform.billing.account.topup', { accountId: 'acc-1', amount: 10, note: '充值' }, { idempotencyKey: 'k2' }],
      ['platform.billing.account.adjust', { accountId: 'acc-1', amount: -5 }, { idempotencyKey: 'k3' }],
      [
        'platform.billing.price.set',
        { modelId: 'm', inputPerMtok: 2, outputPerMtok: 8, currency: 'CNY' },
        { idempotencyKey: 'k4' },
      ],
    ])
    // 金额格式复用现有 formatCost（CNY 默认币种）
    expect(formatCost(1.5, 'CNY')).toBe('¥1.50')
  })
})
