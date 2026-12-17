import type {
  FederationAuth,
  FederationConnection,
  FederationRegisterInput,
  FederationToolDef,
} from '@zeokeel/api-client'
import { brandIds } from '@zeokeel/brand'

export interface SideRow {
  left?: string
  right?: string
  kind: 'same' | 'changed' | 'removed' | 'added'
}

/** 按行 LCS 对齐两段文本，供并排 diff（旧 | 新）。相邻的删除与新增配对为 changed。 */
export function sideBySide(a: string, b: string): SideRow[] {
  const x = a === '' ? [] : a.split('\n')
  const y = b === '' ? [] : b.split('\n')
  const n = x.length
  const m = y.length
  const L: number[][] = Array.from({ length: n + 1 }, () => new Array<number>(m + 1).fill(0))
  for (let i = n - 1; i >= 0; i--)
    for (let j = m - 1; j >= 0; j--)
      (L[i] as number[])[j] =
        x[i] === y[j]
          ? ((L[i + 1] as number[])[j + 1] as number) + 1
          : Math.max((L[i + 1] as number[])[j] as number, (L[i] as number[])[j + 1] as number)
  const ops: SideRow[] = []
  let i = 0
  let j = 0
  while (i < n || j < m) {
    if (i < n && j < m && x[i] === y[j]) {
      ops.push({ left: x[i] as string, right: y[j] as string, kind: 'same' })
      i++
      j++
    } else if (j < m && (i >= n || ((L[i] as number[])[j + 1] as number) >= ((L[i + 1] as number[])[j] as number))) {
      ops.push({ right: y[j] as string, kind: 'added' })
      j++
    } else {
      ops.push({ left: x[i] as string, kind: 'removed' })
      i++
    }
  }
  // 删除后紧跟新增（或新增后紧跟删除）合并为一行 changed
  const out: SideRow[] = []
  for (const r of ops) {
    const prev = out.at(-1)
    if (prev && ((prev.kind === 'removed' && r.kind === 'added') || (prev.kind === 'added' && r.kind === 'removed'))) {
      out[out.length - 1] = {
        left: (prev.left ?? r.left) as string,
        right: (prev.right ?? r.right) as string,
        kind: 'changed',
      }
    } else out.push(r)
  }
  return out
}

export type DefKey = 'title' | 'description' | 'inputSchema' | 'annotations' | 'http'

const text = (v: unknown): string =>
  v === undefined || v === null ? '' : typeof v === 'string' ? v : JSON.stringify(v, null, 2)

/** 已批准定义与当前定义逐项比较（第 10.14.2 节：描述、Schema、注解、HTTP 绑定任一变化都需要重新批准）。 */
export function defDiffRows(
  approved: FederationToolDef | null | undefined,
  current: FederationToolDef,
): Array<{ key: DefKey; old: string; new: string; changed: boolean }> {
  const keys: DefKey[] = ['title', 'description', 'inputSchema', 'annotations', 'http']
  return keys.map((key) => {
    const o = text(approved?.[key])
    const n = text(current[key])
    return { key, old: o, new: n, changed: o !== n }
  })
}

export type ToolState = 'pending' | 'enabled' | 'disabled' | 'changed' | 'unsupported' | 'removed'

export function toolState(t: {
  status: string
  changed?: boolean | undefined
  removed?: boolean | undefined
  unsupportedReason?: string
}): ToolState {
  if (t.unsupportedReason) return 'unsupported'
  if (t.removed) return 'removed'
  if (t.changed) return 'changed'
  return (['pending', 'enabled', 'disabled'].includes(t.status) ? t.status : 'pending') as ToolState
}

/** 回调页查询参数：成功为 {state, code}；外部授权服务器返回 error 或参数缺失时为错误。 */
export function callbackParams(
  search: string,
): { ok: true; state: string; code: string } | { ok: false; error: string } {
  const p = new URLSearchParams(search)
  const error = p.get('error')
  if (error) return { ok: false, error }
  const state = p.get('state')
  const code = p.get('code')
  if (!state || !code) return { ok: false, error: 'invalid_request' }
  return { ok: true, state, code }
}

export const RETURN_KEY = brandIds.storageKey('federation.return')
/** 正在授权的外部服务 ID：回调失败时 "重新授权" 与成功后的提示用。 */
export const CONNECT_ID_KEY = brandIds.storageKey('federation.connecting')
const DEFAULT_RETURN = '/me/connections'

export type ConnectionState = 'none' | 'shared' | 'connected' | 'expired' | 'disconnected'

/** 本人对一个外部服务的授权状态（第 10.14.4 节）。 */
export function connectionState(s: FederationConnection): ConnectionState {
  if (s.authType === 'none') return 'none'
  if (s.authType === 'apikey' && s.per === 'server') return 'shared'
  if (s.connected) return s.expired ? 'expired' : 'connected'
  return 'disconnected'
}

/** 授权完成后回到的地址：来源页（只允许站内）去掉 connect / connected 参数，再带上 connected=<服务>。 */
export function returnAfterConnect(back: string | null | undefined, serverId: string | null | undefined): string {
  const url = new URL(safeReturn(back), 'http://x')
  url.searchParams.delete('connect')
  url.searchParams.delete('connected')
  if (serverId) url.searchParams.set('connected', serverId)
  return url.pathname + url.search
}

/** 回到来源页：只允许站内相对路径（防开放重定向）。 */
export function safeReturn(p: string | null | undefined): string {
  if (!p?.startsWith('/') || p.startsWith('//') || p.startsWith('/\\')) return DEFAULT_RETURN
  return p
}

export interface ServerForm {
  prefix: string
  kind: 'mcp' | 'openapi'
  title: string
  url: string
  baseUrl?: string
  authType: 'none' | 'oauth2' | 'apikey'
  authorizationEndpoint?: string
  tokenEndpoint?: string
  clientId?: string
  scopes?: string
  clientSecret?: string
  keyIn?: 'header' | 'query' | 'cookie'
  keyName?: string
  scheme?: string
  per?: 'server' | 'user'
  apiKey?: string
}

/** 表单 → register / update 的参数（auth 按类型组装；clientSecret、apiKey 只写，留空表示不修改）。 */
export function serverArgs(v: ServerForm): Omit<FederationRegisterInput, 'prefix' | 'kind'> {
  let auth: FederationAuth = { type: 'none' }
  if (v.authType === 'oauth2') {
    const scopes = v.scopes?.split(/\s+/).filter(Boolean)
    auth = {
      type: 'oauth2',
      authorizationEndpoint: v.authorizationEndpoint?.trim() ?? '',
      tokenEndpoint: v.tokenEndpoint?.trim() ?? '',
      clientId: v.clientId?.trim() ?? '',
      ...(scopes?.length ? { scopes } : {}),
    }
  } else if (v.authType === 'apikey') {
    auth = {
      type: 'apikey',
      in: v.keyIn ?? 'header',
      name: v.keyName?.trim() ?? '',
      ...(v.scheme?.trim() ? { scheme: v.scheme.trim() } : {}),
      per: v.per ?? 'user',
    }
  }
  return {
    title: v.title.trim(),
    url: v.url.trim(),
    ...(v.baseUrl?.trim() ? { baseUrl: v.baseUrl.trim() } : {}),
    auth,
    ...(v.authType === 'oauth2' && v.clientSecret ? { clientSecret: v.clientSecret } : {}),
    ...(v.authType === 'apikey' && v.per === 'server' && v.apiKey ? { apiKey: v.apiKey } : {}),
  }
}
