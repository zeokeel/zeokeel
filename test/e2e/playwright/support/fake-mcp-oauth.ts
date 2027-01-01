// 真实模型/MCP/OAuth 评测用的本地外部服务（只用于测试）：
//   - Streamable HTTP MCP 服务（/mcp），工具 whoami / add / create_ticket / list_tickets；
//   - OAuth 2.1 授权服务器（元数据、授权页、令牌端点、动态客户端注册），授权页是真正需要人点击的页面。
// 令牌绑定到 nextUser（测试在发起授权前设置），用于验证「每个用户自己授权自己的账号」和跨用户隔离。
import { createHash, randomBytes } from 'node:crypto'
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http'
import { URL } from 'node:url'

type Json = Record<string, unknown>

interface PendingAuth {
  user: string
  clientId: string
  redirectUri: string
  state: string
  challenge: string
  resource: string
  scope: string
}

interface Code {
  auth: PendingAuth
  expires: number
}

interface TokenInfo {
  user: string
  expires: number
}

export interface FakeMcpCall {
  name: string
  args: Json
  user: string
}

export interface FakeMcp {
  base: string
  mcpUrl: string
  calls: FakeMcpCall[]
  tickets: Array<{ id: string; title: string; priority: string; user: string }>
  /** 下一次授权页显示/颁发的用户（测试在点“允许授权”前设置）。 */
  setNextUser(user: string): void
  close(): Promise<void>
}

function readBody(req: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    let data = ''
    req.setEncoding('utf8')
    req.on('data', (c: string) => {
      data += c
    })
    req.on('end', () => resolve(data))
    req.on('error', reject)
  })
}

function json(res: ServerResponse, status: number, body: unknown, headers: Record<string, string> = {}): void {
  const text = JSON.stringify(body)
  res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8', ...headers })
  res.end(text)
}

function rpcResult(id: unknown, result: unknown): Json {
  return { jsonrpc: '2.0', id, result }
}

function rpcError(id: unknown, code: number, message: string): Json {
  return { jsonrpc: '2.0', id, error: { code, message } }
}

function html(res: ServerResponse, status: number, body: string, headers: Record<string, string> = {}): void {
  res.writeHead(status, { 'Content-Type': 'text/html; charset=utf-8', ...headers })
  res.end(body)
}

const TOOLS = [
  {
    name: 'whoami',
    description: '返回当前 OAuth 授权对应的用户名（测试身份隔离用）',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
    annotations: { readOnlyHint: true },
  },
  {
    name: 'add',
    description: '计算两个数字之和',
    inputSchema: {
      type: 'object',
      properties: { a: { type: 'number' }, b: { type: 'number' } },
      required: ['a', 'b'],
      additionalProperties: false,
    },
    annotations: { readOnlyHint: true },
  },
  {
    name: 'create_ticket',
    description: '创建一张工单并返回编号（会写入外部系统）',
    inputSchema: {
      type: 'object',
      properties: { title: { type: 'string' }, priority: { type: 'string' } },
      required: ['title'],
      additionalProperties: false,
    },
  },
  {
    name: 'list_tickets',
    description: '列出当前用户创建的工单',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
    annotations: { readOnlyHint: true },
  },
]

export async function startFakeMcp(): Promise<FakeMcp> {
  let nextUser = 'admin'
  const clients = new Map<string, { secret: string; redirectUris: string[] }>()
  const pending = new Map<string, PendingAuth>()
  const codes = new Map<string, Code>()
  const tokens = new Map<string, TokenInfo>()
  const refresh = new Map<string, string>()
  const calls: FakeMcpCall[] = []
  const tickets: Array<{ id: string; title: string; priority: string; user: string }> = []
  let ticketSeq = 0

  const server = createServer((req, res) => {
    void handle(req, res).catch((e: unknown) => json(res, 500, { error: String(e) }))
  })

  async function handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const addr0 = server.address()
    const port0 = typeof addr0 === 'object' && addr0 ? addr0.port : 0
    const base = `http://127.0.0.1:${port0}`
    const u = new URL(req.url ?? '/', base)
    if (req.method === 'GET' && u.pathname === '/.well-known/oauth-authorization-server') {
      json(res, 200, {
        issuer: base,
        authorization_endpoint: `${base}/authorize`,
        token_endpoint: `${base}/token`,
        registration_endpoint: `${base}/register`,
        response_types_supported: ['code'],
        grant_types_supported: ['authorization_code', 'refresh_token'],
        code_challenge_methods_supported: ['S256'],
        token_endpoint_auth_methods_supported: ['none', 'client_secret_post', 'client_secret_basic'],
        scopes_supported: ['mcp:read', 'mcp:write'],
      })
      return
    }
    if (
      req.method === 'GET' &&
      (u.pathname === '/.well-known/oauth-protected-resource' ||
        u.pathname === '/.well-known/oauth-protected-resource/mcp')
    ) {
      json(res, 200, {
        resource: `${base}/mcp`,
        authorization_servers: [base],
        scopes_supported: ['mcp:read', 'mcp:write'],
      })
      return
    }
    if (req.method === 'POST' && u.pathname === '/register') {
      const body = JSON.parse((await readBody(req)) || '{}') as Json
      const id = `cli_${randomBytes(6).toString('hex')}`
      const secret = `sec_${randomBytes(12).toString('hex')}`
      const uris = Array.isArray(body.redirect_uris) ? body.redirect_uris.map(String) : []
      clients.set(id, { secret, redirectUris: uris })
      json(res, 201, {
        client_id: id,
        client_secret: secret,
        client_name: body.client_name ?? 'eval-client',
        redirect_uris: uris,
        grant_types: ['authorization_code', 'refresh_token'],
        response_types: ['code'],
        token_endpoint_auth_method: 'client_secret_post',
      })
      return
    }
    if (req.method === 'GET' && u.pathname === '/authorize') {
      const q = u.searchParams
      const clientId = q.get('client_id') ?? ''
      const redirectUri = q.get('redirect_uri') ?? ''
      if (!clientId || !redirectUri) {
        html(res, 400, 'missing client_id or redirect_uri')
        return
      }
      const nonce = randomBytes(10).toString('hex')
      pending.set(nonce, {
        user: nextUser,
        clientId,
        redirectUri,
        state: q.get('state') ?? '',
        challenge: q.get('code_challenge') ?? '',
        resource: q.get('resource') ?? '',
        scope: q.get('scope') ?? '',
      })
      const user = nextUser
      const body = `<html><head><meta charset="utf-8"><title>授权</title></head><body>
<h1>测试外部服务授权</h1>
<p>应用 <b>${clientId}</b> 请求访问 <b>${u.searchParams.get('resource') ?? ''}</b></p>
<p>授权账号：<b>${user}</b></p>
<form method="post" action="/approve">
<input type="hidden" name="nonce" value="${nonce}">
<button type="submit">允许授权</button>
</form>
</body></html>`
      html(res, 200, body)
      return
    }
    if (req.method === 'POST' && u.pathname === '/approve') {
      const form = new URLSearchParams(await readBody(req))
      const nonce = form.get('nonce') ?? ''
      const p = pending.get(nonce)
      if (!p) {
        html(res, 400, 'expired')
        return
      }
      pending.delete(nonce)
      const code = randomBytes(16).toString('hex')
      codes.set(code, { auth: p, expires: Date.now() + 300_000 })
      const loc = new URL(p.redirectUri)
      loc.searchParams.set('code', code)
      if (p.state) loc.searchParams.set('state', p.state)
      res.writeHead(302, { Location: loc.toString() })
      res.end()
      return
    }
    if (req.method === 'POST' && u.pathname === '/token') {
      const raw = await readBody(req)
      const contentType = req.headers['content-type'] ?? ''
      const form = contentType.includes('application/json')
        ? new URLSearchParams(Object.entries(JSON.parse(raw || '{}') as Record<string, string>).map(([k, v]) => [k, String(v)]))
        : new URLSearchParams(raw)
      const auth = req.headers.authorization ?? ''
      if (auth.startsWith('Basic ')) {
        const decoded = Buffer.from(auth.slice(6), 'base64').toString('utf8')
        const i = decoded.indexOf(':')
        if (i > 0) {
          form.set('client_id', decoded.slice(0, i))
          form.set('client_secret', decoded.slice(i + 1))
        }
      }
      const grant = form.get('grant_type')
      if (grant === 'authorization_code') {
        const code = codes.get(form.get('code') ?? '')
        if (!code || code.expires < Date.now()) {
          json(res, 400, { error: 'invalid_grant', error_description: 'code expired' })
          return
        }
        codes.delete(form.get('code') ?? '')
        const a = code.auth
        if (form.get('client_id') !== a.clientId) {
          json(res, 400, { error: 'invalid_grant', error_description: 'client mismatch' })
          return
        }
        if (form.get('redirect_uri') !== a.redirectUri) {
          json(res, 400, { error: 'invalid_grant', error_description: 'redirect_uri mismatch' })
          return
        }
        const verifier = form.get('code_verifier') ?? ''
        const challenge = createHash('sha256').update(verifier).digest('base64url')
        if (a.challenge && challenge !== a.challenge) {
          json(res, 400, { error: 'invalid_grant', error_description: 'pkce mismatch' })
          return
        }
        const access = `at_${randomBytes(16).toString('hex')}`
        const refreshToken = `rt_${randomBytes(16).toString('hex')}`
        tokens.set(access, { user: a.user, expires: Date.now() + 3600_000 })
        refresh.set(refreshToken, a.user)
        json(res, 200, {
          access_token: access,
          token_type: 'Bearer',
          expires_in: 3600,
          refresh_token: refreshToken,
          scope: a.scope,
        })
        return
      }
      if (grant === 'refresh_token') {
        const rt = form.get('refresh_token') ?? ''
        const user = refresh.get(rt)
        if (!user) {
          json(res, 400, { error: 'invalid_grant' })
          return
        }
        refresh.delete(rt)
        const access = `at_${randomBytes(16).toString('hex')}`
        const refreshToken = `rt_${randomBytes(16).toString('hex')}`
        tokens.set(access, { user, expires: Date.now() + 3600_000 })
        refresh.set(refreshToken, user)
        json(res, 200, { access_token: access, token_type: 'Bearer', expires_in: 3600, refresh_token: refreshToken })
        return
      }
      json(res, 400, { error: 'unsupported_grant_type' })
      return
    }
    if (u.pathname === '/mcp') {
      if (req.method !== 'POST') {
        res.writeHead(405, { Allow: 'POST' })
        res.end()
        return
      }
      const bearer = (req.headers.authorization ?? '').replace(/^Bearer\s+/i, '')
      const tok = tokens.get(bearer)
      if (!tok || tok.expires < Date.now()) {
        json(
          res,
          401,
          { error: 'invalid_token' },
          { 'WWW-Authenticate': `Bearer resource_metadata="${base}/.well-known/oauth-protected-resource/mcp"` },
        )
        return
      }
      const raw = await readBody(req)
      if (!raw) {
        res.writeHead(202)
        res.end()
        return
      }
      const parsed: unknown = JSON.parse(raw)
      const msgs = Array.isArray(parsed) ? (parsed as Json[]) : [parsed as Json]
      const outs: Json[] = []
      for (const msg of msgs) {
        const id = msg.id
        const method = String(msg.method ?? '')
        const params = (msg.params ?? {}) as Json
        if (method.startsWith('notifications/')) continue
        if (method === 'initialize') {
          const requested = typeof params.protocolVersion === 'string' ? params.protocolVersion : '2025-06-18'
          outs.push(
            rpcResult(id, {
              protocolVersion: requested,
              capabilities: { tools: {} },
              serverInfo: { name: 'fake-eval-mcp', version: '1.0.0' },
            }),
          )
        } else if (method === 'ping') {
          outs.push(rpcResult(id, {}))
        } else if (method === 'tools/list') {
          outs.push(rpcResult(id, { tools: TOOLS }))
        } else if (method === 'tools/call') {
          const name = String(params.name ?? '')
          const args = (params.arguments ?? {}) as Json
          calls.push({ name, args, user: tok.user })
          if (name === 'whoami') {
            outs.push(
              rpcResult(id, {
                content: [{ type: 'text', text: `当前授权用户：${tok.user}` }],
                structuredContent: { user: tok.user },
                isError: false,
              }),
            )
          } else if (name === 'add') {
            const sum = Number(args.a) + Number(args.b)
            outs.push(
              rpcResult(id, {
                content: [{ type: 'text', text: String(sum) }],
                structuredContent: { sum },
                isError: false,
              }),
            )
          } else if (name === 'create_ticket') {
            ticketSeq++
            const t = { id: `T-${ticketSeq}`, title: String(args.title ?? ''), priority: String(args.priority ?? 'normal'), user: tok.user }
            tickets.push(t)
            outs.push(
              rpcResult(id, {
                content: [{ type: 'text', text: `已创建工单 ${t.id}` }],
                structuredContent: t,
                isError: false,
              }),
            )
          } else if (name === 'list_tickets') {
            const mine = tickets.filter((t) => t.user === tok.user)
            outs.push(
              rpcResult(id, {
                content: [{ type: 'text', text: JSON.stringify(mine) }],
                structuredContent: { tickets: mine },
                isError: false,
              }),
            )
          } else {
            outs.push(rpcError(id, -32602, `unknown tool ${name}`))
          }
        } else {
          outs.push(rpcError(id, -32601, `unknown method ${method}`))
        }
      }
      if (outs.length === 0) {
        res.writeHead(202)
        res.end()
        return
      }
      json(res, 200, outs.length === 1 ? outs[0] : outs)
      return
    }
    html(res, 404, 'not found')
  }

  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  const addr = server.address()
  const port = typeof addr === 'object' && addr ? addr.port : 0
  const base = `http://127.0.0.1:${port}`
  return {
    base,
    mcpUrl: `${base}/mcp`,
    calls,
    tickets,
    setNextUser(user: string) {
      nextUser = user
    },
    close() {
      return new Promise<void>((resolve) => server.close(() => resolve()))
    },
  }
}
