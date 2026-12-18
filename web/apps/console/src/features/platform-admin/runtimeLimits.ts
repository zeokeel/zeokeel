// "运行环境" 页 "资源限额"（第 20.2.7 节，ADR-462）：助理电脑的 CPU、内存、工作区空间、会话临时空间。
// 全局默认经 platform.runtime.limits.default.get / set；员工单独设置经 platform.runtime.limits.user.get / set / clear。
// 只有平台管理员可用；不支持按部门设置。界面单位：CPU 按核，内存与空间按 GB；接口单位：毫核与 MB。
import type { ApiClient } from '@zeokeel/api-client'

type Caller = Pick<ApiClient, 'call'>

export type LimitField = 'cpu' | 'memory' | 'workspace' | 'scratch'
export type UserLimitField = Exclude<LimitField, 'scratch'>

export const LIMIT_FIELDS: readonly LimitField[] = ['cpu', 'memory', 'workspace', 'scratch']
export const USER_LIMIT_FIELDS: readonly UserLimitField[] = ['cpu', 'memory', 'workspace']

/** 表单值（核 / GB）；null 表示未填写（员工设置里表示沿用默认）。 */
export type LimitsForm = Record<LimitField, number | null>
export type UserLimitsForm = Record<UserLimitField, number | null>

export interface RuntimeCapacity {
  cpuMillis: number
  memoryMB: number
}

export interface RuntimeLimitDefaults {
  cpuMillis: number
  memoryMB: number
  workspaceMB: number
  sessionScratchMB: number
  capacity: RuntimeCapacity
}

export interface EffectiveLimits {
  cpuMillis: number
  memoryMB: number
  workspaceMB: number
}

export interface UserRuntimeLimits {
  userId: string
  override: Partial<EffectiveLimits>
  effective: EffectiveLimits
}

export const RUNTIME_LIMITS_QUERY_KEY = ['platform.runtime.limits.default.get'] as const
export const userRuntimeLimitsKey = (userId: string) => ['platform.runtime.limits.user.get', userId] as const

const round2 = (n: number) => Math.round(n * 100) / 100
export const coresOf = (millis: number) => round2(millis / 1000)
export const gbOf = (mb: number) => round2(mb / 1024)
const millisOf = (cores: number) => Math.round(cores * 1000)
const mbOf = (gb: number) => Math.round(gb * 1024)

/** 各项范围（界面单位），与后端 runtime_limits.go 一致；CPU、内存上限为本机可用。 */
export function limitRange(field: LimitField, capacity: RuntimeCapacity): { min: number; max: number } {
  switch (field) {
    case 'cpu':
      return { min: 0.25, max: Math.max(0.25, coresOf(capacity.cpuMillis)) }
    case 'memory':
      return { min: 0.25, max: Math.max(0.25, gbOf(capacity.memoryMB)) }
    case 'workspace':
      return { min: 0.25, max: 1024 }
    case 'scratch':
      return { min: 0.25, max: 64 }
  }
}

export function defaultsForm(d: Omit<RuntimeLimitDefaults, 'capacity'>): LimitsForm {
  return {
    cpu: coresOf(d.cpuMillis),
    memory: gbOf(d.memoryMB),
    workspace: gbOf(d.workspaceMB),
    scratch: gbOf(d.sessionScratchMB),
  }
}

export function userForm(override: Partial<EffectiveLimits>): UserLimitsForm {
  return {
    cpu: override.cpuMillis === undefined ? null : coresOf(override.cpuMillis),
    memory: override.memoryMB === undefined ? null : gbOf(override.memoryMB),
    workspace: override.workspaceMB === undefined ? null : gbOf(override.workspaceMB),
  }
}

/** 不合法的项：默认值四项都必填；员工设置 null 表示沿用默认（合法）。 */
export function limitErrors<F extends LimitField>(
  form: Record<F, number | null>,
  capacity: RuntimeCapacity,
  allowNull = false,
): F[] {
  return (Object.keys(form) as F[]).filter((f) => {
    const v = form[f]
    if (v === null) return !allowNull
    const r = limitRange(f, capacity)
    const mapped = f === 'cpu' ? millisOf(v) : mbOf(v)
    const lo = f === 'cpu' ? millisOf(r.min) : mbOf(r.min)
    const hi = f === 'cpu' ? millisOf(r.max) : mbOf(r.max)
    return !Number.isFinite(v) || mapped < lo || mapped > hi
  })
}

export function defaultsInput(form: LimitsForm) {
  return {
    cpuMillis: millisOf(form.cpu ?? 0),
    memoryMB: mbOf(form.memory ?? 0),
    workspaceMB: mbOf(form.workspace ?? 0),
    sessionScratchMB: mbOf(form.scratch ?? 0),
  }
}

export function userLimitsInput(userId: string, form: UserLimitsForm) {
  return {
    userId,
    cpuMillis: form.cpu === null ? null : millisOf(form.cpu),
    memoryMB: form.memory === null ? null : mbOf(form.memory),
    workspaceMB: form.workspace === null ? null : mbOf(form.workspace),
  }
}

export async function getRuntimeLimitDefaults(client: Caller, opts: { signal?: AbortSignal } = {}) {
  return client.call<RuntimeLimitDefaults>('platform.runtime.limits.default.get', {}, opts)
}

export async function setRuntimeLimitDefaults(
  client: Caller,
  form: LimitsForm,
  opts: { idempotencyKey?: string } = {},
) {
  return client.call('platform.runtime.limits.default.set', defaultsInput(form), opts)
}

export async function getUserRuntimeLimits(client: Caller, userId: string, opts: { signal?: AbortSignal } = {}) {
  return client.call<UserRuntimeLimits>('platform.runtime.limits.user.get', { userId }, opts)
}

export async function setUserRuntimeLimits(
  client: Caller,
  userId: string,
  form: UserLimitsForm,
  opts: { idempotencyKey?: string } = {},
) {
  return client.call<UserRuntimeLimits>('platform.runtime.limits.user.set', userLimitsInput(userId, form), opts)
}

export async function clearUserRuntimeLimits(client: Caller, userId: string, opts: { idempotencyKey?: string } = {}) {
  return client.call<UserRuntimeLimits>('platform.runtime.limits.user.clear', { userId }, opts)
}
