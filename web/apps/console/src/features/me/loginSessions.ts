import type { LoginSession } from '@zeokeel/api-client'

/** 设备名：浏览器 · 系统（客户端应用或系统未知时只显示浏览器 / 应用名）。 */
export function sessionDevice(s: Pick<LoginSession, 'browser' | 'os' | 'deviceType'>): string {
  if (s.deviceType === 'app' || !s.os || s.os === '未知系统') return s.browser
  return `${s.browser} · ${s.os}`
}

/** 除当前设备外的会话数（"退出其他所有设备" 是否可用）。 */
export function otherSessionCount(items: readonly LoginSession[]): number {
  return items.filter((s) => !s.current).length
}

export const ME_SESSIONS_KEY = ['platform.me.session.list'] as const
export const userSessionsKey = (userId: string) => ['platform.user.session.list', userId] as const
