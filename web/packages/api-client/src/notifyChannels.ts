// 通知渠道设置 notify.channels（platform.settings.get / update 的值，第 15.1.2 节；后端 internal/platform/notifychannels.go）。

export type NotifyChannelType = 'wecom' | 'dingtalk' | 'feishu'

/** 推送的通知类别；省略 kinds 表示全部。 */
export type NotifyKind = 'approval' | 'mention' | 'automation' | 'system'

export interface NotifyChannel {
  /** 唯一，1–64 字符。 */
  name: string
  type: NotifyChannelType
  /** 机器人 Webhook 的 http(s) 地址。 */
  url: string
  /** 钉钉、飞书的加签密钥。读取时为 "***"；更新时传 "***" 表示沿用同名渠道已保存的密钥。 */
  secret?: string
  kinds?: NotifyKind[]
}

/** 设置键。 */
export const NOTIFY_CHANNELS_KEY = 'notify.channels'
