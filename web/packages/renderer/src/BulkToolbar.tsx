import { useTranslation } from '@zeokeel/i18n'
import { cssVar } from '@zeokeel/ui'
import { Button, Dropdown, Flex, Typography } from 'antd'
import type { ReactNode } from 'react'

/** 选中行工具栏上的一个动作（批量修改、批量流转、批量删除、对象的自定义动作等）。 */
export interface BulkAction {
  key: string
  label: ReactNode
  onClick?: () => void
  danger?: boolean
  disabled?: boolean
  /** 有子项时渲染为下拉菜单（例如 "批量流转" 下的各个流转）。 */
  items?: ReadonlyArray<{ key: string; label: ReactNode; onClick: () => void; danger?: boolean }>
}

export interface BulkToolbarProps {
  /** 选中的行数；为 0 时不渲染。 */
  count: number
  onClear: () => void
  actions: readonly BulkAction[]
  /** 附加内容（例如超过上限的提示），放在动作之后。 */
  children?: ReactNode
}

/**
 * 选中行工具栏（第 12.3.6 节）：表格上方显示 "已选 N 条"、各批量动作与 "取消选择"。
 * 批量操作与对象的自定义动作共用这一个工具栏，动作由调用方按能力组装后传入。
 */
export function BulkToolbar({ count, onClear, actions, children }: BulkToolbarProps) {
  const { t } = useTranslation()
  if (count <= 0) return null
  return (
    <Flex
      role="toolbar"
      aria-label={t('bulk.selected', { count })}
      data-zk="bulk-toolbar"
      align="center"
      gap="small"
      wrap
      style={{
        background: cssVar('color.primaryBgSubtle'),
        borderRadius: cssVar('radius.card'),
        padding: `${cssVar('space.2')} ${cssVar('space.3')}`,
      }}
    >
      <Typography.Text strong data-bulk-count style={{ fontVariantNumeric: 'tabular-nums' }}>
        {t('bulk.selected', { count })}
      </Typography.Text>
      {actions.map((a) =>
        a.items ? (
          <Dropdown
            key={a.key}
            trigger={['click']}
            disabled={a.disabled}
            menu={{
              items: a.items.map((i) => ({ key: i.key, label: i.label, danger: i.danger })),
              onClick: ({ key }) => a.items?.find((i) => i.key === key)?.onClick(),
            }}
          >
            <Button size="small" data-bulk-action={a.key} disabled={a.disabled}>
              {a.label}
            </Button>
          </Dropdown>
        ) : (
          <Button
            key={a.key}
            size="small"
            danger={a.danger}
            disabled={a.disabled}
            data-bulk-action={a.key}
            onClick={a.onClick}
          >
            {a.label}
          </Button>
        ),
      )}
      {children}
      <Button size="small" type="link" data-action="bulk-clear" onClick={onClear}>
        {t('bulk.clear')}
      </Button>
    </Flex>
  )
}
