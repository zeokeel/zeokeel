import {
  inferNotificationLink,
  type NotificationCountOutput,
  type NotificationItem,
  type NotificationKind,
  pageLinkPath,
} from '@zeokeel/api-client'
import { notificationPath } from '../paths.ts'

/** 通知未读数的查询键（platform.notification.count）：底部标签徽标与通知页共用。 */
export const NOTIFICATION_COUNT_KEY = ['platform.notification.count'] as const

/** kindUnread：当前类别的未读数（all 为总数）；"全部已读" 按它决定是否显示。 */
export function kindUnread(c: NotificationCountOutput | undefined, kind: 'all' | NotificationKind): number {
  if (!c) return 0
  return kind === 'all' ? c.unread : (c.byKind[kind] ?? 0)
}

/** badgeText：徽标内容；没有未读时不显示，超过 99 显示 99+。 */
export function badgeText(n: number): number | string | undefined {
  if (n <= 0) return undefined
  return n > 99 ? '99+' : n
}

/** 通知点开的去处：手机上有的页面直达；只有电脑上有的页面（管理端、用量等）提示去电脑处理；没有去处时为 null。 */
export type NotificationTarget = { to: string } | { desktop: true } | null

/** notificationTarget：通知整行点开去哪（ADR-428）；旧通知没有链接时按类别推断（ADR-245）。 */
export function notificationTarget(
  n: Pick<NotificationItem, 'kind' | 'title' | 'link'> & { env?: NotificationItem['env'] },
): NotificationTarget {
  const link = inferNotificationLink(n)
  if (!link) return null
  const to = notificationPath(link, n.env === 'test' ? 'test' : 'prod')
  if (to) return { to }
  // 平台页面链接但手机上没有这个页面：去电脑上处理；结构不合法的链接当作没有去处
  return typeof link.page === 'string' && pageLinkPath(link) ? { desktop: true } : null
}
