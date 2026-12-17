// "运行环境" 页 "软件源"（第 20.9.1 节，ADR-418）：员工沙箱里 npm/npx/pnpm/yarn 与 pip/uv/uvx 使用的下载源。
// 设置键与默认值与后端 internal/platform/runtime_mirrors.go 一致；经 platform.settings.get / update 读写（修改走人工确认）。
import type { ApiClient } from '@zeokeel/api-client'

type Caller = Pick<ApiClient, 'call'>

export type MirrorField = 'npm' | 'pypi'
export type MirrorsForm = Record<MirrorField, string>

export const MIRROR_FIELDS: readonly MirrorField[] = ['npm', 'pypi']

export const MIRROR_KEYS: Record<MirrorField, string> = {
  npm: 'runtime.mirror.npm_registry',
  pypi: 'runtime.mirror.pypi_index',
}

/** 默认国内源：npm → npmmirror；PyPI → 阿里云。 */
export const MIRROR_DEFAULTS: Readonly<MirrorsForm> = {
  npm: 'https://registry.npmmirror.com',
  pypi: 'https://mirrors.aliyun.com/pypi/simple/',
}

export const RUNTIME_MIRRORS_QUERY_KEY = ['platform.settings.get', 'runtime-mirrors'] as const

/** 地址是否不合法（与后端 runtimeMirrorProblem 一致）：http/https、带主机名、不含空白与引号、≤512 字符。 */
export function mirrorProblem(raw: string): boolean {
  const s = raw.trim()
  if (s === '' || s.length > 512 || /[\s"'`\\]/.test(s)) return true
  let u: URL
  try {
    u = new URL(s)
  } catch {
    return true
  }
  return (u.protocol !== 'http:' && u.protocol !== 'https:') || u.hostname === ''
}

/** 由 settings.get 的结果得到当前使用的源（未设置或非法取默认）。 */
export function mirrorsFrom(settings: Record<string, unknown> | undefined): MirrorsForm {
  const out: MirrorsForm = { ...MIRROR_DEFAULTS }
  for (const f of MIRROR_FIELDS) {
    const v = settings?.[MIRROR_KEYS[f]]
    if (typeof v === 'string' && !mirrorProblem(v)) out[f] = v.trim()
  }
  return out
}

export function mirrorsErrors(form: MirrorsForm): MirrorField[] {
  return MIRROR_FIELDS.filter((f) => mirrorProblem(form[f]))
}

export function mirrorsSaveValues(form: MirrorsForm): Record<string, string> {
  const values: Record<string, string> = {}
  for (const f of MIRROR_FIELDS) values[MIRROR_KEYS[f]] = form[f].trim()
  return values
}

export async function getRuntimeMirrors(client: Caller, opts: { signal?: AbortSignal } = {}) {
  return client.call<{ settings: Record<string, unknown> }>(
    'platform.settings.get',
    { keys: MIRROR_FIELDS.map((f) => MIRROR_KEYS[f]) },
    opts,
  )
}

/** 批量保存（settings.update values，走人工确认）。 */
export async function saveRuntimeMirrors(client: Caller, form: MirrorsForm, opts: { idempotencyKey?: string } = {}) {
  return client.call('platform.settings.update', { values: mirrorsSaveValues(form) }, opts)
}
