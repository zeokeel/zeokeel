import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  NotificationCountOutput,
  NotificationItem,
  NotificationKind,
  NotificationListOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, notificationText, TimeText } from '@zeokeel/ui'
import { Badge, Button, InfiniteScroll, List, PullToRefresh, Switch, Tabs, Tag, Toast } from 'antd-mobile'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { NOTIFICATION_KEY } from '../layout/TabLayout.tsx'
import { kindUnread, NOTIFICATION_COUNT_KEY, notificationTarget } from '../notifications/model.ts'

const KINDS: ReadonlyArray<'all' | NotificationKind> = [
  'all',
  'agent_waiting',
  'approval',
  'mention',
  'agent_task',
  'automation',
  'system',
  'sla',
]

/** /notifications：通知（platform.notification.list / mark_read / mark_all_read）。按类型筛选；整行点开直达并标为已读（ADR-428）。 */
export function NotificationsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [unreadOnly, setUnreadOnly] = useState(false)
  const [kind, setKind] = useState<'all' | NotificationKind>('all')
  const q = useInfiniteQuery({
    queryKey: [NOTIFICATION_KEY, 'mobile', kind, unreadOnly],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<NotificationListOutput>(
        'platform.notification.list',
        {
          unreadOnly,
          limit: 20,
          ...(kind !== 'all' ? { kind } : {}),
          ...(pageParam ? { cursor: pageParam } : {}),
        },
        { signal },
      ),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  // 未读数按当前类别（platform.notification.count 的 byKind）："全部已读" 只在当前类别有未读时显示
  const count = useQuery({
    queryKey: NOTIFICATION_COUNT_KEY,
    queryFn: ({ signal }) => client.call<NotificationCountOutput>('platform.notification.count', {}, { signal }),
  })
  const unread = kindUnread(count.data, kind)
  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: [NOTIFICATION_KEY] }),
      qc.invalidateQueries({ queryKey: NOTIFICATION_COUNT_KEY }),
    ])
  const markRead = async (args: Record<string, unknown>) => {
    await client.call('platform.notification.mark_read', args, idem())
    await refresh()
  }
  // 全部已读只作用于当前类型（ADR-093）
  const markAll = async () => {
    await client.call('platform.notification.mark_all_read', kind === 'all' ? {} : { kind }, idem())
    await refresh()
  }
  // 整行点开：自动标为已读并直达；只有电脑上有的页面提示去电脑处理；没有去处的只标为已读（ADR-428）
  const open = (n: NotificationItem) => {
    if (!n.readAt) void markRead({ ids: [n.id] }).catch(() => {})
    const target = notificationTarget(n)
    if (target && 'to' in target) navigate(target.to)
    else if (target) Toast.show({ content: t('mobile.notification.desktopOnly') })
  }
  return (
    <Page
      title={t('notification.title')}
      back={false}
      right={
        unread > 0 ? (
          <Button size="mini" fill="none" color="primary" onClick={() => void markAll().catch(() => {})}>
            {t('notifyCenter.markAllRead')}
          </Button>
        ) : undefined
      }
    >
      <Tabs activeKey={kind} onChange={(k) => setKind(k as 'all' | NotificationKind)}>
        {KINDS.map((k) => (
          <Tabs.Tab key={k} title={k === 'all' ? t('notifyCenter.all') : t(`notification.kind.${k}`)} />
        ))}
      </Tabs>
      <List>
        <List.Item extra={<Switch checked={unreadOnly} onChange={setUnreadOnly} />}>
          {t('notification.unreadOnly')} · {t('notification.unread', { count: unread })}
        </List.Item>
      </List>
      <PullToRefresh onRefresh={async () => void (await q.refetch())}>
        {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
        {q.isPending && <Loading />}
        {!q.isPending && !q.error && items.length === 0 && (
          <EmptyState
            size="compact"
            illustration="inbox"
            title={t(unreadOnly ? 'notification.empty.unread' : 'notification.empty.all')}
            description={t('notification.empty.hint')}
          />
        )}
        <List>
          {items.map((n) => {
            // 旧格式通知（内部任务名、SQL 原文）在展示层换成业务化文本（ADR-132）
            const text = notificationText(t, n)
            return (
              <List.Item
                key={n.id}
                onClick={() => open(n)}
                prefix={n.readAt ? undefined : <Badge content={Badge.dot} />}
                description={
                  <>
                    {text.body && <div className="m-notice-body">{text.body}</div>}
                    <TimeText value={n.createdAt} relative />
                  </>
                }
                extra={<Tag fill="outline">{t(`notification.kind.${n.kind}`, { defaultValue: n.kind })}</Tag>}
              >
                <span className={n.readAt ? undefined : 'm-unread'}>{text.title}</span>
              </List.Item>
            )
          })}
        </List>
        {items.length > 0 && (
          <InfiniteScroll
            hasMore={q.hasNextPage}
            loadMore={async () => void (await q.fetchNextPage({ throwOnError: true }))}
          >
            {q.hasNextPage ? t('common.loading') : t('mobile.noMore')}
          </InfiniteScroll>
        )}
      </PullToRefresh>
    </Page>
  )
}
