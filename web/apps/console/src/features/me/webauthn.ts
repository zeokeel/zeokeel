// WebAuthn 注册仪式（POST /auth/webauthn/register/begin|finish，第 9.2.3 节）与重新认证仪式（reauth，ADR-550）。
// 后端（go-webauthn）的 options 与提交的凭据中，二进制字段一律以 base64url 编码传输。
import type { AuthApi } from '@zeokeel/api-client'

export function b64urlEncode(buf: ArrayBuffer | Uint8Array): string {
  const bytes = buf instanceof Uint8Array ? buf : new Uint8Array(buf)
  let s = ''
  for (const b of bytes) s += String.fromCharCode(b)
  return btoa(s).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')
}

export function b64urlDecode(s: string): ArrayBuffer {
  const b64 = s.replaceAll('-', '+').replaceAll('_', '/') + '='.repeat((4 - (s.length % 4)) % 4)
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out.buffer
}

interface CredDescriptorJSON {
  type: 'public-key'
  id: string
  transports?: string[]
}

export interface CreationOptionsJSON {
  challenge: string
  rp: { id?: string; name: string }
  user: { id: string; name: string; displayName: string }
  pubKeyCredParams: Array<{ type: 'public-key'; alg: number }>
  timeout?: number
  excludeCredentials?: CredDescriptorJSON[]
  authenticatorSelection?: Record<string, unknown>
  attestation?: string
}

/** 服务端 JSON 形式的 PublicKeyCredentialCreationOptions → navigator.credentials.create 的参数。 */
export function creationOptions(j: CreationOptionsJSON): PublicKeyCredentialCreationOptions {
  return {
    ...j,
    challenge: b64urlDecode(j.challenge),
    user: { ...j.user, id: b64urlDecode(j.user.id) },
    ...(j.excludeCredentials
      ? {
          excludeCredentials: j.excludeCredentials.map((c) => ({
            ...c,
            id: b64urlDecode(c.id),
          })) as PublicKeyCredentialDescriptor[],
        }
      : {}),
  } as PublicKeyCredentialCreationOptions
}

/** navigator.credentials.create 的结果中注册需要的部分。 */
export interface RegistrationCredential {
  id: string
  rawId: ArrayBuffer
  type: string
  response: { clientDataJSON: ArrayBuffer; attestationObject: ArrayBuffer; getTransports?: () => string[] }
}

export function registrationJSON(c: RegistrationCredential) {
  return {
    id: c.id,
    rawId: b64urlEncode(c.rawId),
    type: c.type,
    response: {
      clientDataJSON: b64urlEncode(c.response.clientDataJSON),
      attestationObject: b64urlEncode(c.response.attestationObject),
      transports: c.response.getTransports?.() ?? [],
    },
  }
}

export const webauthnSupported = () =>
  typeof window !== 'undefined' && typeof window.PublicKeyCredential === 'function' && !!navigator.credentials

/** registerSecurityKey 完成一次注册仪式；用户取消（create 抛错或返回 null）时返回 false。 */
export async function registerSecurityKey(
  auth: Pick<AuthApi, 'webauthnBegin' | 'webauthnFinish'>,
  name: string,
  create: (o: CredentialCreationOptions) => Promise<unknown>,
): Promise<boolean> {
  const begin = await auth.webauthnBegin('register')
  let cred: unknown
  try {
    cred = await create({ publicKey: creationOptions(begin.publicKey as unknown as CreationOptionsJSON) })
  } catch {
    return false
  }
  if (!cred) return false
  await auth.webauthnFinish('register', {
    name: name.trim(),
    credential: registrationJSON(cred as RegistrationCredential),
  })
  return true
}

export interface RequestOptionsJSON {
  challenge: string
  rpId?: string
  timeout?: number
  userVerification?: string
  allowCredentials?: CredDescriptorJSON[]
}

/** 服务端 JSON 形式的 PublicKeyCredentialRequestOptions → navigator.credentials.get 的参数。 */
export function requestOptions(j: RequestOptionsJSON): PublicKeyCredentialRequestOptions {
  return {
    ...j,
    challenge: b64urlDecode(j.challenge),
    ...(j.allowCredentials
      ? {
          allowCredentials: j.allowCredentials.map((c) => ({
            ...c,
            id: b64urlDecode(c.id),
          })) as PublicKeyCredentialDescriptor[],
        }
      : {}),
  } as PublicKeyCredentialRequestOptions
}

/** navigator.credentials.get 的结果中断言需要的部分。 */
export interface AssertionCredential {
  id: string
  rawId: ArrayBuffer
  type: string
  response: {
    clientDataJSON: ArrayBuffer
    authenticatorData: ArrayBuffer
    signature: ArrayBuffer
    userHandle: ArrayBuffer | null
  }
}

export function assertionJSON(c: AssertionCredential) {
  return {
    id: c.id,
    rawId: b64urlEncode(c.rawId),
    type: c.type,
    response: {
      clientDataJSON: b64urlEncode(c.response.clientDataJSON),
      authenticatorData: b64urlEncode(c.response.authenticatorData),
      signature: b64urlEncode(c.response.signature),
      ...(c.response.userHandle ? { userHandle: b64urlEncode(c.response.userHandle) } : {}),
    },
  }
}

/** verifySecurityKey 用通行密钥完成一次重新认证仪式；用户取消（get 抛错或返回 null）时返回 false。 */
export async function verifySecurityKey(
  auth: Pick<AuthApi, 'webauthnBegin' | 'webauthnFinish'>,
  returnTo: string,
  get: (o: CredentialRequestOptions) => Promise<unknown>,
): Promise<boolean> {
  const begin = await auth.webauthnBegin('reauth')
  let cred: unknown
  try {
    cred = await get({ publicKey: requestOptions(begin.publicKey as unknown as RequestOptionsJSON) })
  } catch {
    return false
  }
  if (!cred) return false
  await auth.webauthnFinish('reauth', { returnTo, credential: assertionJSON(cred as AssertionCredential) })
  return true
}
