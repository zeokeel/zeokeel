// real 项目的 MCP 客户端侧：OAuth 授权码 + PKCE（S256）+ resource 绑定（第 9.3 节），JSON-RPC tools/call，
// 确认（URL 模式 elicitation 或降级文本，第 10.6.3 节）。浏览器部分（授权页、确认页）在页面上操作。
import { createHash, randomBytes } from 'node:crypto'
import type { APIRequestContext, Page } from '@playwright/test'
import { ConfirmPage, ConsentPage } from '../pages/index.ts'
import { expect, sql } from './real.ts'

export const CLIENT_ID = 'e2e-agent'
// 回调由 page.route 拦截，不需要真的有服务监听；端口不能是 Chromium 的"不安全端口"（如 9），
// 否则已授权时 /oauth/authorize 的 302 跳转被浏览器以 ERR_UNSAFE_PORT 拦截
export const REDIRECT_URI = 'http://127.0.0.1:47999/callback'

/** 登记 OAuth 客户端。CIMD（client_id 为 https 元数据地址）需要可访问的 https 主机，本地部署改用登记客户端。 */
export function registerClient(): void {
  const out = sql(
    `INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
     VALUES ('${CLIENT_ID}', 'registered', 'E2E Agent', ARRAY['${REDIRECT_URI}'], 'active', now())
     ON CONFLICT (id) DO NOTHING`,
  )
  if (out === undefined) throw new Error('外部部署需预先登记 OAuth 客户端 e2e-agent')
}

/** 浏览器会话中走授权码流程（需要同意时在授权页点"允许"），返回 access token。 */
export async function authorize(
  page: Page,
  request: APIRequestContext,
  resource: string,
  scope: string,
): Promise<string> {
  await page
    .context()
    .route(`${REDIRECT_URI}**`, (r) =>
      r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>callback</title>ok' }),
    )
  const verifier = randomBytes(32).toString('base64url')
  const challenge = createHash('sha256').update(verifier).digest('base64url')
  const state = randomBytes(8).toString('hex')
  const q = new URLSearchParams({
    response_type: 'code',
    client_id: CLIENT_ID,
    redirect_uri: REDIRECT_URI,
    scope,
    state,
    code_challenge: challenge,
    code_challenge_method: 'S256',
    resource,
  })
  // 已同意过（同一客户端、端点，scope 不扩大）时 /oauth/authorize 直接 302 到回调地址；
  // page.route 不拦截重定向后的请求，因此先用浏览器上下文的 cookie 取一次不跟随跳转的响应
  const first = await page.request.get(`/oauth/authorize?${q}`, { maxRedirects: 0 })
  const location = first.headers().location ?? ''
  let callback: string
  if (location.startsWith(REDIRECT_URI)) {
    callback = location
  } else {
    await page.goto(`/oauth/authorize?${q}`)
    if (page.url().includes('/consent/')) {
      const consent = new ConsentPage(page)
      for (const s of scope.split(' ')) await expect(consent.scope(s)).toBeVisible()
      await consent.approve()
    }
    await page.waitForURL(`${REDIRECT_URI}**`)
    callback = page.url()
  }
  const cb = new URL(callback)
  expect(cb.searchParams.get('state')).toBe(state)
  const code = cb.searchParams.get('code') ?? ''
  expect(code).not.toBe('')
  const r = await request.post('/oauth/token', {
    form: {
      grant_type: 'authorization_code',
      code,
      redirect_uri: REDIRECT_URI,
      client_id: CLIENT_ID,
      code_verifier: verifier,
      resource,
    },
  })
  expect(r.status(), await r.text()).toBe(200)
  return String(((await r.json()) as { access_token: string }).access_token)
}

export interface RpcReply {
  status: number
  wwwAuthenticate: string
  result?: Record<string, unknown>
  error?: unknown
}

let rpcId = 0

/** POST <resource>：一次无状态的 JSON-RPC 请求（2025-11-25 无状态请求，第 17.1 节一致性测试同款）。 */
export async function rpc(
  request: APIRequestContext,
  resource: string,
  token: string,
  method: string,
  params: Record<string, unknown>,
): Promise<RpcReply> {
  rpcId += 1
  const r = await request.post(resource, {
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'MCP-Protocol-Version': '2025-11-25',
    },
    data: { jsonrpc: '2.0', id: rpcId, method, params },
  })
  const text = await r.text()
  let msg: { result?: Record<string, unknown>; error?: unknown } = {}
  if ((r.headers()['content-type'] ?? '').includes('text/event-stream')) {
    const data = text
      .split('\n')
      .filter((l) => l.startsWith('data:'))
      .map((l) => l.slice(5).trim())
      .filter(Boolean)
      .at(-1)
    msg = data ? JSON.parse(data) : {}
  } else if (text) {
    try {
      msg = JSON.parse(text)
    } catch {}
  }
  return { status: r.status(), wwwAuthenticate: r.headers()['www-authenticate'] ?? '', ...msg }
}

export function toolText(r: RpcReply): string {
  const content = (r.result?.content as Array<{ type: string; text?: string }> | undefined) ?? []
  return content.map((c) => c.text ?? '').join('\n')
}

/**
 * 调用工具；需要确认时（URL 模式 elicitation 或降级文本中的 confirmUrl）在浏览器确认页确认，
 * 再用 confirmation_get 取得结果（第 10.6.3 节第 5 步）。返回工具的结构化结果。
 */
export async function callTool(
  page: Page,
  request: APIRequestContext,
  resource: string,
  token: string,
  name: string,
  args: Record<string, unknown>,
  opts: { via?: 'direct' | 'catalog'; clientName?: string } = {},
): Promise<{ structured: Record<string, unknown>; confirmed: boolean }> {
  // exposure: progressive 时 extended 层的工具（对象的 create / delete 等，默认 tier）不在 tools/list 中，
  // 只能经 catalog_invoke 调用（第 10.9.1 节）；直接 tools/call 返回 JSON-RPC -32602
  const call =
    opts.via === 'catalog'
      ? { name: 'catalog_invoke', arguments: { name, arguments: args } }
      : { name, arguments: args }
  const r = await rpc(request, resource, token, 'tools/call', call)
  expect(r.status, JSON.stringify(r)).toBe(200)
  expect(r.error, JSON.stringify(r.error)).toBeUndefined()
  const raw = JSON.stringify(r.result ?? {})
  const m = /\/confirm\/([A-Za-z0-9_-]+)/.exec(raw)
  if (!m) {
    expect(r.result?.isError, toolText(r)).not.toBe(true)
    return { structured: (r.result?.structuredContent ?? {}) as Record<string, unknown>, confirmed: false }
  }
  const id = m[1] ?? ''
  const confirm = new ConfirmPage(page)
  await confirm.goto(id)
  await expect(confirm.panel.root.getByText(opts.clientName ?? 'E2E Agent')).toBeVisible()
  await confirm.panel.approve()
  await confirm.panel.expectStatus('executed')
  const got = await rpc(request, resource, token, 'tools/call', { name: 'confirmation_get', arguments: { id } })
  const s = (got.result?.structuredContent ?? {}) as Record<string, unknown>
  expect(s.status, JSON.stringify(got)).toBe('executed')
  return { structured: (s.result ?? {}) as Record<string, unknown>, confirmed: true }
}
