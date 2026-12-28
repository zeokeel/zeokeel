// 登录方式页的纯逻辑（第 9.1.3 节、第 23.6.1 节，ADR-421～423；用户追加 3）。
import type { AppUse, EnterpriseApp } from '../../shared/connectors.ts'

/** 飞书、钉钉、企业微信：展开填应用凭据，下方 "这份凭据还用于" 通讯录同步与消息通知。 */
export const LOGIN_IM_KINDS = ['feishu', 'dingtalk', 'wecom'] as const
export type LoginImKind = (typeof LOGIN_IM_KINDS)[number]

export function imLoginApps(apps: readonly EnterpriseApp[]): EnterpriseApp[] {
  return LOGIN_IM_KINDS.flatMap((k) => apps.filter((a) => a.kind === k))
}

export function loginOn(app: Pick<EnterpriseApp, 'uses'>): boolean {
  return app.uses.some((u) => u.key === 'login' && u.state === 'on')
}

/** "这份凭据还用于"：通讯录同步、消息通知两个开关。 */
export function alsoUses(app: Pick<EnterpriseApp, 'uses'>): AppUse[] {
  return app.uses.filter((u) => (u.key === 'directory' || u.key === 'notify') && u.state !== 'na')
}

/** 员工连接器、企业机器人的使用情况（只显示，在各自页面设置）。 */
export function otherUses(app: Pick<EnterpriseApp, 'uses'>): AppUse[] {
  return app.uses.filter((u) => (u.key === 'connector' || u.key === 'bot') && u.state !== 'na')
}

export interface PasswordLogin {
  on: boolean
  accounts: number
  /** 设了本地密码的平台管理员数（关闭后他们仍可登录，ADR-551）；旧版本服务端不返回。 */
  adminAccounts?: number
  /** 还有其他可用的登录方式、且有设了本地密码的平台管理员（服务端与关闭时的检查同一口径）；旧版本服务端不返回。 */
  canTurnOff?: boolean
}

/**
 * 点关闭账号密码时：不能关闭则直接说明原因（没有设了本地密码的平台管理员为 noAdmin，ADR-551；它是最后一个可用的登录方式
 * 为 blocked），否则二次确认（未知时确认，由服务端兜底）。
 */
export function passwordOffAction(p: PasswordLogin | undefined): 'blocked' | 'noAdmin' | 'confirm' {
  if (p?.canTurnOff !== false) return 'confirm'
  return p.adminAccounts === 0 ? 'noAdmin' : 'blocked'
}

/** 账号密码一行：未读到时按开启显示（与后端默认一致）。 */
export function passwordState(p: PasswordLogin | undefined): { on: boolean; detail: string } {
  const on = p?.on ?? true
  return { on, detail: on ? 'loginMethods.password.onDetail' : 'loginMethods.password.offDetail' }
}
