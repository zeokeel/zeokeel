// 通知渠道设置 notify.channels 的编辑（第 15.1.2 节；后端 internal/platform/notifychannels.go 的 parseNotifyChannels）。
import { isHttpUrl, type NotifyChannel, type NotifyChannelType, type NotifyKind } from '@zeokeel/api-client'

export const CHANNEL_TYPES: readonly NotifyChannelType[] = ['wecom', 'dingtalk', 'feishu']
export const NOTIFY_KINDS: readonly NotifyKind[] = ['approval', 'mention', 'automation', 'system']
const MASK = '***'

export interface ChannelDraft {
  name: string
  type: NotifyChannelType
  url: string
  /** 新输入的密钥；空表示不修改。 */
  secret: string
  /** 已保存密钥（读取时为 ***）。 */
  hasSecret: boolean
  /** 读取时的名称（新渠道为空）：后端按名称沿用已保存的密钥。 */
  savedName: string
  kinds: NotifyKind[]
}

export function emptyChannel(): ChannelDraft {
  return { name: '', type: 'wecom', url: '', secret: '', hasSecret: false, savedName: '', kinds: [] }
}

/** 只有钉钉、飞书机器人有加签密钥。 */
export function supportsSecret(type: NotifyChannelType): boolean {
  return type === 'dingtalk' || type === 'feishu'
}

export function channelDrafts(value: unknown): ChannelDraft[] {
  if (!Array.isArray(value)) return []
  return value
    .filter((v): v is NotifyChannel => typeof v === 'object' && v !== null)
    .map((c) => ({
      name: String(c.name ?? ''),
      type: CHANNEL_TYPES.includes(c.type) ? c.type : 'wecom',
      url: String(c.url ?? ''),
      secret: '',
      hasSecret: c.secret === MASK,
      savedName: String(c.name ?? ''),
      kinds: Array.isArray(c.kinds) ? c.kinds.filter((k) => NOTIFY_KINDS.includes(k)) : [],
    }))
}

/** channelsValue：settings.update 的值。未输入新密钥且名称未变时传 *** 沿用已保存的密钥。 */
export function channelsValue(drafts: readonly ChannelDraft[]): NotifyChannel[] {
  return drafts.map((d) => {
    const c: NotifyChannel = { name: d.name.trim(), type: d.type, url: d.url.trim() }
    if (supportsSecret(d.type)) {
      if (d.secret) c.secret = d.secret
      else if (d.hasSecret && d.savedName === c.name) c.secret = MASK
    }
    if (d.kinds.length > 0) c.kinds = [...d.kinds]
    return c
  })
}

export interface ChannelError {
  index: number
  field: 'name' | 'url'
  reason: 'required' | 'tooLong' | 'duplicate' | 'url'
}

export function validateChannels(drafts: readonly ChannelDraft[]): ChannelError[] {
  const errs: ChannelError[] = []
  const seen = new Set<string>()
  drafts.forEach((d, index) => {
    const name = d.name.trim()
    if (!name) errs.push({ index, field: 'name', reason: 'required' })
    else if ([...name].length > 64) errs.push({ index, field: 'name', reason: 'tooLong' })
    else if (seen.has(name)) errs.push({ index, field: 'name', reason: 'duplicate' })
    seen.add(name)
    if (!isHttpUrl(d.url.trim())) errs.push({ index, field: 'url', reason: 'url' })
  })
  return errs
}
