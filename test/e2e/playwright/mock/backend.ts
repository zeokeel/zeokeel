// 模拟后端：在浏览器上下文中拦截 /api/call/*、/api/capabilities、/auth/*、/files/*，
// 按第 10.11 节的 HTTP 约定应答（错误体、428 确认指引），并实现确认的状态机（第 10.6.3 节：
// pending → approved → executed / failed，重复决定返回 409 conflict，每个确认只执行一次）。
// 业务数据与能力由 mock/crm.ts 等场景注册。
import type { BrowserContext, Route } from '@playwright/test'

export type Role = 'admin' | 'manager' | 'sales'

export interface MockUser {
  id: string
  username: string
  password: string
  displayName: string
  role: Role
  /** 直属上级（user_closure 的简化）。 */
  managerId?: string
}

export type Args = Record<string, unknown>

export interface CallCtx {
  user: MockUser
  backend: MockBackend
  /** 通道：浏览器界面或模拟的 MCP 客户端。 */
  channel: 'ui' | 'mcp'
  clientName: string
}

export type Handler = (args: Args, ctx: CallCtx) => unknown

/** 处理函数抛出它表示返回错误响应（第 10.11 节统一错误结构）。 */
export class ApiFailure extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly extra: Record<string, unknown> = {},
  ) {
    super(message)
  }
  body(): Record<string, unknown> {
    return { code: this.code, message: this.message, retryable: false, ...this.extra }
  }
}

export const notFound = (what = '记录不存在') => new ApiFailure(404, 'not_found', what)
export const forbidden = (what = '无权执行该操作') => new ApiFailure(403, 'forbidden', what)
export const invalid = (message: string, fieldErrors: Array<{ field: string; reason: string; message: string }>) =>
  new ApiFailure(422, 'validation_failed', message, { fieldErrors })

export type ConfirmationStatus = 'pending' | 'approved' | 'executed' | 'rejected' | 'expired' | 'failed'

export interface Confirmation {
  id: string
  capability: string
  capabilityTitle: string
  appTitle?: string
  inputSchema?: Record<string, unknown>
  args: Args
  user: MockUser
  channel: 'ui' | 'mcp'
  clientName: string
  risk: 'low' | 'medium' | 'high' | 'critical'
  status: ConfirmationStatus
  expiresAt: string
  result?: unknown
  error?: Record<string, unknown>
  /** 实际执行次数（"确认重复提交只执行一次"的断言依据）。 */
  executions: number
  /** 需要先重新认证（Reauth 能力且会话认证时间已超出窗口，第 9.2.4 节）。 */
  reauthRequired?: boolean
}

export interface CapabilityDef {
  handler: Handler
  /** 浏览器通道的响应延迟（毫秒），模拟真实环境的异步时序。 */
  delayMs?: number
  title?: string
  risk?: 'low' | 'medium' | 'high' | 'critical'
  /** Confirm = human（第 10.6.2 节条件 1，任何通道）。 */
  confirm?: boolean
  /** Verb = delete 或 Risk ≥ high 时 MCP 通道需要确认（条件 3）。 */
  mcpConfirm?: boolean
  /** 当前用户是否可调用（/api/capabilities 与调用前的检查）。 */
  allowed?: (user: MockUser) => boolean
  /** 输入 Schema（确认详情随之返回，与真实后端从能力目录取 Input 一致：字段带 title，不含 x-zeokeel-*）。 */
  inputSchema?: Record<string, unknown>
}

export interface CallRecord {
  capability: string
  args: Args
  status: number
  user?: string
  channel: 'ui' | 'mcp'
}

let seq = 0
/** 生成形如 UUIDv7 的 ID（只要求格式合法、唯一）。 */
export function newId(): string {
  seq += 1
  const n = (Date.now() * 1000 + seq).toString(16).padStart(20, '0').slice(-20)
  return `0193${n.slice(0, 4)}-${n.slice(4, 8)}-7${n.slice(8, 11)}-8${n.slice(11, 14)}-${n.slice(14, 20)}000000`
}

export class MockBackend {
  readonly users = new Map<string, MockUser>()
  readonly caps = new Map<string, CapabilityDef>()
  readonly confirmations = new Map<string, Confirmation>()
  readonly calls: CallRecord[] = []
  /** 已上传的文件内容（PUT /files/<id>）。 */
  readonly uploads = new Map<string, { bytes: number; type: string }>()
  /** 浏览器会话（一个浏览器上下文一个会话）。 */
  session: MockUser | undefined
  /** GET /auth/session 的 reauth（可用的重新认证方式，ADR-089）；未设置时不返回该字段。 */
  reauthOptions?: { password: boolean; idps: Array<{ id: string; name: string; kind: string; url: string }> }

  addUser(u: MockUser): MockUser {
    this.users.set(u.username, u)
    return u
  }

  userById(id: string): MockUser | undefined {
    for (const u of this.users.values()) if (u.id === id) return u
    return undefined
  }

  /** 注册能力。 */
  on(capability: string, def: Handler | CapabilityDef): void {
    this.caps.set(capability, typeof def === 'function' ? { handler: def } : def)
  }

  /** 统计某个能力成功执行的次数。 */
  executed(capability: string): number {
    return this.calls.filter((c) => c.capability === capability && c.status === 200).length
  }

  callsOf(capability: string): CallRecord[] {
    return this.calls.filter((c) => c.capability === capability)
  }

  /** 安装到浏览器上下文：所有页面（含新标签页）共用。 */
  async install(context: BrowserContext): Promise<void> {
    await context.route(/\/api\/call\/[^/?#]+/, (route) => this.onCall(route))
    await context.route(/\/api\/capabilities(\?|$)/, (route) => this.onCapabilities(route))
    await context.route(/\/auth\/(login|logout|mfa|reauth|session)$/, (route) => this.onAuth(route))
    await context.route(/\/files\/[^/?#]+/, (route) => this.onFile(route))
  }

  // ---------- 浏览器通道 ----------

  private async onCall(route: Route): Promise<void> {
    const req = route.request()
    const capability = decodeURIComponent(new URL(req.url()).pathname.split('/').pop() ?? '')
    let args: Args = {}
    try {
      args = (req.postDataJSON() as Args | null) ?? {}
    } catch {
      return json(route, 400, { code: 'invalid_input', message: '请求体不是 JSON', retryable: false })
    }
    const user = this.session
    if (!user) {
      this.calls.push({ capability, args, status: 401, channel: 'ui' })
      return json(route, 401, { code: 'unauthenticated', message: '请先登录', retryable: false })
    }
    const { status, body } = this.invoke(capability, args, { user, backend: this, channel: 'ui', clientName: '浏览器' })
    const delay = this.caps.get(capability)?.delayMs
    if (delay) await new Promise((r) => setTimeout(r, delay))
    return json(route, status, body)
  }

  private async onCapabilities(route: Route): Promise<void> {
    const user = this.session
    if (!user) return json(route, 401, { code: 'unauthenticated', message: '请先登录', retryable: false })
    const app = new URL(route.request().url()).searchParams.get('app')
    const capabilities = [...this.caps.entries()]
      .filter(([id, d]) => (!app || id.startsWith(`${app}.`)) && (d.allowed?.(user) ?? true))
      .map(([id, d]) => ({ id, title: d.title ?? id }))
    return json(route, 200, { capabilities })
  }

  private async onAuth(route: Route): Promise<void> {
    const req = route.request()
    const action = new URL(req.url()).pathname.split('/').pop()
    const body = (req.postDataJSON() as Args | null) ?? {}
    switch (action) {
      case 'login': {
        const u = this.users.get(String(body.username ?? '').toLowerCase())
        if (!u || u.password !== body.password) {
          return json(route, 401, { code: 'unauthenticated', message: '用户名或密码错误', retryable: false })
        }
        this.session = u
        return json(route, 200, { status: 'ok' })
      }
      case 'logout':
        this.session = undefined
        return json(route, 200, {})
      case 'reauth':
        return json(route, 200, { status: 'ok' })
      case 'session':
        // 只在用例设置了重新认证方式时模拟，其余用例保持原样
        if (!this.reauthOptions) return route.fallback()
        if (!this.session) return json(route, 401, { code: 'unauthenticated', message: '请先登录', retryable: false })
        return json(route, 200, {
          userId: this.session.id,
          authTime: new Date().toISOString(),
          authMethods: ['password'],
          reauthRequired: false,
          totpEnabled: false,
          reauth: this.reauthOptions,
        })
      default:
        return json(route, 404, { code: 'not_found', message: '不支持', retryable: false })
    }
  }

  private async onFile(route: Route): Promise<void> {
    const req = route.request()
    const id = new URL(req.url()).pathname.split('/').pop() ?? ''
    const auth = req.headers().authorization ?? ''
    if (req.method() === 'PUT') {
      if (!auth.startsWith('Upload ')) return route.fulfill({ status: 401 })
      this.uploads.set(id, { bytes: req.postDataBuffer()?.length ?? 0, type: req.headers()['content-type'] ?? '' })
      return route.fulfill({ status: 204 })
    }
    // 下载必须带下载令牌（第 13.1.4 节）
    return route.fulfill({ status: 401 })
  }

  // ---------- 调用管道（简化） ----------

  /** 执行一次调用：需要确认时创建确认并返回 428（HTTP）。 */
  invoke(capability: string, args: Args, ctx: CallCtx): { status: number; body: unknown } {
    const def = this.caps.get(capability)
    const record = (status: number) =>
      this.calls.push({ capability, args, status, user: ctx.user.username, channel: ctx.channel })
    if (!def) {
      if (process.env.ZEOKEEL_E2E_MOCK_DEBUG) console.log(`[mock] 未模拟的能力 ${capability} ${JSON.stringify(args)}`)
      record(404)
      return { status: 404, body: { code: 'not_found', message: `能力不存在：${capability}`, retryable: false } }
    }
    if (def.allowed && !def.allowed(ctx.user)) {
      record(403)
      return { status: 403, body: forbidden().body() }
    }
    const needConfirm = def.confirm || (ctx.channel === 'mcp' && def.mcpConfirm)
    if (needConfirm) {
      const c = this.createConfirmation(capability, args, ctx, def)
      record(428)
      return { status: 428, body: this.guide(c) }
    }
    return this.run(capability, def, args, ctx, record)
  }

  private run(
    capability: string,
    def: CapabilityDef,
    args: Args,
    ctx: CallCtx,
    record: (status: number) => void,
  ): { status: number; body: unknown } {
    try {
      const out = def.handler(args, ctx)
      if (capability.endsWith('.ui.manifest')) annotateAccess(out)
      record(200)
      return { status: 200, body: out ?? {} }
    } catch (e) {
      if (e instanceof ApiFailure) {
        record(e.status)
        return { status: e.status, body: e.body() }
      }
      record(500)
      return { status: 500, body: { code: 'internal', message: String(e), retryable: false } }
    }
  }

  createConfirmation(capability: string, args: Args, ctx: CallCtx, def: CapabilityDef): Confirmation {
    const { idempotency_key: _drop, ...frozen } = args
    const c: Confirmation = {
      id: newId(),
      capability,
      capabilityTitle: def.title ?? capability,
      args: frozen,
      user: ctx.user,
      channel: ctx.channel,
      clientName: ctx.clientName,
      risk: def.risk ?? 'high',
      status: 'pending',
      expiresAt: new Date(Date.now() + 10 * 60_000).toISOString(),
      executions: 0,
    }
    const app = capability.split('.')[0]
    if (app !== 'platform') c.appTitle = '客户关系管理'
    if (def.inputSchema) c.inputSchema = def.inputSchema
    this.confirmations.set(c.id, c)
    return c
  }

  guide(c: Confirmation): Record<string, unknown> {
    return {
      code: 'confirmation_required',
      message: '该操作需要在确认页确认',
      retryable: false,
      confirmationId: c.id,
      confirmUrl: `/confirm/${c.id}`,
      expiresAt: c.expiresAt,
    }
  }

  /** 与真实后端 internal/platform/confirmations.go confirmationView 的输出结构一致（title / app / args）。 */
  view(c: Confirmation): Record<string, unknown> {
    return {
      id: c.id,
      status: c.status,
      capabilityId: c.capability,
      title: c.capabilityTitle,
      app: c.appTitle ?? '',
      clientId: c.clientName,
      clientName: c.clientName,
      risk: c.risk,
      requiresReauth: c.reauthRequired === true,
      reauthRequired: c.reauthRequired === true,
      args: c.args,
      ...(c.inputSchema ? { inputSchema: c.inputSchema } : {}),
      createdAt: c.expiresAt,
      expiresAt: c.expiresAt,
    }
  }

  /** decide 的输出：{id, status, result?, error?}（真实后端不返回详情字段）。 */
  outcome(c: Confirmation): Record<string, unknown> {
    return {
      id: c.id,
      status: c.status,
      ...(c.result !== undefined ? { result: c.result } : {}),
      ...(c.error ? { error: c.error } : {}),
    }
  }

  /** platform.confirmation.decide 的语义（第 10.6.3 节第 4 步）。 */
  decide(id: string, decision: 'approve' | 'reject', by: MockUser): Record<string, unknown> {
    const c = this.confirmations.get(id)
    if (!c) throw notFound('确认不存在')
    if (c.user.id !== by.id) throw forbidden('只有发起人可以确认')
    if (c.status !== 'pending' || Date.parse(c.expiresAt) <= Date.now()) {
      throw new ApiFailure(409, 'conflict', '该确认已处理或已过期')
    }
    if (decision === 'reject') {
      c.status = 'rejected'
      return this.outcome(c)
    }
    c.status = 'approved'
    const def = this.caps.get(c.capability)
    if (!def) throw notFound()
    c.executions += 1
    const ctx: CallCtx = { user: c.user, backend: this, channel: c.channel, clientName: c.clientName }
    const r = this.run(c.capability, def, c.args, ctx, (status) =>
      this.calls.push({ capability: c.capability, args: c.args, status, user: c.user.username, channel: c.channel }),
    )
    if (r.status === 200) {
      c.status = 'executed'
      c.result = r.body
    } else {
      c.status = 'failed'
      c.error = r.body as Record<string, unknown>
    }
    return this.outcome(c)
  }

  /** 注册平台的确认能力（只在界面通道可用，第 10.12 节）。 */
  installConfirmations(): void {
    this.on('platform.confirmation.view', (a, ctx) => {
      if (ctx.channel !== 'ui') throw forbidden()
      const c = this.confirmations.get(String(a.id))
      if (!c) throw notFound('确认不存在')
      if (c.user.id !== ctx.user.id) throw forbidden('只有发起人可以查看')
      return this.view(c)
    })
    this.on('platform.confirmation.decide', (a, ctx) => {
      if (ctx.channel !== 'ui') throw forbidden()
      return this.decide(String(a.id), a.decision === 'reject' ? 'reject' : 'approve', ctx.user)
    })
  }
}

function json(route: Route, status: number, body: unknown): Promise<void> {
  return route.fulfill({
    status,
    contentType: 'application/json; charset=utf-8',
    body: JSON.stringify(body),
  })
}

/**
 * 与真实后端一致：ui.manifest 的每个字段都带 x-zeokeel-access（第 12.3.1 节）。
 * 用例手写的 schema 未标注的字段按 write 补齐（渲染器对缺省按 read 处理，ADR-238）。
 */
function annotateAccess(out: unknown): void {
  const objects = (out as { objects?: Record<string, { schema?: { properties?: Record<string, unknown> } }> })?.objects
  for (const o of Object.values(objects ?? {})) {
    for (const p of Object.values(o?.schema?.properties ?? {})) {
      if (p && typeof p === 'object' && !('x-zeokeel-access' in p)) (p as Record<string, unknown>)['x-zeokeel-access'] = 'write'
    }
  }
}
