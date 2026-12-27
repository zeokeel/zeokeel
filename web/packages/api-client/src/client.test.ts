import { describe, expect, it, vi } from 'vitest'
import {
  ApiError,
  type ConfirmationHandler,
  ConfirmationNotExecutedError,
  ConfirmationRequiredError,
  createApiClient,
  type Transport,
} from './index.ts'

interface Recorded {
  url: string
  init: RequestInit
}

function jsonResponse(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8', ...headers },
  })
}

function mockTransport(...responses: Response[]): { transport: Transport; calls: Recorded[] } {
  const calls: Recorded[] = []
  const queue = [...responses]
  const transport: Transport = async (url, init) => {
    calls.push({ url, init })
    const r = queue.shift()
    if (!r) throw new Error('意外的请求')
    return r
  }
  return { transport, calls }
}

describe('call', () => {
  it('POST /api/call/{capability}，带 JSON body 与同源凭据', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, { items: [], hasMore: false }))
    const client = createApiClient({ transport })
    const out = await client.call<{ items: unknown[] }>('crm.opportunity.query', { limit: 10 })
    expect(out).toEqual({ items: [], hasMore: false })
    expect(calls).toHaveLength(1)
    const c = calls[0]
    expect(c?.url).toBe('/api/call/crm.opportunity.query')
    expect(c?.init.method).toBe('POST')
    expect(c?.init.credentials).toBe('same-origin')
    expect(c?.init.cache).toBe('no-store')
    const h = new Headers(c?.init.headers)
    expect(h.get('Content-Type')).toBe('application/json')
    expect(h.get('Accept')).toBe('application/json')
    expect(JSON.parse(String(c?.init.body))).toEqual({ limit: 10 })
  })

  it('省略参数时发送空对象', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, { id: 'u1' }))
    await createApiClient({ transport }).call('platform.user.me')
    expect(String(calls[0]?.init.body)).toBe('{}')
  })

  it('baseUrl 去掉末尾斜杠后拼接', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, {}))
    await createApiClient({ transport, baseUrl: 'https://paas.example.com/' }).call('platform.user.me')
    expect(calls[0]?.url).toBe('https://paas.example.com/api/call/platform.user.me')
  })

  it('idempotencyKey 作为 idempotency_key 参数发送', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, {}))
    await createApiClient({ transport }).call('crm.opportunity.create', { name: 'x' }, { idempotencyKey: 'k1' })
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual({ name: 'x', idempotency_key: 'k1' })
  })

  it('传递 AbortSignal', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, {}))
    const ac = new AbortController()
    await createApiClient({ transport }).call('platform.user.me', {}, { signal: ac.signal })
    expect(calls[0]?.init.signal).toBe(ac.signal)
  })

  it.each(['Crm.x.query', 'crm', '../auth/login', 'crm.x/../../y', 'crm..x', 'crm.x.query?a=1', ''])(
    '拒绝非法能力 ID %s，不发请求',
    async (id) => {
      const { transport, calls } = mockTransport()
      await expect(createApiClient({ transport }).call(id)).rejects.toThrow(TypeError)
      expect(calls).toHaveLength(0)
    },
  )
})

describe('错误结构（第 10.5.1 节）', () => {
  it('422 解析为 ApiError，带 fieldErrors', async () => {
    const body = {
      code: 'validation_failed',
      message: '折扣超过 30% 必须填写理由',
      fieldErrors: [{ field: 'reason', reason: 'FieldValueRequired', message: '必填' }],
      hint: '请补充 reason 字段后重试',
      retryable: false,
    }
    const { transport } = mockTransport(jsonResponse(422, body))
    const err = await createApiClient({ transport })
      .call('crm.opportunity.update', {})
      .catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    const e = err as ApiError
    expect(e.status).toBe(422)
    expect(e.code).toBe('validation_failed')
    expect(e.message).toBe('折扣超过 30% 必须填写理由')
    expect(e.fieldErrors).toEqual(body.fieldErrors)
    expect(e.hint).toBe('请补充 reason 字段后重试')
    expect(e.retryable).toBe(false)
  })

  it('429 带 retryAfterMs', async () => {
    const { transport } = mockTransport(
      jsonResponse(429, { code: 'rate_limited', message: '请求过多', retryable: true, retryAfterMs: 1500 }),
    )
    const e = (await createApiClient({ transport })
      .call('platform.user.me')
      .catch((x: unknown) => x)) as ApiError
    expect(e.code).toBe('rate_limited')
    expect(e.retryAfterMs).toBe(1500)
    expect(e.retryable).toBe(true)
  })

  it('500 带 traceId', async () => {
    const { transport } = mockTransport(
      jsonResponse(500, { code: 'internal', message: '内部错误', retryable: false, traceId: 't-1' }),
    )
    const e = (await createApiClient({ transport })
      .call('platform.user.me')
      .catch((x: unknown) => x)) as ApiError
    expect(e.traceId).toBe('t-1')
  })

  it('非 JSON 错误体按状态码映射', async () => {
    const { transport } = mockTransport(new Response('<html>bad gateway</html>', { status: 502 }))
    const e = (await createApiClient({ transport })
      .call('platform.user.me')
      .catch((x: unknown) => x)) as ApiError
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(502)
    expect(e.code).toBe('unavailable')
  })

  it('JSON 但不符合错误结构时不信任其中的字段', async () => {
    const { transport } = mockTransport(jsonResponse(403, { code: 42, message: { x: 1 } }))
    const e = (await createApiClient({ transport })
      .call('platform.user.me')
      .catch((x: unknown) => x)) as ApiError
    expect(e.code).toBe('forbidden')
    expect(typeof e.message).toBe('string')
  })

  it('网络错误转换为 unavailable 且可重试', async () => {
    const transport: Transport = async () => {
      throw new TypeError('Failed to fetch')
    }
    const e = (await createApiClient({ transport })
      .call('platform.user.me')
      .catch((x: unknown) => x)) as ApiError
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(0)
    expect(e.code).toBe('unavailable')
    expect(e.retryable).toBe(true)
  })

  it('取消请求时原样抛出 AbortError', async () => {
    const transport: Transport = async () => {
      throw new DOMException('aborted', 'AbortError')
    }
    const e = await createApiClient({ transport })
      .call('platform.user.me')
      .catch((x: unknown) => x)
    expect(e).toBeInstanceOf(DOMException)
    expect((e as DOMException).name).toBe('AbortError')
  })

  it('成功响应体不是 JSON 时报 internal', async () => {
    const { transport } = mockTransport(new Response('oops', { status: 200 }))
    const e = (await createApiClient({ transport })
      .call('platform.user.me')
      .catch((x: unknown) => x)) as ApiError
    expect(e).toBeInstanceOf(ApiError)
    expect(e.code).toBe('internal')
  })
})

describe('确认指引（428，第 10.6.3 节）', () => {
  const guide = {
    code: 'confirmation_required',
    message: '需要确认',
    retryable: false,
    confirmUrl: 'https://paas.example.com/confirm/c1',
    confirmationId: 'c1',
    expiresAt: '2026-12-10T10:10:00Z',
  }

  it('未配置处理器时抛出 ConfirmationRequiredError', async () => {
    const { transport } = mockTransport(jsonResponse(428, guide))
    const e = (await createApiClient({ transport })
      .call('crm.opportunity.delete', { id: 'r1' })
      .catch((x: unknown) => x)) as ConfirmationRequiredError
    expect(e).toBeInstanceOf(ConfirmationRequiredError)
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(428)
    expect(e.confirmation).toEqual({
      confirmationId: 'c1',
      confirmUrl: 'https://paas.example.com/confirm/c1',
      expiresAt: '2026-12-10T10:10:00Z',
    })
  })

  it('confirmation_pending 同样带确认指引', async () => {
    const { transport } = mockTransport(jsonResponse(428, { ...guide, code: 'confirmation_pending' }))
    const e = (await createApiClient({ transport })
      .call('crm.opportunity.delete', {})
      .catch((x: unknown) => x)) as ConfirmationRequiredError
    expect(e).toBeInstanceOf(ConfirmationRequiredError)
    expect(e.code).toBe('confirmation_pending')
  })

  it('处理器确认执行后返回执行结果', async () => {
    const { transport } = mockTransport(jsonResponse(428, guide))
    const confirm = vi.fn<ConfirmationHandler>(async () => ({ status: 'executed', result: { deleted: 1 } }))
    const out = await createApiClient({ transport, confirm }).call('crm.opportunity.delete', { id: 'r1' })
    expect(out).toEqual({ deleted: 1 })
    expect(confirm).toHaveBeenCalledWith(
      { confirmationId: 'c1', confirmUrl: 'https://paas.example.com/confirm/c1', expiresAt: '2026-12-10T10:10:00Z' },
      'crm.opportunity.delete',
    )
  })

  it('处理器返回拒绝时抛出 ConfirmationNotExecutedError', async () => {
    const { transport } = mockTransport(jsonResponse(428, guide))
    const confirm: ConfirmationHandler = async () => ({ status: 'rejected' })
    const e = (await createApiClient({ transport, confirm })
      .call('crm.opportunity.delete', {})
      .catch((x: unknown) => x)) as ConfirmationNotExecutedError
    expect(e).toBeInstanceOf(ConfirmationNotExecutedError)
    expect(e.outcome.status).toBe('rejected')
    expect(e.confirmation.confirmationId).toBe('c1')
  })

  it('执行失败时带后端错误', async () => {
    const { transport } = mockTransport(jsonResponse(428, guide))
    const confirm: ConfirmationHandler = async () => ({
      status: 'failed',
      error: { code: 'validation_failed', message: '参数在新快照下无效', retryable: false },
    })
    const e = (await createApiClient({ transport, confirm })
      .call('crm.opportunity.delete', {})
      .catch((x: unknown) => x)) as ConfirmationNotExecutedError
    expect(e.outcome.status).toBe('failed')
    expect(e.message).toBe('参数在新快照下无效')
  })

  it('confirm: false 时跳过处理器', async () => {
    const { transport } = mockTransport(jsonResponse(428, guide))
    const confirm = vi.fn<ConfirmationHandler>()
    const e = await createApiClient({ transport, confirm })
      .call('crm.opportunity.delete', {}, { confirm: false })
      .catch((x: unknown) => x)
    expect(e).toBeInstanceOf(ConfirmationRequiredError)
    expect(confirm).not.toHaveBeenCalled()
  })

  it('428 但缺少 confirmationId 时作为普通错误', async () => {
    const { transport } = mockTransport(
      jsonResponse(428, { code: 'confirmation_required', message: 'x', retryable: false }),
    )
    const e = await createApiClient({ transport })
      .call('crm.opportunity.delete', {})
      .catch((x: unknown) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e).not.toBeInstanceOf(ConfirmationRequiredError)
  })
})

describe('capabilities', () => {
  const cap = {
    id: 'crm.opportunity.query',
    app: 'crm',
    kind: 'query',
    title: '查询商机',
    description: '',
    inputSchema: { type: 'object' },
    examples: [],
    annotations: { readOnly: true, destructive: false, idempotent: true, openWorld: false },
    risk: 'low',
    confirm: 'none',
    reauth: false,
    idempotent: false,
    tier: 'core',
  }

  it('GET /api/capabilities 返回能力列表', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, { capabilities: [cap] }))
    const caps = await createApiClient({ transport }).capabilities()
    expect(caps).toEqual([cap])
    expect(calls[0]?.url).toBe('/api/capabilities')
    expect(calls[0]?.init.method).toBe('GET')
    expect(calls[0]?.init.credentials).toBe('same-origin')
    expect(calls[0]?.init.body).toBeUndefined()
  })

  it('?app= 过滤并编码', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, { capabilities: [] }))
    await createApiClient({ transport }).capabilities('crm')
    expect(calls[0]?.url).toBe('/api/capabilities?app=crm')
  })

  it('401 抛出 ApiError', async () => {
    const { transport } = mockTransport(
      jsonResponse(401, { code: 'unauthenticated', message: '未登录或会话已过期', retryable: false }),
    )
    const e = (await createApiClient({ transport })
      .capabilities()
      .catch((x: unknown) => x)) as ApiError
    expect(e.code).toBe('unauthenticated')
  })
})

describe('浏览器登录（/auth/*，第 9.2 节）', () => {
  it('login 提交用户名与密码', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, { status: 'ok' }))
    const res = await createApiClient({ transport }).auth.login({ username: 'alice', password: 'secret-1234' })
    expect(res).toEqual({ status: 'ok' })
    expect(calls[0]?.url).toBe('/auth/login')
    expect(calls[0]?.init.method).toBe('POST')
    expect(calls[0]?.init.credentials).toBe('same-origin')
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual({ username: 'alice', password: 'secret-1234' })
  })

  it('login 返回 mfa_required', async () => {
    const { transport } = mockTransport(jsonResponse(200, { status: 'mfa_required' }))
    const res = await createApiClient({ transport }).auth.login({ username: 'a', password: 'b' })
    expect(res.status).toBe('mfa_required')
  })

  it('mfa、reauth、logout 的路径', async () => {
    const { transport, calls } = mockTransport(
      jsonResponse(200, { status: 'ok' }),
      jsonResponse(200, { status: 'ok' }),
      new Response(null, { status: 204 }),
    )
    const client = createApiClient({ transport })
    await client.auth.mfa({ code: '123456' })
    await client.auth.reauth({ password: 'p' })
    await client.auth.logout()
    expect(calls.map((c) => c.url)).toEqual(['/auth/mfa', '/auth/reauth', '/auth/logout'])
  })

  it('登录失败抛出 ApiError', async () => {
    const { transport } = mockTransport(
      jsonResponse(401, { code: 'unauthenticated', message: '用户名或密码错误', retryable: false }),
    )
    const e = (await createApiClient({ transport })
      .auth.login({ username: 'a', password: 'b' })
      .catch((x: unknown) => x)) as ApiError
    expect(e.code).toBe('unauthenticated')
  })
})

describe('安全设置端点（TOTP / WebAuthn / 会话，第 9.2 节）', () => {
  it('TOTP：setup → enable → recovery-codes → disable', async () => {
    const { transport, calls } = mockTransport(
      jsonResponse(200, { secret: 'S', otpauthUrl: 'otpauth://totp/x', enrollToken: 'T' }),
      jsonResponse(200, { recoveryCodes: ['abcde-fghij'] }),
      jsonResponse(200, { recoveryCodes: ['k'] }),
      jsonResponse(200, { status: 'ok' }),
    )
    const a = createApiClient({ transport }).auth
    expect(await a.totpSetup()).toEqual({ secret: 'S', otpauthUrl: 'otpauth://totp/x', enrollToken: 'T' })
    expect(await a.totpEnable({ enrollToken: 'T', code: '123456' })).toEqual({ recoveryCodes: ['abcde-fghij'] })
    expect(await a.totpRecoveryCodes()).toEqual({ recoveryCodes: ['k'] })
    await a.totpDisable()
    expect(calls.map((c) => [c.init.method, c.url])).toEqual([
      ['POST', '/auth/totp/setup'],
      ['POST', '/auth/totp/enable'],
      ['POST', '/auth/totp/recovery-codes'],
      ['POST', '/auth/totp/disable'],
    ])
    expect(JSON.parse(String(calls[1]?.init.body))).toEqual({ enrollToken: 'T', code: '123456' })
  })

  it('修改本人密码：POST /auth/password（ADR-120）', async () => {
    const { transport, calls } = mockTransport(jsonResponse(200, { status: 'ok' }))
    await createApiClient({ transport }).auth.changePassword({ currentPassword: 'old', newPassword: 'new-secret-1' })
    expect(calls.map((c) => [c.init.method, c.url])).toEqual([['POST', '/auth/password']])
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual({ currentPassword: 'old', newPassword: 'new-secret-1' })
  })

  it('WebAuthn 仪式：POST /auth/webauthn/{ceremony}/begin|finish', async () => {
    const { transport, calls } = mockTransport(
      jsonResponse(200, { publicKey: { challenge: 'AQ' } }),
      jsonResponse(200, { status: 'ok' }),
    )
    const a = createApiClient({ transport }).auth
    expect(await a.webauthnBegin('register')).toEqual({ publicKey: { challenge: 'AQ' } })
    expect(await a.webauthnFinish('register', { credential: { id: 'x' }, name: '钥匙' })).toEqual({ status: 'ok' })
    expect(calls.map((c) => c.url)).toEqual(['/auth/webauthn/register/begin', '/auth/webauthn/register/finish'])
    expect(JSON.parse(String(calls[1]?.init.body))).toEqual({ credential: { id: 'x' }, name: '钥匙' })
  })

  it('GET /auth/session', async () => {
    const body = {
      userId: 'u',
      authTime: 't',
      authMethods: ['pwd'],
      reauthRequired: false,
      totpEnabled: true,
      recoveryCodesRemaining: 9,
    }
    const { transport, calls } = mockTransport(jsonResponse(200, body))
    expect(await createApiClient({ transport }).auth.session()).toEqual(body)
    expect(calls[0]?.init.method).toBe('GET')
    expect(calls[0]?.url).toBe('/auth/session')
  })

  it('mfa 可用恢复码；mfa_required 带可用方式', async () => {
    const { transport, calls } = mockTransport(
      jsonResponse(200, { status: 'mfa_required', methods: ['totp', 'webauthn'] }),
      jsonResponse(200, { status: 'ok' }),
    )
    const a = createApiClient({ transport }).auth
    expect(await a.login({ username: 'a', password: 'b' })).toEqual({
      status: 'mfa_required',
      methods: ['totp', 'webauthn'],
    })
    await a.mfa({ recoveryCode: 'abcde-fghij' })
    expect(JSON.parse(String(calls[1]?.init.body))).toEqual({ recoveryCode: 'abcde-fghij' })
  })
})

describe('upload（附件内容上传，第 13.1.3 节第 2 步）', () => {
  it('PUT <uploadUrl>，Authorization: Upload <token>，body 为文件内容', async () => {
    const { transport, calls } = mockTransport(new Response(null, { status: 204 }))
    const client = createApiClient({ transport, baseUrl: 'https://h/' })
    const blob = new Blob(['abc'], { type: 'application/pdf' })
    await client.upload('/files/f1', 'tok', blob)
    expect(calls[0]?.url).toBe('https://h/files/f1')
    expect(calls[0]?.init.method).toBe('PUT')
    expect((calls[0]?.init.headers as Record<string, string> | undefined)?.Authorization).toBe('Upload tok')
    expect((calls[0]?.init.headers as Record<string, string> | undefined)?.['Content-Type']).toBe('application/pdf')
    expect(calls[0]?.init.body).toBe(blob)
  })

  it('绝对地址的 uploadUrl 原样使用', async () => {
    const { transport, calls } = mockTransport(new Response(null, { status: 204 }))
    await createApiClient({ transport }).upload('https://files.example.com/files/f1', 't', new Blob(['x']))
    expect(calls[0]?.url).toBe('https://files.example.com/files/f1')
  })

  it('失败时抛出 ApiError', async () => {
    const { transport } = mockTransport(jsonResponse(401, { code: 'unauthenticated', message: '令牌无效' }))
    await expect(createApiClient({ transport }).upload('/files/f1', 't', new Blob(['x']))).rejects.toBeInstanceOf(
      ApiError,
    )
  })
})

// issue #1：网络中断（如 HTTP/2 PING 失败）时请求会一直挂起；timeoutMs 到期中止并报 "请求超时"，可重试。
describe('请求超时（timeoutMs）', () => {
  const hanging: Transport = (_url, init) =>
    new Promise((_resolve, reject) => {
      init.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
    })
  it('超时后中止请求并抛出可重试的 unavailable 错误', async () => {
    const client = createApiClient({ transport: hanging })
    const err = await client.call('platform.notification.list', {}, { timeoutMs: 20 }).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).code).toBe('unavailable')
    expect((err as ApiError).retryable).toBe(true)
    expect((err as ApiError).message).toContain('请求超时')
  })
  it('调用方主动取消时仍抛出 AbortError（不当作超时）', async () => {
    const client = createApiClient({ transport: hanging })
    const ac = new AbortController()
    const p = client.call('platform.notification.list', {}, { timeoutMs: 10_000, signal: ac.signal })
    ac.abort()
    const err = await p.catch((e: unknown) => e)
    expect((err as DOMException).name).toBe('AbortError')
  })
  it('按时返回的请求不受影响', async () => {
    const { transport } = mockTransport(jsonResponse(200, { items: [] }))
    const client = createApiClient({ transport })
    expect(await client.call('platform.notification.list', {}, { timeoutMs: 1000 })).toEqual({ items: [] })
  })
})
