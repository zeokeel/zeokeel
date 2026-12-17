// 字段改名后无法自动改写、需要手动确认的引用位置；点击定位到对应资源 YAML 视图的行。
import { Alert, Button, List, Typography } from 'antd'
import type { ManualRef } from '../references.ts'
import { useT } from './i18n.ts'

export interface ManualRefsListProps {
  refs: readonly ManualRef[]
  onLocate: (ref: ManualRef) => void
  onClose: () => void
}

export function ManualRefsList({ refs, onLocate, onClose }: ManualRefsListProps) {
  const t = useT()
  if (refs.length === 0) return null
  return (
    <Alert
      type="warning"
      showIcon
      closable={{ onClose }}
      style={{ marginBottom: 12 }}
      title={t('designer.manualRefs.title')}
      description={
        <List
          size="small"
          dataSource={[...refs]}
          rowKey={(r) => `${r.resource}${r.path}`}
          renderItem={(r) => (
            <List.Item
              actions={[
                <Button key="locate" size="small" type="link" data-action="locate" onClick={() => onLocate(r)}>
                  {t('designer.manualRefs.locate', { line: r.line })}
                </Button>,
              ]}
            >
              <Typography.Text strong>{r.resource}</Typography.Text>
              <Typography.Text type="secondary" style={{ marginInline: 8 }}>
                {r.path}
              </Typography.Text>
              <Typography.Text code>{r.snippet}</Typography.Text>
            </List.Item>
          )}
        />
      }
    />
  )
}
