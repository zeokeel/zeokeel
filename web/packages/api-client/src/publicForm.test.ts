import { describe, expect, it } from 'vitest'
import { ApiError } from './errors.ts'
import { createPublicApi } from './publicForm.ts'
import type { Transport } from './transport.ts'

function recorder(status = 200, body: unknown = {}) {
  const calls: { url: string; init: RequestInit }[] = []
  const transport: Transport = async (url, init) => {
    calls.push({ url, init })
    return new Response(status === 204 ? null : JSON.stringify(body), { status })
  }
  return { transport, calls }
}

describe('createPublicApi', () => {
  it('不带会话 Cookie 与环境头；路径按应用与表单名编码', async () => {
    const r = recorder(200, { title: '报修' })
    const api = createPublicApi({ transport: r.transport })
    expect(await api.form('itsm', 'repair')).toEqual({ title: '报修' })
    expect(r.calls[0]?.url).toBe('/api/public/forms/itsm/repair')
    expect(r.calls[0]?.init.credentials).toBe('omit')
    const h = new Headers(r.calls[0]?.init.headers)
    expect(h.get('ZeoKeel-Env')).toBeNull()
  })

  it('提交、验证码、上传、进度的地址与请求体', async () => {
    const r = recorder()
    const api = createPublicApi({ transport: r.transport })
    await api.submit('itsm', 'repair', { formToken: 't', nonce: '1', values: { title: 'a' } })
    await api.code('itsm', 'repair', { formToken: 't', email: 'a@b.cn' })
    await api.upload('itsm', 'repair', { formToken: 't', field: 'photos', name: 'a.png', size: 3, mime: 'image/png' })
    await api.status('a.b')
    expect(r.calls.map((c) => `${c.init.method} ${c.url}`)).toEqual([
      'POST /api/public/forms/itsm/repair',
      'POST /api/public/forms/itsm/repair/code',
      'POST /api/public/forms/itsm/repair/upload',
      'GET /api/public/status/a.b',
    ])
    expect(JSON.parse(String(r.calls[0]?.init.body))).toEqual({ formToken: 't', nonce: '1', values: { title: 'a' } })
  })

  it('错误响应转为 ApiError（含字段错误）', async () => {
    const r = recorder(422, {
      code: 'validation_failed',
      message: '验证码不正确或已过期',
      retryable: false,
      fieldErrors: [{ field: 'code', reason: 'invalid', message: '验证码不正确或已过期' }],
    })
    const api = createPublicApi({ transport: r.transport })
    const e = await api.submit('itsm', 'repair', { formToken: 't' }).catch((x: unknown) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect((e as ApiError).fieldErrors[0]?.field).toBe('code')
  })

  it('上传文件内容：PUT 到 uploadUrl，Authorization: Upload', async () => {
    const r = recorder(204)
    const api = createPublicApi({ transport: r.transport })
    await api.put('/files/itsm/1', 'tok', new Blob(['x'], { type: 'image/png' }))
    expect(r.calls[0]?.init.method).toBe('PUT')
    expect(new Headers(r.calls[0]?.init.headers).get('Authorization')).toBe('Upload tok')
  })

  it('网络错误为 unavailable', async () => {
    const api = createPublicApi({
      transport: async () => {
        throw new TypeError('failed')
      },
    })
    const e = await api.status('x').catch((x: unknown) => x)
    expect((e as ApiError).code).toBe('unavailable')
  })
})
