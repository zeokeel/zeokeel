import type { IdpSyncSettings, ImIdpConfig } from '@zeokeel/api-client'

// 企业微信 / 钉钉 / 飞书身份源的结构化表单（规格第 9.1.2 节，ADR-083、084、085）。
// 后端 platform/idpconfig_im.go：config 为 IMConfig，密钥为 {"app": 应用 Secret, "contact": 通讯录 Secret}。

export type ImKind = 'wecom' | 'dingtalk' | 'feishu'

export const IM_KINDS: ImKind[] = ['wecom', 'dingtalk', 'feishu']

export function isImKind(k: string | undefined): k is ImKind {
  return k === 'wecom' || k === 'dingtalk' || k === 'feishu'
}

export type MessageKind = NonNullable<ImIdpConfig['messageKinds']>[number]

export interface ImIdpForm {
  clientId: string
  agentId?: string
  corpId?: string
  domain: 'feishu' | 'lark'
  subjectField: 'user_id' | 'union_id' | 'open_id'
  qrLogin: boolean
  inAppLogin: boolean
  messaging: boolean
  messageKinds: MessageKind[]
  existingUsersOnly: boolean
  linkEmail: boolean
  emailVerified: boolean
  /** 应用 Secret；编辑时留空表示不修改。 */
  appSecret?: string
  /** 通讯录 Secret（企业微信通讯录同步；可选）。 */
  contactSecret?: string
  syncEnabled: boolean
  schedule?: string
  rootDepartment?: string
  handoverTo: 'none' | 'manager'
  managerFrom: 'explicit' | 'deptLeader'
}

const str = (v: unknown) => (typeof v === 'string' ? v : undefined)
const bool = (v: unknown, def: boolean) => (typeof v === 'boolean' ? v : def)

/** 已保存的 config / sync → 表单。 */
export function imIdpForm(
  _kind: ImKind,
  config: Record<string, unknown>,
  sync: Record<string, unknown> | null | undefined,
): ImIdpForm {
  const kinds = Array.isArray(config.messageKinds) ? (config.messageKinds as MessageKind[]) : ['approval', 'mention']
  const f: ImIdpForm = {
    clientId: str(config.clientId) ?? '',
    domain: config.domain === 'lark' ? 'lark' : 'feishu',
    subjectField: (str(config.subjectField) as ImIdpForm['subjectField']) ?? 'user_id',
    qrLogin: bool(config.qrLogin, true),
    inAppLogin: bool(config.inAppLogin, true),
    messaging: bool(config.messaging, false),
    messageKinds: kinds as MessageKind[],
    existingUsersOnly: bool(config.existingUsersOnly, false),
    linkEmail: bool(config.linkEmail, false),
    emailVerified: bool(config.emailVerified, false),
    syncEnabled: sync?.enabled === true,
    handoverTo: sync?.handoverTo === 'manager' ? 'manager' : 'none',
    managerFrom: sync?.managerFrom === 'deptLeader' ? 'deptLeader' : 'explicit',
  }
  const agent = str(config.agentId)
  if (agent) f.agentId = agent
  const corp = str(config.corpId)
  if (corp) f.corpId = corp
  const schedule = str(sync?.schedule)
  if (schedule) f.schedule = schedule
  const root = str(sync?.rootDepartment)
  if (root) f.rootDepartment = root
  return f
}

/**
 * 表单 → platform.idp.create / update 的 config、secret（未填应用 Secret 时省略）与 sync（未开启同步且原来没有时为 null）。
 * original 中表单没有的项原样保留。
 */
export function imIdpInput(
  kind: ImKind,
  f: ImIdpForm,
  original: Record<string, unknown>,
): { config: Record<string, unknown>; secret?: string; sync: IdpSyncSettings | null } {
  const config: Record<string, unknown> = { ...original }
  for (const k of ['agentId', 'corpId', 'domain', 'subjectField'] as const) delete config[k]
  Object.assign(config, {
    clientId: f.clientId.trim(),
    qrLogin: f.qrLogin,
    inAppLogin: f.inAppLogin,
    messaging: f.messaging,
    messageKinds: f.messageKinds,
    existingUsersOnly: f.existingUsersOnly,
    linkEmail: f.linkEmail,
    emailVerified: f.emailVerified,
  })
  if (kind !== 'feishu' && f.agentId?.trim()) config.agentId = f.agentId.trim()
  if (kind === 'dingtalk' && f.corpId?.trim()) config.corpId = f.corpId.trim()
  if (kind === 'feishu') {
    config.domain = f.domain
    config.subjectField = f.subjectField
  }
  const out: { config: Record<string, unknown>; secret?: string; sync: IdpSyncSettings | null } = { config, sync: null }
  if (f.appSecret?.trim()) {
    const s: Record<string, string> = { app: f.appSecret.trim() }
    if (f.contactSecret?.trim()) s.contact = f.contactSecret.trim()
    out.secret = JSON.stringify(s)
  }
  if (f.syncEnabled || f.schedule || f.rootDepartment) {
    const sync: IdpSyncSettings = {
      provider: kind,
      enabled: f.syncEnabled,
      handoverTo: f.handoverTo,
      managerFrom: f.managerFrom,
    }
    if (f.schedule?.trim()) sync.schedule = f.schedule.trim()
    if (f.rootDepartment?.trim()) sync.rootDepartment = f.rootDepartment.trim()
    out.sync = sync
  }
  return out
}

/** 在厂商后台登记的回调地址；新建时（还没有 ID）为 undefined。 */
export function imCallbackUrl(origin: string, id: string | undefined): string | undefined {
  return id ? `${origin.replace(/\/+$/, '')}/auth/im/${id}/callback` : undefined
}

/** 在厂商后台配置的可信域名 / 安全域名（站点主机名与端口）。 */
export function imTrustedHost(origin: string): string {
  try {
    return new URL(origin).host
  } catch {
    return origin
  }
}
