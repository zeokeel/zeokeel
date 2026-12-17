// 「AI 助理」管理页共用的查询与动作（就绪清单、暂停名单、用量聚合、计费开关；第 20.6.6 节）。

import { useQuery } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import { BILLING_ENABLED_SETTING, fetchReadiness, READINESS_KEY } from './readinessLogic.ts'
import { fetchUsageSummary, type SummaryOutput } from './usageReportLogic.ts'

type Caller = Pick<ApiClient, 'call'>

export interface Suspension {
  userId: string
  at: string
  by?: string
  note?: string
}

export const SUSPENSIONS_KEY = ['platform.assistant.suspension.list'] as const

export function summaryKey(args: Record<string, unknown>): readonly unknown[] {
  return ['platform.billing.usage.summary', args]
}

export function useReadiness(enabled: boolean) {
  const client = useApiClient()
  return useQuery({
    queryKey: READINESS_KEY,
    queryFn: ({ signal }) => fetchReadiness(client, { signal }),
    enabled,
  })
}

export function useSuspensions(enabled: boolean) {
  const client = useApiClient()
  return useQuery({
    queryKey: SUSPENSIONS_KEY,
    queryFn: ({ signal }) => client.call<{ items: Suspension[] }>('platform.assistant.suspension.list', {}, { signal }),
    enabled,
  })
}

export function useSummary(args: Record<string, unknown>, enabled: boolean) {
  const client = useApiClient()
  return useQuery<SummaryOutput>({
    queryKey: summaryKey(args),
    queryFn: ({ signal }) => fetchUsageSummary(client, args, { signal }),
    enabled,
  })
}

export async function setSuspension(
  client: Caller,
  userId: string,
  suspended: boolean,
  opts: { idempotencyKey?: string } = {},
): Promise<{ userId: string; suspended: boolean }> {
  return client.call('platform.assistant.suspension.set', { userId, suspended }, opts)
}

/** 计费总开关：经 platform.settings.update 写入（RiskHigh，走第 10.1.1 节人工确认）。 */
export async function setBillingEnabled(
  client: Caller,
  enabled: boolean,
  opts: { idempotencyKey?: string } = {},
): Promise<unknown> {
  return client.call('platform.settings.update', { key: BILLING_ENABLED_SETTING, value: enabled }, opts)
}

/** 按需开通账户时的默认月额度设置（billing.go：SettingBillingDefaultUserBudget / DeptBudget，ADR-196）。 */
export const DEFAULT_USER_BUDGET_SETTING = 'billing.default_user_budget'
export const DEFAULT_DEPT_BUDGET_SETTING = 'billing.default_department_budget'
export const BILLING_DEFAULTS_KEY = ['platform.settings.get', 'billing-defaults'] as const

export interface BillingDefaults {
  user?: number
  department?: number
}

export function billingDefaultsFrom(settings: Record<string, unknown> | undefined): BillingDefaults {
  const num = (v: unknown) => {
    const n = typeof v === 'number' ? v : typeof v === 'string' && v.trim() !== '' ? Number(v) : Number.NaN
    return Number.isFinite(n) && n > 0 ? n : undefined
  }
  const out: BillingDefaults = {}
  const u = num(settings?.[DEFAULT_USER_BUDGET_SETTING])
  const d = num(settings?.[DEFAULT_DEPT_BUDGET_SETTING])
  if (u !== undefined) out.user = u
  if (d !== undefined) out.department = d
  return out
}

export function useBillingDefaults(enabled: boolean) {
  const client = useApiClient()
  return useQuery({
    queryKey: BILLING_DEFAULTS_KEY,
    queryFn: ({ signal }) =>
      client.call<{ settings: Record<string, unknown> }>(
        'platform.settings.get',
        { keys: [DEFAULT_USER_BUDGET_SETTING, DEFAULT_DEPT_BUDGET_SETTING] },
        { signal },
      ),
    enabled,
  })
}

/** 保存默认额度（0 = 不设默认，该层不限额）；settings.update 批量写入，走人工确认。 */
export async function saveBillingDefaults(
  client: Caller,
  v: { user: number; department: number },
  opts: { idempotencyKey?: string } = {},
): Promise<unknown> {
  return client.call(
    'platform.settings.update',
    { values: { [DEFAULT_USER_BUDGET_SETTING]: v.user, [DEFAULT_DEPT_BUDGET_SETTING]: v.department } },
    opts,
  )
}
