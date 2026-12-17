import { DeleteOutlined } from '@ant-design/icons'
import type { AssistantConversationSummary } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, useDateTimeFormat } from '@zeokeel/ui'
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
          style={{ cursor: 'pointer', background: c.id === current ? 'rgba(22, 119, 255, 0.08)' : undefined }}
          onClick={() => onOpen(c.id)}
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
