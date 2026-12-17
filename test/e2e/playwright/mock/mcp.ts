// 模拟 MCP 客户端与授权服务器的非浏览器部分（第 9.3 节、第 10.6.3 节、第 10.9.4 节）。
// 浏览器部分（授权页 /consent/:id、确认页 /confirm/:id）由真实前端渲染，用例在页面上操作；
// 这里只模拟客户端侧：授权码 + PKCE 换 token、tools/call、URL 模式 elicitation、MRTR 重试与 confirmation_get。
import { createHash, randomBytes } from 'node:crypto'
import { ApiFailure, type Args, forbidden, type MockBackend, type MockUser, newId, notFound } from './backend.ts'

export const CIMD_CLIENT_ID = 'https://agent.example.com/.well-known/oauth-client.json'
export const REDIRECT_URI = 'http://127.0.0.1:9/callback'

interface Consent {
  id: string
  scopes: string[]
  resource: string
  state: string
  codeChallenge: string
  user?: MockUser
  code?: string
}

export interface ToolResult {
  /** MCP 中间件的 HTTP 状态（403 insufficient_scope 时不是 JSON-RPC 结果）。 */
  httpStatus: number
  wwwAuthenticate?: string
  resultType?: 'complete' | 'input_required'
  elicitation?: { mode: 'url'; url: string; message: string }
  requestState?: string
  isError?: boolean
  structuredContent?: unknown
  text?: string
}

const toolCapability = (tool: string) => `crm.${tool.replace(/_/, '.')}`
const isWrite = (cap: string) => !/\.(query|get|aggregate)$/.test(cap) && cap !== 'platform.confirmation.get'

/** 授权服务器与 MCP 端点 /mcp/apps/crm 的简化模拟。 */
export class MockMcp {
  readonly consents = new Map<string, Consent>()
  private readonly tokens = new Map<string, { user: MockUser; scopes: string[] }>()

  constructor(
    readonly backend: MockBackend,
    readonly baseURL: string,
  ) {
    backend.on('platform.consent.get', (a, ctx) => {
      const c = this.consents.get(String(a.id))
      if (!c) throw notFound('授权请求不存在')
      if (ctx.channel !== 'ui') throw forbidden()
      return {
        id: c.id,
        clientId: CIMD_CLIENT_ID,
        clientName: 'Example Agent',
        clientDomain: 'agent.example.com',
        redirectHost: '127.0.0.1',
        localhostWarning: true,
        resource: c.resource,
        app: 'crm',
        scopes: c.scopes,
      }
    })
    backend.on('platform.consent.decide', (a, ctx) => {
      const c = this.consents.get(String(a.id))
      if (!c) throw notFound('授权请求不存在')
      // 输入 {id, decision: approve|reject}，输出 {id, decision, redirectUrl}（后端 internal/platform/consent.go）
      if (a.decision !== 'approve' && a.decision !== 'reject') {
        throw new ApiFailure(400, 'invalid_input', '参数校验失败', {
          fieldErrors: [{ field: 'decision', reason: 'FieldValueRequired', message: '必填' }],
        })
      }
      if (a.decision === 'reject') {
        return { id: c.id, decision: 'reject', redirectUrl: `${REDIRECT_URI}?error=access_denied&state=${c.state}` }
      }
      c.user = ctx.user
      c.code = `code-${newId()}`
      return {
        id: c.id,
        decision: 'approve',
        redirectUrl: `${REDIRECT_URI}?code=${encodeURIComponent(c.code)}&state=${c.state}`,
      }
    })
  }

  /** 客户端发起授权（GET /oauth/authorize）：返回浏览器要打开的授权页路径与 PKCE verifier。 */
  authorize(scopes: string[]): { consentPath: string; verifier: string; state: string } {
    const verifier = randomBytes(32).toString('base64url')
    const c: Consent = {
      id: newId(),
      scopes,
      resource: `${this.baseURL}/mcp/apps/crm`,
      state: randomBytes(8).toString('hex'),
      codeChallenge: createHash('sha256').update(verifier).digest('base64url'),
    }
    this.consents.set(c.id, c)
    return { consentPath: `/consent/${c.id}`, verifier, state: c.state }
  }

  /** POST /oauth/token（authorization_code + code_verifier）。 */
  token(code: string, verifier: string): string {
    const c = [...this.consents.values()].find((x) => x.code === code)
    if (!c?.user) throw new Error('invalid_grant')
    if (createHash('sha256').update(verifier).digest('base64url') !== c.codeChallenge) throw new Error('invalid_grant')
    c.code = undefined // 授权码只能用一次
    const token = `at-${newId()}`
    this.tokens.set(token, { user: c.user, scopes: c.scopes })
    return token
  }

  /** tools/call。clientElicitationUrl：客户端在 _meta.clientCapabilities 中声明了 elicitation.url。 */
  callTool(
    token: string,
    tool: string,
    args: Args,
    opts: { clientElicitationUrl?: boolean; requestState?: string } = {},
  ): ToolResult {
    const t = this.tokens.get(token)
    if (!t) return { httpStatus: 401, wwwAuthenticate: 'Bearer error="invalid_token"' }
    const ctx = { user: t.user, backend: this.backend, channel: 'mcp' as const, clientName: 'Example Agent' }

    if (tool === 'confirmation_get') {
      const c = this.backend.confirmations.get(String(args.id))
      if (!c || c.user.id !== t.user.id || c.channel !== 'mcp') {
        return { httpStatus: 200, isError: true, text: '{"code":"not_found"}' }
      }
      return { httpStatus: 200, structuredContent: { status: c.status, result: c.result ?? null } }
    }

    const cap = toolCapability(tool)
    // 第 10.9.4 节：工具列表不按 scope 裁剪，只读 token 调用写工具返回 403 insufficient_scope
    if (isWrite(cap) && !t.scopes.includes('app:crm:write')) {
      return {
        httpStatus: 403,
        wwwAuthenticate: `Bearer error="insufficient_scope", scope="app:crm:read app:crm:write", resource_metadata="${this.baseURL}/.well-known/oauth-protected-resource/mcp/apps/crm"`,
      }
    }

    // MRTR 重试：带 requestState 时按确认的状态返回，不再次返回 elicitation（第 10.6.3 节第 5 步）
    if (opts.requestState) {
      const c = this.backend.confirmations.get(opts.requestState)
      if (c && c.user.id === t.user.id && c.capability === cap) {
        if (c.status === 'executed') return { httpStatus: 200, resultType: 'complete', structuredContent: c.result }
        if (c.status === 'pending' || c.status === 'approved') {
          return {
            httpStatus: 200,
            isError: true,
            text: JSON.stringify({ code: 'confirmation_pending', confirmationId: c.id }),
          }
        }
        return { httpStatus: 200, isError: true, text: JSON.stringify({ code: `confirmation_${c.status}` }) }
      }
    }

    const r = this.backend.invoke(cap, args, ctx)
    if (r.status === 428) {
      const g = r.body as { confirmationId: string; confirmUrl: string; expiresAt: string }
      const url = `${this.baseURL}${g.confirmUrl}`
      if (opts.clientElicitationUrl) {
        return {
          httpStatus: 200,
          resultType: 'input_required',
          elicitation: { mode: 'url', url, message: '请在浏览器中确认' },
          requestState: g.confirmationId,
        }
      }
      // 降级：不支持 URL 模式时返回 isError 文本，内含确认链接
      return {
        httpStatus: 200,
        isError: true,
        text: JSON.stringify({ code: 'confirmation_required', ...g, confirmUrl: url }),
      }
    }
    if (r.status !== 200) return { httpStatus: 200, isError: true, text: JSON.stringify(r.body) }
    return { httpStatus: 200, resultType: 'complete', structuredContent: r.body }
  }
}
