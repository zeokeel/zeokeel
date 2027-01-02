// 企业机器人的网页嵌入与微信服务号（第 23.6.3.2 节，ADR-409～411）：访问链接、iframe 代码、重置访问密钥、服务号回调信息。
import type { ApiClient } from './client.ts'
import { trimTrailingSlashes } from './url.ts'

type Caller = Pick<ApiClient, 'call'>
type CallOpts = { idempotencyKey?: string; signal?: AbortSignal }

/** platform.bot.embed.get / reset 的结果。 */
export interface BotEmbedInfo {
  botId: string
  channelId?: string | null
  /** 网页渠道是否启用。 */
  enabled: boolean
  botEnabled: boolean
  /** 访问密钥；还没启用过网页渠道时为空。 */
  key: string
  /** 站内路径 /bot/web/<密钥>。 */
  path: string
  /** 完整地址；平台没有设置对外地址时为空（用当前站点补全）。 */
  url: string
  iframe: string
}

/** platform.bot.mp.get 的结果。 */
export interface BotMpInfo {
  botId: string
  /** 填到公众平台「服务器地址（URL）」的地址。 */
  callbackUrl: string
  callbackPath: string
  /** 从平台对外地址能看出的"微信服务器访问不到"的原因；看不出问题时为空。 */
  problem: string
}

export const botEmbedKey = (botId: string) => ['platform.bot.embed.get', botId] as const
export const botMpKey = (botId: string) => ['platform.bot.mp.get', botId] as const

export function getBotEmbed(client: Caller, botId: string, opts: CallOpts = {}): Promise<BotEmbedInfo> {
  return client.call('platform.bot.embed.get', { botId }, opts)
}

export function resetBotEmbedKey(client: Caller, botId: string, opts: CallOpts = {}): Promise<BotEmbedInfo> {
  return client.call('platform.bot.embed.reset', { botId }, opts)
}

export function getBotMp(client: Caller, botId: string, opts: CallOpts = {}): Promise<BotMpInfo> {
  return client.call('platform.bot.mp.get', { botId }, opts)
}

/** 访问链接：有对外地址用它，否则用当前站点（origin）补全路径；还没有密钥时为空串。 */
export function botEmbedLink(info: Pick<BotEmbedInfo, 'url' | 'path'>, origin: string): string {
  if (info.url) return info.url
  if (!info.path) return ''
  return trimTrailingSlashes(origin) + info.path
}

function escapeAttr(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

/** 嵌入代码（与后端 botEmbedIframe 一致）。 */
export function botEmbedIframe(src: string, title: string): string {
  return `<iframe src="${escapeAttr(src)}" title="${escapeAttr(title)}" style="width:100%;height:600px;border:0;border-radius:12px" allow="clipboard-write"></iframe>`
}
