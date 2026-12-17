import { isEmptyValue } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, hairline, tokens } from '@zeokeel/ui'
import { Button, Card, Flex, Typography } from 'antd'
import { useState } from 'react'
import { formatValue } from './format.ts'
import { groupByColumn } from './kanban.ts'
import type { Row } from './ObjectViews.tsx'
import { type FieldMeta, fieldsOf, type ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

export interface KanbanViewProps {
  schema: ObjectSchema
  groupBy: string
  card: readonly string[]
  rows: readonly Row[]
  /** 不带 to：卡片是否可拖动；带 to：能否放到该列（存在对应流转）。 */
  canMove: (row: Row, to?: string) => boolean
  onMove: (row: Row, to: string) => void
  onOpen?: (row: Row) => void
  /** 每列先显示的卡片数，其余点 "显示更多" 逐页展开（默认 20）。 */
  pageSize?: number
}

const DEFAULT_PAGE = 20

function KanbanCard({
  row,
  fields,
  movable,
  onDragStart,
  onDragEnd,
  onOpen,
}: {
  row: Row
  fields: readonly FieldMeta[]
  movable: boolean
  onDragStart: () => void
  onDragEnd: () => void
  onOpen?: (row: Row) => void
}) {
  const fmt = useFormatOptions()
  const [head, ...rest] = fields
  const id = String(row.id)
  const text = (f: FieldMeta) => (isEmptyValue(row[f.name]) ? '' : formatValue(f, row[f.name], fmt))
  const title = head ? text(head) : ''
  return (
    <Card
      size="small"
      data-card={id}
      draggable={movable}
      hoverable
      onDragStart={onDragStart}
      onDragEnd={onDragEnd}
      onClick={() => onOpen?.(row)}
    >
      {title && (
        <Typography.Text strong style={{ display: 'block' }}>
          {title}
        </Typography.Text>
      )}
      {/* 空字段不显示标签（审计：卡片上一排 "字段：" 空行） */}
      {rest.map((f) => {
        const v = text(f)
        if (!v) return null
        return (
          <div key={f.name} data-card-field={f.name}>
            <Typography.Text type="secondary">{f.title}：</Typography.Text>
            {v}
          </div>
        )
      })}
    </Card>
  )
}

/** View(kanban)：按 enum 分列；拖动卡片调用流转能力；不存在对应流转的列禁止放置（第 12.3.2 节）。 */
export function KanbanView({
  schema,
  groupBy,
  card,
  rows,
  canMove,
  onMove,
  onOpen,
  pageSize = DEFAULT_PAGE,
}: KanbanViewProps) {
  const { t } = useTranslation()
  const fields = fieldsOf(schema)
  const group = fields.find((f) => f.name === groupBy)
  const cardFields = card.map((n) => fields.find((f) => f.name === n)).filter((f) => f !== undefined)
  const columns = group?.options ?? []
  const grouped = groupByColumn(
    rows,
    groupBy,
    columns.map((c) => c.value),
  )
  const [dragging, setDragging] = useState<Row | null>(null)
  const [shown, setShown] = useState<Record<string, number>>({})

  return (
    <Flex gap={tokens.space[3]} style={{ overflowX: 'auto', alignItems: 'flex-start' }}>
      {columns.map((col) => {
        const droppable = dragging !== null && canMove(dragging, col.value)
        const all = grouped.get(col.value) ?? []
        const limit = shown[col.value] ?? pageSize
        const visible = all.slice(0, limit)
        const left = all.length - visible.length
        return (
          <section
            key={col.value}
            data-column={col.value}
            aria-label={col.title}
            style={{
              minWidth: 260,
              width: 280,
              flex: 'none',
              background: droppable ? cssVar('color.primaryBgSubtle') : cssVar('color.bgSider'),
              border: hairline(cssVar('color.split')),
              padding: tokens.space[2],
              borderRadius: tokens.radius.card,
            }}
            onDragOver={(e) => {
              if (droppable) e.preventDefault()
            }}
            onDrop={(e) => {
              e.preventDefault()
              if (dragging && droppable) onMove(dragging, col.value)
              setDragging(null)
            }}
          >
            <Flex
              justify="space-between"
              align="center"
              style={{ paddingInline: tokens.space[1], marginBottom: tokens.space[2] }}
            >
              <Typography.Text strong>{col.title}</Typography.Text>
              <Typography.Text type="secondary" data-column-count>
                {all.length}
              </Typography.Text>
            </Flex>
            {/* 列内滚动：一列很多卡片时页面不被拉长 */}
            <Flex vertical gap={tokens.space[2]} style={{ maxHeight: '70vh', overflowY: 'auto' }}>
              {/* 空列：一个简洁的虚线占位（也是拖放目标），不逐列重复文字（ADR-140） */}
              {all.length === 0 && (
                <div
                  data-zk="kanban-column-empty"
                  role="note"
                  aria-label={t('runtime.kanban.columnEmpty')}
                  style={{
                    minHeight: 64,
                    border: `1px dashed ${cssVar('color.border')}`,
                    borderRadius: tokens.radius.control,
                  }}
                />
              )}
              {visible.map((r) => (
                <KanbanCard
                  key={String(r.id)}
                  row={r}
                  fields={cardFields}
                  movable={canMove(r)}
                  onDragStart={() => setDragging(r)}
                  onDragEnd={() => setDragging(null)}
                  {...(onOpen ? { onOpen } : {})}
                />
              ))}
              {left > 0 && (
                <Button
                  type="link"
                  data-action="kanban-more"
                  onClick={() => setShown((s) => ({ ...s, [col.value]: limit + pageSize }))}
                >
                  {t('runtime.kanban.showMore', { count: left })}
                </Button>
              )}
            </Flex>
          </section>
        )
      })}
    </Flex>
  )
}
