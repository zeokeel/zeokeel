import { createColumnHelper, tableFeatures, useTable } from '@tanstack/react-table'
import { useTranslation } from '@zeokeel/i18n'
import { EmptyState } from '@zeokeel/ui'
import { Button, Descriptions, Skeleton, Table } from 'antd'
import { useMemo } from 'react'
import { formatValue } from './format.ts'
import { detailFields, type FieldMeta, listColumns, type ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

export type Row = Record<string, unknown> & { id?: unknown }

const features = tableFeatures({})
const helper = createColumnHelper<typeof features, Row>()

export interface ObjectListViewProps {
  schema: ObjectSchema
  rows: readonly Row[]
  /** 显示的字段；默认按第 5.11 节取前 8 个可读字段。 */
  fields?: readonly FieldMeta[]
  loading?: boolean
  hasMore?: boolean
  onLoadMore?: () => void
  onOpen?: (row: Row) => void
}

const EMPTY: readonly Row[] = []

/** 只读列表：TanStack Table 9 负责行列模型，antd 6 Table 负责呈现（第 12.3.2 节）。 */
export function ObjectListView({ schema, rows, fields, loading, hasMore, onLoadMore, onOpen }: ObjectListViewProps) {
  const { t } = useTranslation()
  const fmt = useFormatOptions()
  const cols = useMemo(() => fields ?? listColumns(schema), [fields, schema])
  const columns = useMemo(
    () => helper.columns(cols.map((f) => helper.accessor((r) => r[f.name], { id: f.name, header: f.title }))),
    [cols],
  )
  const data = useMemo(() => [...(rows.length ? rows : EMPTY)], [rows])
  const table = useTable({ features, columns, data, getRowId: (r, i) => (typeof r.id === 'string' ? r.id : String(i)) })

  if (loading && rows.length === 0) return <Skeleton active paragraph={{ rows: 6 }} />

  const byName = new Map(cols.map((f) => [f.name, f]))
  const antdColumns = table.getAllLeafColumns().map((c) => ({
    key: c.id,
    title: byName.get(c.id)?.title ?? c.id,
    render: (_: unknown, row: (typeof tableRows)[number]) => {
      const f = byName.get(c.id)
      return f ? formatValue(f, row.getValue(c.id), fmt) : ''
    },
  }))
  const tableRows = table.getRowModel().rows

  return (
    <div>
      <Table
        size="middle"
        rowKey={(r) => r.id}
        columns={antdColumns}
        dataSource={tableRows}
        pagination={false}
        loading={loading}
        locale={{
          emptyText: <EmptyState size="compact" illustration="list" title={t('runtime.detail.relatedEmpty')} />,
        }}
        onRow={(r) => ({ onClick: onOpen ? () => onOpen(r.original) : undefined })}
      />
      {hasMore && (
        <div style={{ textAlign: 'center', marginTop: 16 }}>
          <Button data-action="load-more" onClick={onLoadMore} loading={loading}>
            {t('common.loadMore')}
          </Button>
        </div>
      )}
    </div>
  )
}

export interface ObjectDetailViewProps {
  schema: ObjectSchema
  record: Row
  fields?: readonly FieldMeta[]
}

/** 只读详情：字段区（第 12.3.2 节 View(detail)；M1 只有字段区）。 */
export function ObjectDetailView({ schema, record, fields }: ObjectDetailViewProps) {
  const fmt = useFormatOptions()
  const list = fields ?? detailFields(schema)
  return (
    <Descriptions
      bordered
      column={2}
      items={list.map((f) => ({ key: f.name, label: f.title, children: formatValue(f, record[f.name], fmt) }))}
    />
  )
}
