// 机器人渠道（钉钉 / 飞书 / 企业微信长连接）的连接状态与后台设置指引（第 23.6.3.1 节，ADR-397～398）。
import type { StatusTone } from '@zeokeel/ui'

export type LongConnectionKind = 'wecom' | 'feishu' | 'dingtalk'

export function isLongConnectionKind(kind: string): kind is LongConnectionKind {
  return kind === 'wecom' || kind === 'feishu' || kind === 'dingtalk'
}

/** platform.bot.channel.connection.status 的一项。 */
export interface ChannelConnectionStatus {
  id?: string
  kind?: LongConnectionKind
  enabled: boolean
  status: 'off' | 'pending' | 'connected' | 'error'
  lastError: string
  statusAt?: string
  /** 有实例正在维持连接（租约未过期）。 */
  running: boolean
}

/** platform.bot.channel.connection.test 的结果。 */
export interface ChannelTestResult {
  ok: boolean
  status: string
  message: string
}

/** 界面显示的连接状态：noWorker 表示启用了但没有任何实例在维持连接（服务没有运行后台任务）。 */
export type ConnectionState = 'off' | 'pending' | 'connected' | 'error' | 'noWorker'

export function connectionView(s: ChannelConnectionStatus | undefined): { state: ConnectionState; tone: StatusTone } {
  if (!s?.enabled || s.status === 'off') return { state: 'off', tone: 'neutral' }
  if (s.status === 'error') return { state: 'error', tone: 'error' }
  if (!s.running) return { state: 'noWorker', tone: 'warning' }
  if (s.status === 'connected') return { state: 'connected', tone: 'success' }
  return { state: 'pending', tone: 'processing' }
}

/** 状态刷新间隔（毫秒）；false 不刷新。 */
export function pollInterval(state: ConnectionState): number | false {
  switch (state) {
    case 'pending':
    case 'noWorker':
      return 3000
    case 'error':
      return 15000
    case 'connected':
      return 30000
    default:
      return false
  }
}

/**
 * 在对方后台要做的事（文案键 botChannel.guide.<kind>.steps.<n>）与需要的权限点 / 凭据（原样显示的标识）。
 * 内容核对自三家官方文档，见第 23.6.3.1 节的表格。
 */
export const CHANNEL_GUIDES: Record<LongConnectionKind, { steps: string[]; needs: string[] }> = {
  wecom: { steps: ['s1', 's2', 's3', 's4'], needs: ['BotID', 'Secret'] },
  feishu: {
    steps: ['s1', 's2', 's3', 's4', 's5'],
    needs: [
      'App ID',
      'App Secret',
      'im:message.p2p_msg:readonly',
      'im:message.group_at_msg:readonly',
      'im:message:send_as_bot',
    ],
  },
  dingtalk: { steps: ['s1', 's2', 's3', 's4'], needs: ['Client ID (AppKey)', 'Client Secret (AppSecret)'] },
}
