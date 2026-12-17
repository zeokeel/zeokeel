// 详情页的明细表格（组成关系，ADR-060，第 12.3.2 节）：只读，字段按显示格式，关联显示名称，底部合计。

import { useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { subtableColumns, subtableTotals } from '@zeokeel/jsonforms-antd'
import { usePickerSource } from '@zeokeel/ui'
import { Table, Typography } from 'antd'
import { useMemo } from 'react'
import { compositionOf } from './composition.ts'
import { formatValue } from './format.ts'
import { useLabeledRows } from './hooks.ts'
import { type FieldMeta, fieldsOf, type ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

type Rec = Record<string, unknown>

export interface LinesTableProps {
  /** 单据 schema 中的明细数组属性（withCompositions 注入）。 */
  lines: NonNullable<ObjectSchema['properties']>[string]
  rows: readonly Rec[]
}

/** 关联字段的显示名：按列批量解析（PickerSource 会合并同一时刻的请求）。 */
export function useRefTitles(fields: readonly FieldMeta[], rows: readonly Rec[]) {
  const source = usePickerSource()
  const wanted = fields
    .filter((f) => f.type === 'ref' && f.ref && !f.ref.app)
    .map((f) => ({
      field: f.name,
      object: f.ref?.object ?? '',
      ids: [...new Set(rows.map((r) => r[f.name]).filter((v): v is string => typeof v === 'string'))],
    }))
    .filter((w) => w.ids.length > 0)
  const q = useQuery({
    queryKey: ['lines-ref-titles', wanted],
    enabled: wanted.length > 0,
    staleTime: 300_000,
    retry: false,
    queryFn: async ({ signal }) => {
      const out = new Map<string, string>()
      await Promise.all(
        wanted.map(async (w) => {
          for (const o of await source.resolve('record', w.ids, { object: w.object }, signal)) {
            out.set(`${w.field}:${o.value}`, String(o.label))
          }
        }),
      )
      return out
    },
  })
  return q.data
}

/** 只读明细表格。 */
export function LinesTable({ lines, rows }: LinesTableProps) {
  const { t } = useTranslation()
  const fmt = useFormatOptions()
  const items = (lines.items ?? { type: 'object' }) as unknown as ObjectSchema
  const fields = useMemo(() => fieldsOf(items), [items])
  const labeled = useLabeledRows(rows, items)
  const titles = useRefTitles(fields, rows)
  const meta = compositionOf(lines)
  const totals = useMemo(() => {
    const cols = subtableColumns(lines as never)
    return meta?.totals?.length ? subtableTotals(cols, meta.totals, rows as Rec[]) : {}
  }, [lines, meta, rows])
  const show = (f: FieldMeta, v: unknown) => {
    if (f.type === 'ref' && typeof v === 'string') return titles?.get(`${f.name}:${v}`) ?? ''
    return formatValue(f, v, fmt)
  }
  const data = labeled.map((r, i) => ({ ...r, __key: typeof r.id === 'string' ? r.id : String(i) }))
  const numeric = (f: FieldMeta) => ['integer', 'decimal', 'money', 'percent'].includes(f.type ?? '')
  return (
    <Table<Rec & { __key: string }>
      size="small"
      rowKey="__key"
      data-lines-table
      pagination={data.length > 50 ? { pageSize: 50, showSizeChanger: false } : false}
      scroll={{ x: 'max-content' }}
      dataSource={data}
      locale={{ emptyText: t('lines.detailEmpty') }}
      columns={[
        {
          key: '__no',
          title: t('lines.no'),
          width: 56,
          align: 'center',
          render: (_, __, i) => <Typography.Text type="secondary">{i + 1}</Typography.Text>,
        },
        ...fields.map((f) => ({
          key: f.name,
          dataIndex: f.name,
          title: f.title,
          align: numeric(f) ? ('right' as const) : undefined,
          render: (v: unknown) => show(f, v),
        })),
      ]}
      summary={() =>
        Object.keys(totals).length > 0 && data.length > 0 ? (
          <Table.Summary.Row data-lines-total>
            <Table.Summary.Cell index={0} align="center">
              {t('lines.total')}
            </Table.Summary.Cell>
            {fields.map((f, i) => (
              <Table.Summary.Cell key={f.name} index={i + 1} align={numeric(f) ? 'right' : undefined}>
                {f.name in totals ? formatValue(f, totals[f.name], fmt) : null}
              </Table.Summary.Cell>
            ))}
          </Table.Summary.Row>
        ) : null
      }
    />
  )
}
