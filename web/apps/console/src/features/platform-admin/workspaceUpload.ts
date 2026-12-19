// "运行环境" 页 "资源限额" 卡里的单个文件上传上限（agent.workspace.upload_max，第 21.11 节，ADR-477、ADR-481）：
// 经 platform.settings.get / update 读写；取值与后端 validateWorkspaceUploadSetting 一致（MB，1–10240 的整数，默认 1024）。
import type { ApiClient } from '@zeokeel/api-client'

type Caller = Pick<ApiClient, 'call'>

export const UPLOAD_MAX_KEY = 'agent.workspace.upload_max'
export const UPLOAD_MAX_DEFAULT_MB = 1024
export const UPLOAD_MAX_RANGE = { min: 1, max: 10240 } as const
export const UPLOAD_MAX_QUERY_KEY = ['platform.settings.get', 'agent-workspace-upload-max'] as const

export function uploadMaxValid(n: number): boolean {
  return Number.isInteger(n) && n >= UPLOAD_MAX_RANGE.min && n <= UPLOAD_MAX_RANGE.max
}

/** 从 settings.get 的结果得到当前值（未设置或非法取默认）。 */
export function uploadMaxFrom(settings: Record<string, unknown> | undefined): number {
  const raw = settings?.[UPLOAD_MAX_KEY]
  const n = typeof raw === 'number' ? raw : typeof raw === 'string' && raw.trim() !== '' ? Number(raw) : Number.NaN
  return uploadMaxValid(n) ? n : UPLOAD_MAX_DEFAULT_MB
}

export async function getWorkspaceUploadMax(client: Caller, opts: { signal?: AbortSignal } = {}) {
  return client.call<{ settings: Record<string, unknown> }>('platform.settings.get', { keys: [UPLOAD_MAX_KEY] }, opts)
}

export async function saveWorkspaceUploadMax(client: Caller, mb: number, opts: { idempotencyKey?: string } = {}) {
  return client.call('platform.settings.update', { values: { [UPLOAD_MAX_KEY]: mb } }, opts)
}
