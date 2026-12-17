import { describe, expect, it } from 'vitest'
import { b64urlDecode, b64urlEncode, creationOptions, registerSecurityKey, registrationJSON } from './webauthn.ts'

describe('WebAuthn 注册仪式的编解码（第 9.2.3 节）', () => {
  it('base64url 往返', () => {
    const bytes = new Uint8Array([0, 1, 250, 251, 252, 253, 254, 255])
    const s = b64urlEncode(bytes)
    expect(s).not.toMatch(/[+/=]/)
    expect([...new Uint8Array(b64urlDecode(s))]).toEqual([...bytes])
  })

  it('creationOptions 把 challenge、user.id、excludeCredentials[].id 解码为二进制', () => {
    const o = creationOptions({
      challenge: b64urlEncode(new Uint8Array([1, 2, 3])),
      rp: { name: 'ZeoKeel' },
      user: { id: b64urlEncode(new Uint8Array([9])), name: 'zhang', displayName: '张三' },
      pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
      excludeCredentials: [{ type: 'public-key', id: b64urlEncode(new Uint8Array([7, 7])) }],
    })
    expect([...new Uint8Array(o.challenge as ArrayBuffer)]).toEqual([1, 2, 3])
    expect([...new Uint8Array(o.user.id as ArrayBuffer)]).toEqual([9])
    expect([...new Uint8Array(o.excludeCredentials?.[0]?.id as ArrayBuffer)]).toEqual([7, 7])
    expect(o.rp.name).toBe('ZeoKeel')
  })

  it('registrationJSON 把凭据的二进制字段编码为 base64url', () => {
    const j = registrationJSON({
      id: 'abc',
      rawId: new Uint8Array([1]).buffer,
      type: 'public-key',
      response: {
        clientDataJSON: new Uint8Array([2]).buffer,
        attestationObject: new Uint8Array([3]).buffer,
        getTransports: () => ['usb'],
      },
    })
    expect(j).toEqual({
      id: 'abc',
      rawId: 'AQ',
      type: 'public-key',
      response: { clientDataJSON: 'Ag', attestationObject: 'Aw', transports: ['usb'] },
    })
  })
})

describe('registerSecurityKey（POST /auth/webauthn/register/begin|finish）', () => {
  it('begin 的 publicKey 解码后交给浏览器，finish 提交凭据与名称', async () => {
    const calls: unknown[][] = []
    const auth = {
      webauthnBegin: async (c: string) => {
        calls.push(['begin', c])
        return {
          publicKey: {
            challenge: 'AQI',
            rp: { name: 'x' },
            user: { id: 'CQ', name: 'u', displayName: 'U' },
            pubKeyCredParams: [],
          },
        }
      },
      webauthnFinish: async (c: string, input: unknown) => {
        calls.push(['finish', c, input])
        return { status: 'ok' }
      },
    }
    let seen: PublicKeyCredentialCreationOptions | undefined
    const ok = await registerSecurityKey(auth, ' 钥匙 ', async (o) => {
      seen = o.publicKey
      return {
        id: 'k',
        rawId: new Uint8Array([1]).buffer,
        type: 'public-key',
        response: { clientDataJSON: new Uint8Array([2]).buffer, attestationObject: new Uint8Array([3]).buffer },
      }
    })
    expect(ok).toBe(true)
    expect([...new Uint8Array(seen?.challenge as ArrayBuffer)]).toEqual([1, 2])
    expect(calls[0]).toEqual(['begin', 'register'])
    expect(calls[1]).toEqual([
      'finish',
      'register',
      {
        name: '钥匙',
        credential: {
          id: 'k',
          rawId: 'AQ',
          type: 'public-key',
          response: { clientDataJSON: 'Ag', attestationObject: 'Aw', transports: [] },
        },
      },
    ])
  })

  it('用户取消时不调用 finish，返回 false', async () => {
    let finished = false
    const auth = {
      webauthnBegin: async () => ({
        publicKey: {
          challenge: 'AQ',
          rp: { name: 'x' },
          user: { id: 'AQ', name: 'u', displayName: 'U' },
          pubKeyCredParams: [],
        },
      }),
      webauthnFinish: async () => {
        finished = true
        return { status: 'ok' }
      },
    }
    expect(
      await registerSecurityKey(auth, 'k', async () => {
        throw new DOMException('cancel', 'NotAllowedError')
      }),
    ).toBe(false)
    expect(finished).toBe(false)
  })
})
