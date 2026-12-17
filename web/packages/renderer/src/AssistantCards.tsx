// 对话卡片（第 21.3.4 节，ADR-275、276）的数据读取与图表卡片。桌面工作台、问助理抽屉与手机端共用；
// 记录 / 列表卡片的布局由各端自己画（这里给出以员工本人身份读取的数据），图表卡片两端共用同一组件。

import { useQuery } from '@tanstack/react-query'
import {
  barOption,
  Chart,
  describeCategory,
  describeSlices,
  type EChartsCoreOption,
  lineOption,
  pieOption,
} from '@zeokeel/charts'
import { useTranslation } from '@zeokeel/i18n'
import { copyText } from '@zeokeel/ui'
import { Alert, App, Button, Skeleton, Statistic, Table, Typography, theme } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import {
  aggregateCardInput,
  type ChartTableColumn,
  cardFieldValues,
  chartInputOf,
  chartTsv,
  listCardQueryArgs,
  modelChartTable,
  type RecordCardSpec,
  recordCardSpec,
  recordCardTitle,
} from './assistantCards.ts'
import { useApiClient, useManifest } from './context.tsx'
import { categoryData, type DashboardContext, kpiText, metricTitle, slices, tableData } from './dashboard.ts'
import { useDashboardContext } from './dashboardContext.ts'
import { capabilityId } from './data.ts'
import { useLabeledRowsFrom, usePicker } from './hooks.ts'
import type { UiManifest } from './manifest.ts'
import type { ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

/** 卡片读取结果。missing = 无权读取或已删除（不显示 ID）。 */
export type CardLoad = 'loading' | 'ok' | 'missing'

export interface CardNames {
  app: string
  object: string
}

/** 应用与对象的显示名（清单本地化后的标题；未加载时为空串，界面不显示内部键）。 */
export function cardNames(m: UiManifest | undefined, object: string): CardNames {
  const o = m?.objects?.[object]
  return { app: m?.app?.title ?? '', object: (typeof o?.title === 'string' && o.title) || '' }
}

/** 卡片头的应用与对象名（读应用清单）。 */
export function useCardNames(app: string, object: string): CardNames {
  return cardNames(useManifest(app).data, object)
}

export interface RecordCardRow {
  title: string
  state?: { text: string; value: string; color?: string }
  fields: { name: string; title: string; text: string }[]
}

function stateOf(spec: RecordCardSpec, row: Record<string, unknown>, fmtText: (v: unknown) => string) {
  if (!spec.state) return undefined
  const v = row[spec.state.name]
  if (typeof v !== 'string' || v === '') return undefined
  const ui = spec.state.schema['x-zeokeel-ui']
  const colors = ui && typeof ui === 'object' ? (ui as { colors?: Record<string, string> }).colors : undefined
  return { value: v, text: fmtText(v), ...(colors?.[v] ? { color: colors[v] } : {}) }
}

function useRows(app: string, object: string, m: UiManifest | undefined, rows: Record<string, unknown>[]) {
  const client = useApiClient()
  const picker = usePicker(client, app, m)
  const schema: ObjectSchema = m?.objects?.[object]?.schema ?? { type: 'object', properties: {} }
  return useLabeledRowsFrom(picker, rows, schema)
}

function toCardRow(spec: RecordCardSpec, row: Record<string, unknown>, fmt: ReturnType<typeof useFormatOptions>) {
  const stateMeta = spec.state
  const out: RecordCardRow = {
    title: recordCardTitle(row, spec, fmt),
    fields: cardFieldValues(row, spec, fmt),
  }
  const st = stateMeta
    ? stateOf(spec, row, (v) => stateMeta.options.find((o) => o.value === v)?.title ?? String(v))
    : undefined
  if (st) out.state = st
  return out
}

/** 记录卡片的数据：以员工本人身份调 <app>.<object>.get（30 秒内同一记录共享）。 */
export function useRecordCard(app: string, object: string, recordId: string, max = 5) {
  const client = useApiClient()
  const fmt = useFormatOptions()
  const manifest = useManifest(app)
  const m = manifest.data
  const spec = useMemo(() => (m ? recordCardSpec(m, object, max) : undefined), [m, object, max])
  const q = useQuery({
    queryKey: ['chat-card-record', app, object, recordId, spec?.expand ?? []],
    enabled: !!spec,
    staleTime: 30_000,
    retry: false,
    queryFn: ({ signal }) =>
      client.call<Record<string, unknown>>(
        capabilityId(app, object, 'get'),
        { id: recordId, ...(spec && spec.expand.length > 0 ? { expand: spec.expand } : {}) },
        { signal },
      ),
  })
  const labeled = useRows(app, object, m, q.data ? [q.data] : [])
  const names = cardNames(m, object)
  const status: CardLoad =
    manifest.isError || (m && !spec) || q.isError ? 'missing' : !q.data || !spec ? 'loading' : 'ok'
  const row = status === 'ok' && spec && labeled[0] ? toCardRow(spec, labeled[0], fmt) : undefined
  return { status, names, row }
}

/** 列表卡片的数据：以员工身份按 id in [...] 重新查询前几条（按卡片中的顺序）。 */
export function useListCard(app: string, object: string, ids: readonly string[], max = 2) {
  const client = useApiClient()
  const fmt = useFormatOptions()
  const manifest = useManifest(app)
  const m = manifest.data
  const spec = useMemo(() => (m ? recordCardSpec(m, object, max) : undefined), [m, object, max])
  const q = useQuery({
    queryKey: ['chat-card-list', app, object, ids, max],
    enabled: !!spec && ids.length > 0,
    staleTime: 30_000,
    retry: false,
    queryFn: ({ signal }) =>
      client.call<{ items: Record<string, unknown>[] }>(
        capabilityId(app, object, 'query'),
        spec ? listCardQueryArgs(spec, ids) : {},
        { signal },
      ),
  })
  const ordered = useMemo(() => {
    const byId = new Map((q.data?.items ?? []).map((r) => [String(r.id ?? ''), r]))
    return ids.flatMap((id) => {
      const r = byId.get(id)
      return r ? [r] : []
    })
  }, [q.data, ids])
  const labeled = useRows(app, object, m, ordered)
  const names = cardNames(m, object)
  const status: CardLoad =
    ids.length === 0
      ? 'ok'
      : manifest.isError || (m && !spec) || q.isError
        ? 'missing'
        : !q.data || !spec
          ? 'loading'
          : 'ok'
  const rows =
    status === 'ok' && spec ? labeled.map((r) => ({ id: String(r.id ?? ''), ...toCardRow(spec, r, fmt) })) : []
  return {
    status: status === 'ok' && ids.length > 0 && rows.length === 0 ? ('missing' as CardLoad) : status,
    names,
    rows,
  }
}

// ---------- 图表卡片 ----------

/** 图表卡片数据（与 @zeokeel/api-client 的 ThreadChart 结构一致）。 */
export interface AssistantChartData {
  source: 'aggregate' | 'model'
  kind: 'metric' | 'bar' | 'line' | 'pie' | 'table'
  aggregate?: { groupBy: unknown[]; metrics: { fn: string; field?: string; as: string }[] }
  items?: Record<string, unknown>[]
  truncated?: boolean
  title?: string
  data?: { categories: string[]; series: { name: string; values: (number | null)[] }[] }
  unit?: string
  note?: string
}

export interface AssistantChartCardProps {
  chart: AssistantChartData
  /** aggregate：统计的应用与对象（按应用字段业务化）。 */
  app?: string
  object?: string
  height?: number
  /** 手机端：不提供 "复制数据"。 */
  compact?: boolean
  /** 卡片头（"应用 · 对象"或助理给的标题）由调用方渲染。 */
  header?: ReactNode
}

type Built =
  | { kind: 'chart'; option: EChartsCoreOption; description: string }
  | { kind: 'metric'; values: { title: string; text: string }[] }
  | { kind: 'empty' }

function buildAggregate(chart: AssistantChartData, ctx: DashboardContext, surface: string): Built {
  if (!chart.aggregate) return { kind: 'empty' }
  const input = aggregateCardInput(chart.aggregate)
  const items = chart.items ?? []
  if (chart.kind === 'metric') {
    const row = items[0] ?? {}
    return {
      kind: 'metric',
      values: input.metrics.map((mt) => ({ title: metricTitle(mt, ctx), text: kpiText(mt, row[mt.as], ctx) })),
    }
  }
  if (items.length === 0) return { kind: 'empty' }
  const nf = new Intl.NumberFormat(ctx.fmt.locale, { maximumFractionDigits: 2 })
  const valueFormatter = (v: number) => nf.format(v)
  const dOpts = { format: valueFormatter, locale: ctx.fmt.locale }
  if (chart.kind === 'pie') {
    const s = slices(input, items, ctx)
    const description = describeSlices(s, dOpts)
    return { kind: 'chart', description, option: pieOption(s, { surface, valueFormatter, description }) }
  }
  const d = categoryData(chartInputOf(input), items, ctx)
  const description = describeCategory(d, dOpts)
  return {
    kind: 'chart',
    description,
    option:
      chart.kind === 'line'
        ? lineOption(d, { valueFormatter, description })
        : barOption(d, { valueFormatter, description }),
  }
}

function buildModel(chart: AssistantChartData, locale: string, surface: string): Built {
  const d = chart.data
  if (!d) return { kind: 'empty' }
  const nf = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 })
  const valueFormatter = (v: number) => (chart.unit ? `${nf.format(v)} ${chart.unit}` : nf.format(v))
  const dOpts = { format: valueFormatter, locale }
  if (chart.kind === 'pie') {
    const s0 = d.series[0]
    const s = d.categories.flatMap((name, i) => {
      const v = s0?.values[i]
      return typeof v === 'number' ? [{ name, value: v }] : []
    })
    const description = describeSlices(s, dOpts)
    return { kind: 'chart', description, option: pieOption(s, { surface, valueFormatter, description }) }
  }
  const description = describeCategory(d, dOpts)
  return {
    kind: 'chart',
    description,
    option:
      chart.kind === 'line'
        ? lineOption(d, { valueFormatter, description })
        : barOption(d, { valueFormatter, description }),
  }
}

/** 图表卡片：柱状 / 折线 / 饼图 / 指标 / 表格；可切换为表格、复制数据（制表符分隔）；主题跟随明暗。 */
export function AssistantChartCard(p: AssistantChartCardProps) {
  if (p.chart.source === 'aggregate' && p.app && p.object)
    return <AggregateChart {...p} app={p.app} object={p.object} />
  return <ChartBody {...p} />
}

const EMPTY_SCHEMA: ObjectSchema = { type: 'object', properties: {} }

function AggregateChart(p: AssistantChartCardProps & { app: string; object: string }) {
  const manifest = useManifest(p.app)
  const schema = manifest.data?.objects?.[p.object]?.schema
  const ctx = useDashboardContext(schema ?? EMPTY_SCHEMA)
  if (manifest.isPending) return <ChartFrame {...p} body={<Skeleton active paragraph={{ rows: 3 }} />} />
  if (!schema) return <ChartBody {...p} unavailable />
  return <ChartBody {...p} ctx={ctx} />
}

function ChartFrame({
  header,
  body,
  toolbar,
  footer,
}: {
  header?: ReactNode
  body: ReactNode
  toolbar?: ReactNode
  footer?: ReactNode
}) {
  return (
    <div data-zk="chat-chart-body" style={{ display: 'flex', flexDirection: 'column', gap: 8, minWidth: 0 }}>
      {(header || toolbar) && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <div style={{ flex: 1, minWidth: 0 }}>{header}</div>
          {toolbar}
        </div>
      )}
      {body}
      {footer}
    </div>
  )
}

function ChartBody({
  chart,
  header,
  height = 260,
  compact,
  ctx,
  unavailable,
}: AssistantChartCardProps & { ctx?: DashboardContext; unavailable?: boolean }) {
  const { t, i18n } = useTranslation()
  const { message } = App.useApp()
  const { token } = theme.useToken()
  const locale = i18n.language
  const [asTable, setAsTable] = useState(chart.kind === 'table')
  const built: Built = useMemo(() => {
    if (unavailable) return { kind: 'empty' }
    if (chart.source === 'aggregate')
      return ctx ? buildAggregate(chart, ctx, token.colorBgContainer) : { kind: 'empty' }
    return buildModel(chart, locale, token.colorBgContainer)
  }, [chart, ctx, locale, token.colorBgContainer, unavailable])
  const table = useMemo((): { columns: ChartTableColumn[]; rows: Record<string, string>[] } => {
    if (chart.source === 'aggregate') {
      if (!ctx || !chart.aggregate) return { columns: [], rows: [] }
      return tableData(aggregateCardInput(chart.aggregate), chart.items ?? [], ctx)
    }
    if (!chart.data) return { columns: [], rows: [] }
    return modelChartTable(chart.data, {
      label: t('chatCards.chart.category'),
      locale,
      ...(chart.unit ? { unit: chart.unit } : {}),
    })
  }, [chart, ctx, locale, t])
  if (unavailable) {
    return <ChartFrame header={header} body={<Alert type="info" showIcon title={t('chatCards.chart.unavailable')} />} />
  }
  const canToggle = built.kind === 'chart' && chart.kind !== 'table'
  const toolbar = (
    <span style={{ display: 'inline-flex', gap: 4 }}>
      {canToggle && (
        <Button
          size="small"
          type="text"
          data-action="chat-chart-toggle"
          aria-pressed={asTable}
          onClick={() => setAsTable((v) => !v)}
        >
          {asTable ? t('chatCards.chart.showChart') : t('chatCards.chart.showTable')}
        </Button>
      )}
      {!compact && table.rows.length > 0 && (
        <Button
          size="small"
          type="text"
          data-action="chat-chart-copy"
          onClick={() =>
            void copyText(chartTsv(table.columns, table.rows)).then((ok) =>
              ok ? message.success(t('chatCards.chart.copied')) : message.warning(t('chatCards.chart.copyFailed')),
            )
          }
        >
          {t('chatCards.chart.copy')}
        </Button>
      )}
    </span>
  )
  let body: ReactNode
  if (built.kind === 'metric') {
    body = (
      <div data-zk="chat-chart-metric" style={{ display: 'flex', flexWrap: 'wrap', gap: 24 }}>
        {built.values.map((v) => (
          <Statistic
            key={v.title}
            title={v.title}
            value={v.text}
            formatter={() => <span className="zk-tabular">{v.text}</span>}
          />
        ))}
      </div>
    )
  } else if (built.kind === 'empty' && !(asTable && table.rows.length > 0)) {
    body = <Typography.Text type="secondary">{t('chatCards.chart.empty')}</Typography.Text>
  } else if (asTable || built.kind !== 'chart') {
    body = (
      <Table
        data-zk="chat-chart-table"
        size="small"
        pagination={false}
        scroll={{ x: true, ...(table.rows.length > 10 ? { y: 320 } : {}) }}
        dataSource={table.rows}
        columns={table.columns.map((c) => ({
          key: c.key,
          dataIndex: c.key,
          title: c.title,
          ...(c.numeric ? { align: 'right' as const } : {}),
        }))}
      />
    )
  } else {
    body = (
      <Chart
        option={built.option}
        title={chart.title ?? (typeof header === 'string' ? header : t('chatCards.chart.category'))}
        description={built.description}
        height={height}
        locale={locale}
      />
    )
  }
  const notes = [
    chart.source === 'model' ? t('chatCards.chart.byAssistant') : '',
    chart.note ?? '',
    chart.truncated ? t('chatCards.chart.truncated') : '',
  ].filter((x) => x !== '')
  return (
    <ChartFrame
      header={header}
      toolbar={toolbar}
      body={
        <div data-zk="chat-chart" data-kind={chart.kind} data-view={asTable ? 'table' : 'chart'}>
          {body}
        </div>
      }
      footer={
        notes.length > 0 ? (
          <Typography.Text type="secondary" style={{ fontSize: 12 }} data-zk="chat-chart-note">
            {notes.join(' · ')}
          </Typography.Text>
        ) : undefined
      }
    />
  )
}
