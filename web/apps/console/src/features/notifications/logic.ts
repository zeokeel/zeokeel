import type { NotificationKind } from '@zeokeel/api-client'

// 通知中心的筛选（ADR-093）：按类型页签、只看未读、按类型全部已读。

export type NotifyTab = 'all' | NotificationKind

export const NOTIFY_KINDS: readonly NotifyTab[] = [
  'all',
  'agent_waiting',
  'approval',
  'mention',
  'agent_task',
  'automation',
  'system',
  'sla',
]

export function notifyKind(v: string | null | undefined): NotifyTab {
  return (NOTIFY_KINDS as readonly string[]).includes(v ?? '') ? (v as NotifyTab) : 'all'
}

/** platform.notification.list 的参数。 */
export function listArgs(kind: NotifyTab, unread: boolean, cursor?: string): Record<string, unknown> {
  return {
    limit: 20,
    ...(kind !== 'all' ? { kind } : {}),
    ...(unread ? { unread: true } : {}),
    ...(cursor ? { cursor } : {}),
  }
}

/** platform.notification.mark_all_read 的参数：只标当前类型。 */
export function markAllArgs(kind: NotifyTab): Record<string, unknown> {
  return kind === 'all' ? {} : { kind }
}
