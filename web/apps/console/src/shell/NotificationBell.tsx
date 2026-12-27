import { BellOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { NotificationListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, tokens } from '@zeokeel/ui'
import { Alert, Badge, Button, Popover, type PopoverProps, Skeleton } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { NOTIFICATION_KEY, NOTIFICATION_TIMEOUT_MS, useNotificationCount } from '../features/notifications/keys.ts'
import { NotificationList } from '../features/notifications/NotificationList.tsx'
import { idem } from '../shared/useAction.ts'

export const BELL_TIMEOUT_MS = NOTIFICATION_TIMEOUT_MS

/** 通知列表尚未取到时的弹层内容：加载中为骨架屏，失败或超时显示原因与 "重试"（issue #1）。 */
export function BellListState({ loading, error, onRetry }: { loading: boolean; error: unknown; onRetry: () => void }) {
  const { t } = useTranslation()
  if (error && !loading)
    return (
      <Alert
        type="warning"
        showIcon
        title={t('shell.notificationsFailed')}
        description={error instanceof Error ? error.message : undefined}
        action={
          <Button size="small" onClick={onRetry} data-action="notification-retry">
            {t('shell.notificationsRetry')}
          </Button>
        }
      />
    )
  return <Skeleton active paragraph={{ rows: 3 }} title={false} />
}

/** 通知铃（左侧栏底部，ADR-424）：未读数徽标（platform.notification.count）+ 最近 5 条（platform.notification.list）。 */
export function NotificationBell({
  placement = 'bottomRight',
}: {
  placement?: NonNullable<PopoverProps['placement']>
} = {}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const count = useNotificationCount()
  // 列表只在打开弹层时加载；徽标用服务端未读数
  const q = useQuery({
    queryKey: [NOTIFICATION_KEY, 'bell'],
    enabled: open,
    retry: 1, // 偶发断线自动重试一次；仍失败时显示错误与 "重试"
    queryFn: ({ signal }) =>
      client.call<NotificationListOutput>(
        'platform.notification.list',
        { limit: 5 },
        { signal, timeoutMs: NOTIFICATION_TIMEOUT_MS },
      ),
  })
  const unread = count.data?.unread ?? q.data?.unreadCount ?? 0
  const markAll = () =>
    void client
      .call('platform.notification.mark_all_read', {}, idem())
      .then(() => qc.invalidateQueries({ queryKey: [NOTIFICATION_KEY] }))
  const content = (
    <div style={{ width: 360, maxWidth: '86vw' }}>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          paddingBottom: tokens.space[2],
          marginBottom: tokens.space[1],
          borderBottom: `solid ${cssVar('color.split')}`,
          borderBottomWidth: 1,
        }}
      >
        <span style={{ fontWeight: tokens.font.weight.semibold }}>{t('shell.notifications')}</span>
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[2] }}>
          <span style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
            {unread > 0 ? t('shell.unread', { count: unread }) : t('shell.allRead')}
          </span>
          {unread > 0 && (
            <Button size="small" type="link" onClick={markAll} data-action="mark-all-read">
              {t('notifyCenter.markAllRead')}
            </Button>
          )}
        </span>
      </div>
      {q.data ? (
        <NotificationList
          compact
          items={q.data.items}
          onOpen={() => setOpen(false)}
          onMarkRead={(id) =>
            void client
              .call('platform.notification.mark_read', { ids: [id] }, idem())
              .then(() => qc.invalidateQueries({ queryKey: [NOTIFICATION_KEY] }))
          }
        />
      ) : (
        <BellListState loading={q.isFetching} error={q.error} onRetry={() => void q.refetch()} />
      )}
      <div style={{ textAlign: 'center', paddingTop: tokens.space[2] }}>
        <Link to="/me/notifications" onClick={() => setOpen(false)}>
          {t('shell.viewAllNotifications')}
        </Link>
      </div>
    </div>
  )
  return (
    <Popover content={content} trigger="click" placement={placement} open={open} onOpenChange={setOpen} arrow={false}>
      <Button
        type="text"
        data-action="notification-bell"
        aria-label={
          unread > 0
            ? `${t('shell.notifications')}（${t('shell.unread', { count: unread })}）`
            : t('shell.notifications')
        }
        icon={
          <Badge count={unread} size="small" offset={[2, -2]}>
            <BellOutlined style={{ fontSize: tokens.font.size.md, color: cssVar('color.textSecondary') }} />
          </Badge>
        }
      />
    </Popover>
  )
}
