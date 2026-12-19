import { describe, expect, it } from 'vitest'
import { ApiError, createApiClient, describeError, errorFromResponse, type Transport } from './index.ts'

const transportOf =
  (res: Response): Transport =>
  async () =>
    res

describe('requestId（响应头 X-Request-Id）', () => {
  it('错误响应带 X-Request-Id 时写入 ApiError.requestId', async () => {
    const res = new Response(JSON.stringify({ code: 'forbidden', message: '无权限', retryable: false }), {
      status: 403,
      headers: { 'Content-Type': 'application/json', 'X-Request-Id': 'req-1' },
    })
    const client = createApiClient({ transport: transportOf(res) })
    const err = await client.call('crm.lead.query').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).requestId).toBe('req-1')
  })

  it('details 为对象时保留', () => {
    const e = errorFromResponse(404, { code: 'not_found', message: 'x', retryable: false, details: { reason: 'r' } })
    expect(e.details).toEqual({ reason: 'r' })
    expect(errorFromResponse(404, { code: 'not_found', message: 'x', details: 'bad' }).details).toBeUndefined()
  })
})

describe('describeError：统一错误显示（第 12.10.6 节、ADR-041）', () => {
  it('internal 是平台缺陷：不可重试，编号优先取 traceId', () => {
    const e = errorFromResponse(
      500,
      { code: 'internal', message: '内部错误', retryable: false, traceId: 't-9' },
      'req-2',
    )
    expect(describeError(e)).toEqual({ defect: true, retryable: false, ref: 't-9' })
  })

  it('能力不存在（details.reason = capability_not_found）是平台缺陷，不显示能力 ID', () => {
    const e = errorFromResponse(
      404,
      {
        code: 'not_found',
        message: '能力 crm.role.list 不存在',
        retryable: false,
        details: { reason: 'capability_not_found' },
      },
      'req-3',
    )
    const v = describeError(e)
    expect(v).toEqual({ defect: true, retryable: false, ref: 'req-3' })
  })

  it('不可重试的 unavailable 是平台缺陷；可重试的不是', () => {
    expect(describeError(errorFromResponse(503, { code: 'unavailable', message: 'x', retryable: false }, 'r'))).toEqual(
      {
        defect: true,
        retryable: false,
        ref: 'r',
      },
    )
    expect(describeError(errorFromResponse(503, { code: 'unavailable', message: '迁移中', retryable: true }))).toEqual({
      defect: false,
      retryable: true,
      message: '迁移中',
    })
  })

  it('普通业务错误：显示消息与提示，按 retryable 决定是否重试', () => {
    expect(
      describeError(errorFromResponse(404, { code: 'not_found', message: '记录不存在', retryable: false })),
    ).toEqual({
      defect: false,
      retryable: false,
      message: '记录不存在',
    })
    expect(
      describeError(
        errorFromResponse(403, { code: 'forbidden', message: '无权限', hint: '请联系管理员', retryable: false }),
      ),
    ).toEqual({ defect: false, retryable: false, message: '无权限', hint: '请联系管理员' })
    expect(describeError(new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true }))).toEqual(
      {
        defect: false,
        retryable: true,
        message: '无法连接服务器',
      },
    )
  })

  it('非 ApiError：显示消息，可重试（前端无法判断，保持原行为）', () => {
    expect(describeError(new Error('超时'))).toEqual({ defect: false, retryable: true, message: '超时' })
    expect(describeError('出错了')).toEqual({ defect: false, retryable: true, message: '出错了' })
    expect(describeError(undefined)).toEqual({ defect: false, retryable: true })
  })
})

describe('describeError：能力不存在时的应用加载原因（ADR-467）', () => {
  it('details.appLoadError 为非空字符串时作为 cause 返回', () => {
    const e = errorFromResponse(
      404,
      {
        code: 'not_found',
        message: '能力 crm.lead.query 不存在',
        retryable: false,
        traceId: 't-1',
        details: { reason: 'capability_not_found', appLoadError: '对象 lead 的字段 owner 引用了不存在的对象 staff' },
      },
      't-1',
    )
    expect(describeError(e)).toEqual({
      defect: true,
      retryable: false,
      ref: 't-1',
      cause: '对象 lead 的字段 owner 引用了不存在的对象 staff',
    })
  })

  it('appLoadError 缺失、为空或不是字符串时不返回 cause；其他缺陷不读取 appLoadError', () => {
    for (const appLoadError of [undefined, '', 42]) {
      const e = errorFromResponse(404, {
        code: 'not_found',
        message: 'x',
        traceId: 't',
        details: { reason: 'capability_not_found', appLoadError },
      })
      expect(describeError(e)).toEqual({ defect: true, retryable: false, ref: 't' })
    }
    const internal = errorFromResponse(500, { code: 'internal', message: 'x', details: { appLoadError: 'y' } })
    expect(describeError(internal)).toEqual({ defect: true, retryable: false })
  })
})
