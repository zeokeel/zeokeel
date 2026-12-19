import { SettingOutlined } from '@ant-design/icons'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import type { NotificationListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { LinkButton, PageHeader, QueryState, tokens } from '@zeokeel/ui'
import { Badge, Button, Card, Space, Switch, Tabs } from 'antd'
import { useSearchParams } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { NOTIFICATION_KEY, useNotificationCount } from './keys.ts'
import { listArgs, markAllArgs, NOTIFY_KINDS, notifyKind } from './logic.ts'
import { NotificationList } from './NotificationList.tsx'

export { NOTIFICATION_KEY }

/** /me/notifications：通知中心（ADR-093）。按类型页签、只看未读、按当前类型全部已读。 */
export function NotificationPage() {
  const { t } = useTranslation()
  // 通知正文写应用名称（ADR-140）
  const apps = useApps().data
  const appName = (key: string) => apps?.find((a) => a.key === key)?.name
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const [params, setParams] = useSearchParams()
  const kind = notifyKind(params.get('kind'))
  const unreadOnly = params.get('unread') === '1'
  const set = (k: string, v: string | null) =>
    setParams(
      (s) => {
        const n = new URLSearchParams(s)
        if (v === null) n.delete(k)
        else n.set(k, v)
        return n
      },
      { replace: true },
    )
  const count = useNotificationCount()
  const q = useInfiniteQuery({
    queryKey: [NOTIFICATION_KEY, 'page', kind, unreadOnly],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<NotificationListOutput>('platform.notification.list', listArgs(kind, unreadOnly, pageParam), {
        signal,
      }),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const refresh = () => qc.invalidateQueries({ queryKey: [NOTIFICATION_KEY] })
  const markOne = (id: string) =>
    void run(async () => {
      await client.call('platform.notification.mark_read', { ids: [id] }, idem())
      await refresh()
    })
  const markAll = () =>
    void run(async () => {
      await client.call('platform.notification.mark_all_read', markAllArgs(kind), idem())
      await refresh()
    })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  const unreadOf = (k: string) =>
    k === 'all' ? (count.data?.unread ?? 0) : (count.data?.byKind[k as keyof typeof count.data.byKind] ?? 0)
  const unread = unreadOf(kind)
  // 标题在卡片外（PageHeader，ADR-137）：与其它页面一致
  return (
    <>
      <PageHeader
        title={t('notification.title')}
        actions={
          <Space wrap>
            {/* 开关内文字会同时渲染选中与未选中两份，读屏与复制时重复；改为开关旁的标签 */}
            <Space size="small">
              <Switch
                id="notification-unread-only"
                size="small"
                checked={unreadOnly}
                onChange={(v) => set('unread', v ? '1' : null)}
              />
              <label htmlFor="notification-unread-only">{t('notification.unreadOnly')}</label>
            </Space>
            <Button onClick={markAll} disabled={unread === 0} loading={busy} data-action="mark-all-read">
              {t('notifyCenter.markAllRead')}
            </Button>
            <LinkButton to="/me/notification-settings" icon={<SettingOutlined aria-hidden="true" />}>
              {t('notifyCenter.settings')}
            </LinkButton>
          </Space>
        }
      />
      <Card>
        <Tabs
          activeKey={kind}
          onChange={(k) => set('kind', k === 'all' ? null : k)}
          items={NOTIFY_KINDS.map((k) => {
            const n = unreadOf(k)
            return {
              key: k,
              label: (
                <span data-kind={k}>
                  {k === 'all' ? t('notifyCenter.all') : t(`notification.kind.${k}`)}
                  {n > 0 && <Badge count={n} size="small" style={{ marginInlineStart: tokens.space[2] }} />}
                </span>
              ),
            }
          })}
        />
        {/* 出错时只显示错误与重试，不同时显示 "暂时没有通知"（ADR-130）；空列表由 NotificationList 显示 */}
        <QueryState query={q} isEmpty={false} empty={null}>
          <NotificationList items={items} unreadOnly={unreadOnly} onMarkRead={markOne} appName={appName} />
        </QueryState>
        {q.hasNextPage && (
          <div style={{ textAlign: 'center', marginTop: tokens.space[4] }}>
            <Button onClick={() => void q.fetchNextPage()} loading={q.isFetchingNextPage}>
              {t('common.loadMore')}
            </Button>
          </div>
        )}
      </Card>
    </>
  )
}
