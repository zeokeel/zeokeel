// 企业机器人管理界面的纯逻辑（第 23 章 5.7.5，ADR-394）。
import {
  type BotAudience,
  type BotChannel,
  type BotChannelKindDef,
  type BotChannelStatus,
  type BotCitation,
  type BotEnterpriseApp,
  type BotInput,
  type BotListItem,
  kbPageHref,
} from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

/** 绑定知识库时的提示：none 不提示；visible 内容对能找到机器人的人可见；external 面向外部的机器人再加一层提醒。 */
export type BotKbNotice = 'none' | 'visible' | 'external'

export function botKbNotice(audience: BotAudience, kbCount: number): BotKbNotice {
  if (kbCount === 0) return 'none'
  return audience === 'external' ? 'external' : 'visible'
}

export function channelStatusTone(status: BotChannelStatus): StatusTone {
  switch (status) {
    case 'connected':
      return 'success'
    case 'pending':
      return 'processing'
    case 'error':
      return 'error'
    default:
      return 'neutral'
  }
}

/** 飞书 / 钉钉渠道可选的身份源（同类、已配置；停用的排在后面）。单项凭据类（企业微信智能机器人、服务号）不需要选择。 */
export function channelAppChoices(def: BotChannelKindDef, apps: readonly BotEnterpriseApp[]): BotEnterpriseApp[] {
  if (def.appKind !== 'feishu' && def.appKind !== 'dingtalk') return []
  return apps
    .filter((a) => a.kind === def.appKind && a.configured && a.id)
    .sort((a, b) => Number(b.enabled) - Number(a.enabled))
}

export type ChannelReadiness =
  | { ok: true }
  | { ok: false; reason: 'chooseApp' | 'appMissing' }
  | { ok: false; reason: 'fieldMissing'; field: string }

/** 渠道能否开启：需要的企业应用是否已就绪、必填项是否已填（机密已保存的视为已填）。 */
export function channelReadiness(
  def: BotChannelKindDef,
  saved: BotChannel | undefined,
  apps: readonly BotEnterpriseApp[],
  config: Readonly<Record<string, string>>,
  secrets: Readonly<Record<string, string>>,
  appId?: string,
): ChannelReadiness {
  if (def.appKind === 'feishu' || def.appKind === 'dingtalk') {
    if (!appId) return { ok: false, reason: 'chooseApp' }
  } else if (def.appKind) {
    if (!apps.some((a) => a.kind === def.appKind && a.configured)) return { ok: false, reason: 'appMissing' }
  }
  for (const f of def.fields) {
    if (!f.required) continue
    const filled = f.secret
      ? (secrets[f.key] ?? '').trim() !== '' || (saved?.secretsSet ?? []).includes(f.key)
      : (config[f.key] ?? '').trim() !== ''
    if (!filled) return { ok: false, reason: 'fieldMissing', field: f.label }
  }
  return { ok: true }
}

/** 列表里的渠道摘要：已开启的渠道与其中出错的个数。 */
export function channelSummary(item: Pick<BotListItem, 'channels'>): { enabled: string[]; errors: number } {
  const on = (item.channels ?? []).filter((c) => c.enabled)
  return { enabled: on.map((c) => c.kind), errors: on.filter((c) => c.status === 'error').length }
}

/** 答复率（百分比，取整）；没有提问时为空。 */
export function answerRate(t: { questions: number; answered: number }): number | undefined {
  if (t.questions <= 0) return undefined
  return Math.round((t.answered / t.questions) * 100)
}

export function citationHref(c: BotCitation): string {
  return c.link || kbPageHref(c.kbId, c.path)
}

/** 新建向导的草稿。 */
export interface BotDraft {
  name: string
  intro: string
  greeting: string
  persona: string
  modelKey: string
  fallbackText: string
  departmentId?: string
  audience: BotAudience
  kbIds: string[]
}

export function emptyDraft(fallbackText: string): BotDraft {
  return { name: '', intro: '', greeting: '', persona: '', modelKey: '', fallbackText, audience: 'internal', kbIds: [] }
}

export function draftValid(d: BotDraft): boolean {
  return d.name.trim() !== '' && d.fallbackText.trim() !== ''
}

export function wizardCreateInput(d: BotDraft): BotInput & { name: string } {
  const input: BotInput & { name: string } = {
    name: d.name.trim(),
    intro: d.intro.trim(),
    greeting: d.greeting.trim(),
    persona: d.persona.trim(),
    modelKey: d.modelKey,
    fallbackText: d.fallbackText.trim(),
    audience: d.audience,
    kbIds: d.kbIds,
  }
  if (d.departmentId) input.departmentId = d.departmentId
  return input
}

/**
 * 渠道需要的应用凭据从哪里来（用户追加 3，ADR-421）：飞书、钉钉用 "登录方式" 里的应用凭据（login）；
 * 企业微信智能机器人、微信服务号的凭据在本渠道里填写（channel），全平台一份、所有机器人共用。
 */
export function botCredentialSource(appKind: NonNullable<BotChannelKindDef['appKind']>): 'login' | 'channel' {
  return appKind === 'feishu' || appKind === 'dingtalk' ? 'login' : 'channel'
}

/** 渠道里填写的凭据 → platform.enterprise_app.save 的参数（Secret 留空表示不修改）。 */
export function botCredentialArgs(
  appKind: 'wecom_bot' | 'wechat_mp',
  f: { id?: string; secret?: string },
): Record<string, string> {
  const id = (f.id ?? '').trim()
  const secret = (f.secret ?? '').trim()
  const out: Record<string, string> =
    appKind === 'wecom_bot'
      ? { kind: 'wecom', ...(id ? { botId: id } : {}) }
      : { kind: 'wechat_mp', ...(id ? { appId: id } : {}) }
  if (secret) out[appKind === 'wecom_bot' ? 'botSecret' : 'secret'] = secret
  return out
}
