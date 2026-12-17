// 网页嵌入与微信服务号渠道的界面逻辑（第 23.6.3.2 节，ADR-409～411）。
import type { BotChannelStatus } from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

/** 渠道保存的状态（bot.get 的 channels[] 中的一项）。 */
export interface SavedChannelState {
  enabled: boolean
  status: BotChannelStatus
  lastError: string
}

/** 服务号在界面上的状态：unreachable 为从平台地址就能看出微信服务器访问不到（未连通）。 */
export type MpState = 'off' | 'unreachable' | 'waiting' | 'connected' | 'error'

export function mpStatusView(problem: string, ch: SavedChannelState | undefined): { state: MpState; tone: StatusTone } {
  if (!ch?.enabled || ch.status === 'off') return { state: 'off', tone: 'neutral' }
  if (problem) return { state: 'unreachable', tone: 'warning' }
  if (ch.status === 'error') return { state: 'error', tone: 'error' }
  if (ch.status === 'connected') return { state: 'connected', tone: 'success' }
  return { state: 'waiting', tone: 'processing' }
}
