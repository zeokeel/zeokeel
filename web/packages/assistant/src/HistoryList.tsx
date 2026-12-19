import { DeleteOutlined } from '@ant-design/icons'
import type { AssistantConversationSummary } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, EmptyState, useDateTimeFormat } from '@zeokeel/ui'
import { Button, List, Popconfirm, Typography } from 'antd'

export interface HistoryListProps {
  items: AssistantConversationSummary[]
  current?: string
  onOpen: (id: string) => void
  onDelete: (id: string) => void
}

/** 会话历史。 */
export function HistoryList({ items, current, onOpen, onDelete }: HistoryListProps) {
  const { t } = useTranslation()
  const df = useDateTimeFormat()
  if (items.length === 0) return <EmptyState size="inline" illustration="inbox" title={t('assistant.noHistory')} />
  const when = (s: string) => (Number.isNaN(Date.parse(s)) ? '' : df.relative(s))
  return (
    <List
      size="small"
      dataSource={items}
      rowKey="id"
      renderItem={(c) => (
        <List.Item
          data-current={c.id === current ? 'true' : 'false'}
          role="button"
          tabIndex={0}
          aria-current={c.id === current ? 'true' : undefined}
          style={{ cursor: 'pointer', background: c.id === current ? cssVar('color.primaryBgSubtle') : undefined }}
          onClick={() => onOpen(c.id)}
          onKeyDown={(e) => {
            // 只响应列表项本身（删除按钮的回车由按钮处理）
            if (e.target !== e.currentTarget || (e.key !== 'Enter' && e.key !== ' ')) return
            e.preventDefault()
            onOpen(c.id)
          }}
          actions={[
            <Popconfirm
              key="delete"
              title={t('assistant.deleteConfirm')}
              onConfirm={(e) => {
                e?.stopPropagation()
                onDelete(c.id)
              }}
              onCancel={(e) => e?.stopPropagation()}
            >
              <Button
                type="text"
                size="small"
                icon={<DeleteOutlined />}
                aria-label={t('assistant.deleteChat')}
                onClick={(e) => e.stopPropagation()}
              />
            </Popconfirm>,
          ]}
        >
          <List.Item.Meta
            title={<Typography.Text ellipsis>{c.title || t('assistant.untitled')}</Typography.Text>}
            description={<span title={df.dateTime(c.updatedAt)}>{when(c.updatedAt)}</span>}
          />
        </List.Item>
      )}
    />
  )
}
