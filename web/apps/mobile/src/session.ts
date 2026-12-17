import { ApiError } from '@zeokeel/api-client'

/** isUnauthenticated：会话不存在或已过期（HTTP 401），需要转到登录页。 */
export function isUnauthenticated(e: unknown): boolean {
  return e instanceof ApiError && (e.status === 401 || e.code === 'unauthenticated')
}
