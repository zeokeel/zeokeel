// View(pivot) 交叉表（规格第 12.3.2 节，ADR-088）：表头吸顶、行头固定在左侧，数字右对齐等宽，
// 单元格按数值深浅着色便于一眼看出大小；合计行列加底色；可导出 CSV。

import { useQueries } from '@tanstack/react-query'
import { isApiErrorCode } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  cssVar,
  downloadText as downloadTextFile,
  EmptyState,
  errorText,
  hairline,
  PageHeader,
  type PickerSource,
  tint,
  tokens,
} from '@zeokeel/ui'
import { Alert, Button, Card, Skeleton, Space, Typography } from 'antd'
import { type CSSProperties, type ReactNode, useMemo } from 'react'
import type { AggregateInput, AggregateMetric, AggregateOutput } from './aggregate.ts'
import { useApiClient } from './context.tsx'
import { formatMetric, toNumber } from './dashboard.ts'
import { useDashboardContext } from './dashboardContext.ts'
import { capabilityId } from './data.ts'
import { useLabeledRowsFrom, usePicker } from './hooks.ts'
import { objectSchema } from './loaders.ts'
import type { UiManifest, ViewDef } from './manifest.ts'
import {
  buildPivot,
  PIVOT_LIMIT,
  type PivotHeader,
  type PivotMatrix,
  type PivotSpec,
  pivotColumnTitle,
  pivotCsv,
  pivotQueries,
  pivotValue,
  rowSpans,
} from './pivot.ts'
import type { ObjectSchema } from './schema.ts'

/** downloadText 在浏览器中下载文本文件（不经服务端）；实现在 @zeokeel/ui（downloadText），缺省 MIME 保持 CSV。 */
export function downloadText(name: string, text: string, type = 'text/csv;charset=utf-8'): void {
  downloadTextFile(name, text, type)
}

const cellBase: CSSProperties = {
  padding: `${tokens.space[2]}px ${tokens.space[3]}px`,
  borderBottom: hairline(cssVar('color.split')),
  borderRight: hairline(cssVar('color.split')),
  fontSize: tokens.font.size.base,
  lineHeight: `${tokens.font.lineHeight.base}px`,
  whiteSpace: 'nowrap',
}
const numCell: CSSProperties = { ...cellBase, minWidth: 112, textAlign: 'right', fontVariantNumeric: 'tabular-nums' }
const headCell: CSSProperties = {
  ...cellBase,
  position: 'sticky',
  top: 0,
  zIndex: 2,
  background: cssVar('color.bgSider'),
  color: cssVar('color.textSecondary'),
  fontWeight: tokens.font.weight.medium,
  textAlign: 'left',
}
const totalBg = cssVar('color.bgSider')

interface PivotTableProps {
  app: string
  object: string
  schema: ObjectSchema
  spec: PivotSpec
  filter?: unknown
  /** 导出文件名与表格标题。 */
  title: string
  picker: PickerSource | undefined
  /** 仪表盘中内嵌时限制高度。 */
  maxHeight?: number | string
}

/** 每个指标的最大绝对值（单元格着色的基准，不含合计）。 */
function maxima(p: PivotMatrix): Map<string, number> {
  const out = new Map<string, number>()
  for (const r of p.rows) {
    for (const c of p.columns) {
      for (const m of p.metrics) {
        const n = toNumber(pivotValue(p, r, c, m.as))
        if (n !== null) out.set(m.as, Math.max(out.get(m.as) ?? 0, Math.abs(n)))
      }
    }
  }
  return out
}

export function PivotGrid({
  p,
  title,
  ctx,
  maxHeight,
}: {
  p: PivotMatrix
  title: string
  ctx: ReturnType<typeof useDashboardContext>
  maxHeight?: number | string | undefined
}) {
  const { t } = useTranslation()
  const spans = rowSpans(p)
  const max = useMemo(() => maxima(p), [p])
  const multi = p.metrics.length > 1
  const hasCols = !!p.colField
  // 行头列：吸左，宽度不定时用 left: 0 只固定第一列，第二级行头随表格滚动
  const rowHead = (level: number): CSSProperties => ({
    ...cellBase,
    background: cssVar('color.bgContainer'),
    fontWeight: tokens.font.weight.medium,
    color: cssVar('color.text'),
    textAlign: 'left',
    ...(level === 0 ? { position: 'sticky', left: 0, zIndex: 1 } : {}),
    verticalAlign: 'top',
  })
  const value = (m: AggregateMetric, v: unknown, heat: boolean, total: boolean): ReactNode => {
    if (v === undefined || v === null) {
      return (
        <td style={{ ...numCell, color: cssVar('color.textTertiary'), ...(total ? { background: totalBg } : {}) }}>
          –
        </td>
      )
    }
    const n = toNumber(v)
    const top = max.get(m.as) ?? 0
    const pct = heat && n !== null && top > 0 ? Math.round((Math.abs(n) / top) * 14) : 0
    const style: CSSProperties = {
      ...numCell,
      ...(total
        ? { background: totalBg, fontWeight: tokens.font.weight.semibold }
        : pct > 0
          ? { background: tint(cssVar('color.primary'), pct) }
          : {}),
    }
    return <td style={style}>{formatMetric(m, v, ctx)}</td>
  }
  const corner = p.rowFields.map((g, i) => (
    <th
      key={g.field}
      scope="col"
      rowSpan={hasCols && multi ? 2 : 1}
      style={{ ...headCell, ...(i === 0 ? { left: 0, zIndex: 3 } : {}) }}
    >
      {ctx.fields.get(g.field)?.title ?? g.field}
    </th>
  ))
  const totalTitle = t('pivot.total')
  return (
    <div
      data-pivot
      style={{
        overflow: 'auto',
        width: 'fit-content',
        maxWidth: '100%',
        maxHeight: maxHeight ?? '70vh',
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
      }}
    >
      <table style={{ borderCollapse: 'separate', borderSpacing: 0 }}>
        <caption style={{ position: 'absolute', width: 1, height: 1, overflow: 'hidden', clip: 'rect(0 0 0 0)' }}>
          {title}
        </caption>
        <thead>
          <tr>
            {corner}
            {p.columns.map((c) =>
              hasCols && multi ? (
                <th
                  key={c.key}
                  scope="colgroup"
                  colSpan={p.metrics.length}
                  style={{ ...headCell, textAlign: 'center' }}
                >
                  {c.labels[0]}
                </th>
              ) : (
                p.metrics.map((m) => (
                  <th key={`${c.key}:${m.as}`} scope="col" style={{ ...headCell, textAlign: 'right' }}>
                    {pivotColumnTitle(p, c, m, ctx)}
                  </th>
                ))
              ),
            )}
            {p.hasRowTotals &&
              (multi ? (
                <th scope="colgroup" colSpan={p.metrics.length} style={{ ...headCell, textAlign: 'center' }}>
                  {totalTitle}
                </th>
              ) : (
                <th scope="col" style={{ ...headCell, textAlign: 'right', color: cssVar('color.text') }}>
                  {totalTitle}
                </th>
              ))}
          </tr>
          {hasCols && multi && (
            <tr>
              {[...p.columns, ...(p.hasRowTotals ? [{ key: '__total' } as PivotHeader] : [])].map((c) =>
                p.metrics.map((m) => (
                  <th
                    key={`${c.key}:${m.as}`}
                    scope="col"
                    style={{
                      ...headCell,
                      top: tokens.font.lineHeight.base + tokens.space[2] * 2 + 1,
                      textAlign: 'right',
                    }}
                  >
                    {m.fn === 'count' && !m.field ? ctx.labels.count : (ctx.fields.get(m.field ?? '')?.title ?? m.as)}
                  </th>
                )),
              )}
            </tr>
          )}
        </thead>
        <tbody>
          {p.rows.map((r, ri) => (
            <tr key={r.key} data-row={r.labels.join(' / ')}>
              {r.labels.map((label, li) => {
                if (li === 0 && p.rowFields.length > 1) {
                  const span = spans[ri] ?? 1
                  if (span === 0) return null
                  return (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 行头级别固定
                    <th key={li} scope="rowgroup" rowSpan={span} style={rowHead(0)}>
                      {label}
                    </th>
                  )
                }
                return (
                  // biome-ignore lint/suspicious/noArrayIndexKey: 行头级别固定
                  <th key={li} scope="row" style={rowHead(p.rowFields.length > 1 ? 1 : 0)}>
                    {label}
                  </th>
                )
              })}
              {p.columns.map((c) =>
                p.metrics.map((m) => (
                  <PivotCell key={`${c.key}:${m.as}`}>{value(m, pivotValue(p, r, c, m.as), true, false)}</PivotCell>
                )),
              )}
              {p.hasRowTotals &&
                p.metrics.map((m) => (
                  <PivotCell key={`total:${m.as}`}>
                    {value(m, pivotValue(p, r, undefined, m.as), false, true)}
                  </PivotCell>
                ))}
            </tr>
          ))}
        </tbody>
        {p.hasColumnTotals && (
          <tfoot>
            <tr data-row="total">
              <th
                scope="row"
                colSpan={p.rowFields.length}
                style={{
                  ...rowHead(0),
                  background: totalBg,
                  fontWeight: tokens.font.weight.semibold,
                  position: 'sticky',
                  bottom: 0,
                  zIndex: 2,
                }}
              >
                {p.hasRowTotals || !hasCols ? t('pivot.grandTotal') : totalTitle}
              </th>
              {p.columns.map((c) =>
                p.metrics.map((m) => (
                  <PivotCell key={`${c.key}:${m.as}`}>
                    {value(m, pivotValue(p, undefined, c, m.as), false, true)}
                  </PivotCell>
                )),
              )}
              {p.hasRowTotals &&
                p.metrics.map((m) => (
                  <PivotCell key={`grand:${m.as}`}>
                    {value(m, pivotValue(p, undefined, undefined, m.as), false, true)}
                  </PivotCell>
                ))}
            </tr>
          </tfoot>
        )}
      </table>
    </div>
  )
}

/** 透传单元格（为 key 提供载体）。 */
function PivotCell({ children }: { children: ReactNode }) {
  return <>{children}</>
}

/** PivotTable 查询并渲染一个交叉表（视图页与仪表盘 pivot 部件共用）。 */
export function PivotTable({ app, object, schema, spec, filter, title, picker, maxHeight }: PivotTableProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const ctx = useDashboardContext(schema)
  const queries = useMemo(() => pivotQueries(spec, filter), [spec, filter])
  const keys = ['main', 'rowTotals', 'colTotals', 'grand'] as const
  const present = keys.filter((k) => queries[k] !== undefined)
  const results = useQueries({
    queries: present.map((k) => ({
      queryKey: ['aggregate', app, object, 'pivot', k, queries[k]],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        client.call<AggregateOutput>(
          capabilityId(app, object, 'aggregate'),
          queries[k] as AggregateInput as unknown as Record<string, unknown>,
          { signal },
        ),
    })),
  })
  const raw = (k: (typeof keys)[number]) => results[present.indexOf(k)]?.data?.items
  // 人员、部门分组按显示名展示（关联字段后端已带标题）
  const main = useLabeledRowsFrom(picker, raw('main') ?? [], schema)
  const rowTotals = useLabeledRowsFrom(picker, raw('rowTotals') ?? [], schema)
  const colTotals = useLabeledRowsFrom(picker, raw('colTotals') ?? [], schema)
  const grand = raw('grand')
  const error = results.find((r) => r.error)?.error
  const pending = results.some((r) => r.isPending)
  const matrix = useMemo(
    () =>
      pending
        ? undefined
        : buildPivot(
            spec,
            {
              main,
              ...(queries.rowTotals ? { rowTotals } : {}),
              ...(queries.colTotals ? { colTotals } : {}),
              ...(queries.grand && grand ? { grand } : {}),
            },
            ctx,
          ),
    [pending, spec, main, rowTotals, colTotals, grand, queries, ctx],
  )
  if (error) {
    if (isApiErrorCode(error, 'unavailable')) {
      return <Alert type="info" showIcon title={t('dashboard.computing')} />
    }
    return <Alert type="error" showIcon title={errorText(t, error)} />
  }
  if (!matrix) return <Skeleton active paragraph={{ rows: 6 }} />
  if (matrix.rows.length === 0) {
    return <EmptyState size="compact" illustration="list" title={t('pivot.empty')} description={t('pivot.emptyHint')} />
  }
  const notes: string[] = []
  if (matrix.truncated > 0) notes.push(t('pivot.truncated', { shown: matrix.columns.length, rest: matrix.truncated }))
  if ((raw('main')?.length ?? 0) >= PIVOT_LIMIT) notes.push(t('pivot.limited', { limit: PIVOT_LIMIT }))
  return (
    <Space orientation="vertical" size="small" style={{ width: '100%' }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <Typography.Text type="secondary" style={{ flex: 1, minWidth: 0 }}>
          {notes.join('；')}
        </Typography.Text>
        <Button
          size="small"
          data-action="pivot-export"
          onClick={() => downloadText(`${title}.csv`, pivotCsv(matrix, ctx, { total: t('pivot.total') }))}
        >
          {t('pivot.export')}
        </Button>
      </div>
      <PivotGrid p={matrix} title={title} ctx={ctx} maxHeight={maxHeight} />
    </Space>
  )
}

/** PivotView 渲染一个 View(pivot)。 */
export function PivotView({ app, view, m }: { app: string; view: ViewDef; m: UiManifest }) {
  const { t } = useTranslation()
  const object = view.spec.object
  const schema = objectSchema(m, object)
  const picker = usePicker(useApiClient(), app, m)
  const spec = view.spec.pivot
  const title = view.title ?? m.objects[object]?.title ?? object
  return (
    <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
      <PageHeader title={title} />
      <Card>
        {spec ? (
          <PivotTable
            app={app}
            object={object}
            schema={schema}
            spec={spec}
            {...(view.spec.filter !== undefined ? { filter: view.spec.filter } : {})}
            title={title}
            picker={picker}
          />
        ) : (
          <Alert type="info" showIcon title={t('view.unsupported')} />
        )}
      </Card>
    </Space>
  )
}
