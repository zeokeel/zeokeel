// "运行环境" 页 "同时执行数"（第 20.3.6 节，ADR-524）：每个实例同时执行多少个员工的助理任务（会用到助理电脑）。
// 经 platform.runtime.concurrency.get / set；value 为 null 表示按本机内存自动计算（内存 GB × 80% 取整）。只有平台管理员可用。
import type { ApiClient } from '@zeokeel/api-client'

type Caller = Pick<ApiClient, 'call'>

export interface RuntimeConcurrency {
  /** 管理员设置的值；null 表示自动。 */
  value: number | null
  /** 按本机内存自动计算的值。 */
  auto: number
  /** 当前生效的值。 */
  effective: number
  memoryMB: number
}

export const CONCURRENCY_MIN = 1
export const CONCURRENCY_MAX = 100000
export const RUNTIME_CONCURRENCY_QUERY_KEY = ['platform.runtime.concurrency.get'] as const

/** 手动值是否超出范围（1–100000 的整数）。 */
export function concurrencyError(v: number | null): boolean {
  return v === null || !Number.isInteger(v) || v < CONCURRENCY_MIN || v > CONCURRENCY_MAX
}

/** 本机内存（GB，取整显示）。 */
export const memoryGB = (mb: number) => Math.round(mb / 1024)

export async function getRuntimeConcurrency(client: Caller, opts: { signal?: AbortSignal } = {}) {
  return client.call<RuntimeConcurrency>('platform.runtime.concurrency.get', {}, opts)
}

/** 设置同时执行数；null 恢复自动。 */
export async function setRuntimeConcurrency(
  client: Caller,
  value: number | null,
  opts: { idempotencyKey?: string } = {},
) {
  return client.call<RuntimeConcurrency>('platform.runtime.concurrency.set', { value }, opts)
}
