import { CheckOutlined } from '@ant-design/icons'
import { inferNotificationLink, type NotificationItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, notificationText, TimeText } from '@zeokeel/ui'
import { Badge, Button, List, Space, Tag, Typography } from 'antd'
import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { notificationPath } from '../../shared/links.ts'
import './notifications.css'

export interface NotificationListProps {
  items: readonly NotificationItem[]
  onMarkRead: (id: string) => void
  compact?: boolean
  /** 当前只看未读：空状态文案相应变化。 */
  unreadOnly?: boolean
  /** 应用标识 → 应用名称：正文写应用名（ADR-140）。 */
  appName?: (key: string) => string | undefined
  /** 点开某条通知去处理处之后（如顶栏弹层借此关闭）。 */
  onOpen?: () => void
}

/**
 * 通知列表：标题与正文按纯文本显示。整行可点（ADR-428）：有去处的整行是链接，点开直达并自动标为已读；
 * 没有去处的未读项点一下标为已读；未读项另有 "标为已读" 按钮（不打开）。
 */
export function NotificationList({ items, onMarkRead, compact, unreadOnly, appName, onOpen }: NotificationListProps) {
  const { t } = useTranslation()
  if (items.length === 0)
    return (
      <EmptyState
        size="compact"
        illustration="inbox"
        title={t(unreadOnly ? 'notification.empty.unread' : 'notification.empty.all')}
        description={compact ? undefined : t('notification.empty.hint')}
      />
    )
  return (
    <List
      size={compact ? 'small' : 'default'}
      dataSource={[...items]}
      renderItem={(n) => {
        // 旧通知没有链接时按类别推断去处（ADR-245）
        const path = notificationPath(inferNotificationLink(n), n.env === 'test' ? 'test' : 'prod')
        const unread = n.readAt === null
        // 旧格式通知（内部任务名、SQL 原文）在展示层换成业务化文本（ADR-132）
        const text = notificationText(t, n, appName)
        const title = <Typography.Text strong={unread}>{text.title}</Typography.Text>
        const meta = (
          <List.Item.Meta
            avatar={<Badge dot={unread} />}
            title={
              // 标签与标题同在一个可换行的块里，标题最多两行（弹层较窄时不被挤成一字一行）
              <span className="zk-notice-title">
                <Tag>{t(`notification.kind.${n.kind}`, { defaultValue: n.kind })}</Tag>
                {title}
              </span>
            }
            description={
              <Space orientation="vertical" size={0} style={{ width: '100%' }}>
                {text.body &&
                  (compact ? (
                    // 弹层里也给一行正文：只写 "任务已完成" 看不出是哪件事
                    <Typography.Text type="secondary" className="zk-notice-body" title={text.body}>
                      {text.body}
                    </Typography.Text>
                  ) : (
                    <Typography.Text>{text.body}</Typography.Text>
                  ))}
                <Typography.Text type="secondary">
                  <TimeText value={n.createdAt} relative />
                </Typography.Text>
              </Space>
            }
          />
        )
        let row: ReactNode = <div className="zk-notice-row">{meta}</div>
        if (path) {
          row = (
            <Link
              className="zk-notice-row zk-notice-row--link"
              data-action="open-notification"
              to={path}
              onClick={() => {
                if (unread) onMarkRead(n.id)
                onOpen?.()
              }}
            >
              {meta}
            </Link>
          )
        } else if (unread) {
          row = (
            <button
              type="button"
              className="zk-notice-row zk-notice-row--link zk-notice-row--button"
              data-action="read-notification"
              onClick={() => onMarkRead(n.id)}
            >
              {meta}
            </button>
          )
        }
        return (
          <List.Item
            key={n.id}
            data-unread={unread ? 'true' : 'false'}
            actions={
              unread
                ? [
                    // 弹层较窄：只放图标（悬停与读屏仍是 "标为已读"），把宽度留给标题
                    compact ? (
                      <Button
                        key="read"
                        size="small"
                        type="text"
                        icon={<CheckOutlined aria-hidden="true" />}
                        aria-label={t('notification.markRead')}
                        title={t('notification.markRead')}
                        data-action="mark-read"
                        onClick={() => onMarkRead(n.id)}
                      />
                    ) : (
                      <Button
                        key="read"
                        size="small"
                        type="link"
                        data-action="mark-read"
                        onClick={() => onMarkRead(n.id)}
                      >
                        {t('notification.markRead')}
                      </Button>
                    ),
                  ]
                : []
            }
          >
            {row}
          </List.Item>
        )
      }}
    />
  )
}
