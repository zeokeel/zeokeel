import { RightOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { NotificationListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useSiteBase } from '@zeokeel/renderer'
import { EmptyState, PageHeader, QueryState, tokens } from '@zeokeel/ui'
import { Button, Card, List } from 'antd'
import { Link, useParams } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { NOTIFICATION_KEY } from '../notifications/keys.ts'
import { NotificationList } from '../notifications/NotificationList.tsx'
import { useNav } from '../useNav.ts'
import { siteMeLinks } from './meLinks.ts'

/** /a/:app/notifications：本应用的通知（platform.notification.list 中 appKey 为本应用的项）。 */
export function SiteNotificationsPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const q = useQuery({
    queryKey: [NOTIFICATION_KEY, 'site', app],
    queryFn: ({ signal }) =>
      client.call<NotificationListOutput>('platform.notification.list', { limit: 100 }, { signal }),
  })
  const items = (q.data?.items ?? []).filter((n) => n.appKey === app)
  const unread = items.filter((n) => n.readAt === null).map((n) => n.id)
  const mark = (ids: string[]) =>
    void run(async () => {
      await client.call('platform.notification.mark_read', { ids }, idem())
      await qc.invalidateQueries({ queryKey: [NOTIFICATION_KEY] })
    })
  return (
    <div style={{ maxWidth: tokens.layout.contentMaxWidth }}>
      <PageHeader
        title={t('site.notifications')}
        actions={
          <Button onClick={() => mark(unread)} disabled={unread.length === 0} loading={busy}>
            {t('site.markAllRead')}
          </Button>
        }
      />
      <Card>
        {/* 加载、错误、空、内容只显示一种（ADR-130） */}
        <QueryState
          query={q}
          isEmpty={items.length === 0}
          empty={
            <EmptyState
              illustration="inbox"
              title={t('site.notificationsEmpty')}
              description={t('site.notificationsEmptyDesc')}
            />
          }
        >
          <NotificationList items={items} onMarkRead={(id) => mark([id])} />
        </QueryState>
      </Card>
    </div>
  )
}

/** /a/:app/me：个人设置入口（偏好、保存的视图、我的任务、审批委托、通知设置等；平台级设置链接到控制台 /me/*，ADR-121）。 */
export function SiteMePage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const base = useSiteBase(app)
  const links = siteMeLinks(base, useNav('me')).map((l) => ({
    key: l.key,
    title: t(l.label),
    desc: l.desc ? t(l.desc) : undefined,
    to: l.to,
  }))
  return (
    <div style={{ maxWidth: tokens.layout.formMaxWidth }}>
      <PageHeader title={t('site.me.title')} />
      <Card styles={{ body: { padding: 0 } }}>
        <List
          dataSource={links}
          renderItem={(l) => (
            <List.Item key={l.key} style={{ paddingInline: tokens.layout.cardPadding }} extra={<RightOutlined />}>
              <List.Item.Meta title={<Link to={l.to}>{l.title}</Link>} description={l.desc} />
            </List.Item>
          )}
        />
      </Card>
    </div>
  )
}
