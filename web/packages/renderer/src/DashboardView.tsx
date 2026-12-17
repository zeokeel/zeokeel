// View(dashboard) 渲染（规格第 5.11 节、第 12.3.2 节）：ECharts 6；每个 widget 调用一次 <obj>.aggregate。

import { useQueries, useQuery } from '@tanstack/react-query'
import { isApiErrorCode } from '@zeokeel/api-client'
import { evaluateComputed } from '@zeokeel/cel'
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
import { EmptyState, errorText, PageHeader, type PickerSource } from '@zeokeel/ui'
import { Alert, Button, Card, Col, Row, Skeleton, Space, Statistic, Table, Tooltip, Typography, theme } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import type { AggregateInput, AggregateOutput } from './aggregate.ts'
import { useApiClient, useManifest } from './context.tsx'
import {
  type ComputedColumn,
  categoryData,
  type DashboardContext,
  dashboardLayouts,
  filterSummary,
  type JoinInput,
  joinSources,
  kpiText,
  metricValue,
  multiCategoryData,
  multiTableData,
  slices,
  sourceArgs,
  tableData,
  type WidgetSource,
  type WidgetType,
  widgetArgs,
  widgetObject,
} from './dashboard.ts'
import { dashboardContextOf, dashboardLabels, useDashboardContext } from './dashboardContext.ts'
import { capabilityId } from './data.ts'
import { useLabeledRowsFrom, usePicker } from './hooks.ts'
import { objectSchema } from './loaders.ts'
import type { UiManifest, ViewDef } from './manifest.ts'
import { PivotTable } from './PivotView.tsx'
import type { PivotSpec } from './pivot.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

/** DSL 中的一个 widget（第 5.11 节；object、pivot、sources / join / computed 为 ADR-088 新增）。 */
export interface DashboardWidget {
  type: WidgetType
  title: string
  /** 统计的对象，缺省为视图对象。 */
  object?: string
  /** 与 sources 二选一。 */
  aggregate?: unknown
  /** type: pivot 时的交叉表配置。 */
  pivot?: PivotSpec
  /** 多来源：别名 → {object, aggregate}（≤ 4）。 */
  sources?: Record<string, WidgetSource>
  /** 多来源合并所按的分组字段。 */
  join?: string
  computed?: ComputedColumn[]
}

const MAX_SOURCES = 4

const CHART_HEIGHT = 280

type Built =
  | { kind: 'chart'; option: EChartsCoreOption; description: string }
  | { kind: 'empty' }
  | { kind: 'invalid'; message: string }

function buildChart(
  type: WidgetType,
  input: AggregateInput,
  items: Record<string, unknown>[],
  ctx: DashboardContext,
  surface: string,
): Built {
  if (items.length === 0) return { kind: 'empty' }
  const nf = new Intl.NumberFormat(ctx.fmt.locale, { maximumFractionDigits: 2 })
  const valueFormatter = (v: number) => nf.format(v)
  const dOpts = { format: valueFormatter, locale: ctx.fmt.locale }
  if (type === 'pie') {
    const s = slices(input, items, ctx)
    if (s.length === 0) return { kind: 'empty' }
    const description = describeSlices(s, dOpts)
    return { kind: 'chart', description, option: pieOption(s, { surface, valueFormatter, description }) }
  }
  const d = categoryData(input, items, ctx)
  const description = describeCategory(d, dOpts)
  const option =
    type === 'line' ? lineOption(d, { valueFormatter, description }) : barOption(d, { valueFormatter, description })
  return { kind: 'chart', description, option }
}

/** 指标卡：数值等宽；值为 "—"（无法计算）时说明暂无数据（ADR-128）。 */
function MetricCard({ title, text, sources }: { title: ReactNode; text: string; sources?: number }) {
  const { t } = useTranslation()
  return (
    <Card data-widget="metric" data-sources={sources}>
      <Statistic title={title} value={text} formatter={() => <span className="zk-tabular">{text}</span>} />
      {text === '—' && <Typography.Text type="secondary">{t('dashboard.noData')}</Typography.Text>}
    </Card>
  )
}

function ErrorState({ error }: { error: unknown }) {
  const { t } = useTranslation()
  if (isApiErrorCode(error, 'unavailable')) {
    return <Alert type="info" showIcon title={t('dashboard.computing')} />
  }
  return <Alert type="error" showIcon title={errorText(t, error)} />
}

function AggregateTable({
  input,
  items,
  ctx,
}: {
  input: AggregateInput
  items: Record<string, unknown>[]
  ctx: DashboardContext
}) {
  const { columns, rows } = tableData(input, items, ctx)
  return (
    <Table
      size="small"
      pagination={false}
      scroll={{ x: true }}
      dataSource={rows}
      columns={columns.map((c) => ({
        key: c.key,
        dataIndex: c.key,
        title: c.title,
        ...(c.numeric ? { align: 'right' as const } : {}),
      }))}
    />
  )
}

export interface DashboardWidgetCardProps {
  schema: ObjectSchema
  widget: DashboardWidget
  /** View 的默认过滤（spec.filter），与 widget 的过滤合并。 */
  viewFilter?: unknown
  result?: AggregateOutput
  error?: unknown
  loading?: boolean
}

/** 一个 widget：指标卡、柱状图、折线图、饼图或表格。图表可切换为表格查看（无障碍：数据的表格版本）。 */
export function DashboardWidgetCard({ schema, widget, viewFilter, result, error, loading }: DashboardWidgetCardProps) {
  const { t, i18n } = useTranslation()
  const locale = i18n.language
  const ctx = useDashboardContext(schema)
  const { token } = theme.useToken()
  const [asTable, setAsTable] = useState(false)
  const parsed = useMemo((): { input: AggregateInput } | { message: string } => {
    try {
      return { input: widgetArgs(widget.aggregate, viewFilter) }
    } catch (e) {
      // 聚合定义本地解析失败（不是后端错误）：显示解析消息
      return { message: e instanceof Error ? e.message : String(e) }
    }
  }, [widget.aggregate, viewFilter])
  const items = result?.items ?? []
  const isChart = widget.type === 'bar' || widget.type === 'line' || widget.type === 'pie'

  let body: ReactNode
  if ('message' in parsed) {
    body = <Alert type="warning" showIcon title={t('dashboard.invalidWidget', { message: parsed.message })} />
  } else if (error) {
    body = <ErrorState error={error} />
  } else if (loading || !result) {
    body = <Skeleton active paragraph={{ rows: widget.type === 'metric' ? 1 : 4 }} />
  } else if (widget.type === 'metric') {
    const m = parsed.input.metrics[0]
    const text = m ? kpiText(m, metricValue(parsed.input, items), ctx) : '—'
    return <MetricCard title={widget.title} text={text} />
  } else if (widget.type === 'table' || (isChart && asTable)) {
    body = <AggregateTable input={parsed.input} items={items} ctx={ctx} />
  } else {
    const built = buildChart(widget.type, parsed.input, items, ctx, token.colorBgContainer)
    body =
      built.kind === 'chart' ? (
        <Chart
          option={built.option}
          title={widget.title}
          description={built.description}
          height={CHART_HEIGHT}
          locale={locale}
        />
      ) : (
        <EmptyState size="compact" illustration="list" title={t('dashboard.noDataTitle')} />
      )
  }
  const toggle =
    isChart && 'input' in parsed ? (
      <Tooltip title={asTable ? t('dashboard.showChart') : t('dashboard.showTable')}>
        <Button size="small" type="text" aria-pressed={asTable} onClick={() => setAsTable(!asTable)}>
          {asTable ? t('dashboard.showChart') : t('dashboard.showTable')}
        </Button>
      </Tooltip>
    ) : undefined
  return (
    <Card data-widget={widget.type} title={widget.title} {...(toggle ? { extra: toggle } : {})}>
      {body}
    </Card>
  )
}

/** 仪表盘栅格：每行铺满（指标卡每行至多 4 个平分，图表两两并排、落单整行，表格整行）；小屏单列。 */
export function DashboardGrid({
  widgets,
  children,
}: {
  widgets: readonly DashboardWidget[]
  children: (w: DashboardWidget, index: number) => ReactNode
}) {
  const { t } = useTranslation()
  if (widgets.length === 0) {
    return (
      <EmptyState illustration="start" title={t('dashboard.noWidgets')} description={t('dashboard.noWidgetsHint')} />
    )
  }
  const layouts = dashboardLayouts(widgets.map((w) => w.type))
  return (
    <Row gutter={[16, 16]}>
      {widgets.map((w, i) => (
        // widget 没有稳定标识，按位置作为 key（顺序由 DSL 决定）
        // biome-ignore lint/suspicious/noArrayIndexKey: widget 在 DSL 中只有位置标识
        <Col key={i} {...layouts[i]}>
          {children(w, i)}
        </Col>
      ))}
    </Row>
  )
}

function WidgetContainer({
  app,
  object,
  schema,
  widget,
  viewFilter,
  picker,
}: {
  app: string
  object: string
  schema: ObjectSchema
  widget: DashboardWidget
  viewFilter?: unknown
  picker: PickerSource | undefined
}) {
  const client = useApiClient()
  const args = useMemo(() => {
    try {
      return widgetArgs(widget.aggregate, viewFilter)
    } catch {
      return undefined
    }
  }, [widget.aggregate, viewFilter])
  const q = useQuery({
    queryKey: ['aggregate', app, object, args],
    enabled: args !== undefined,
    queryFn: ({ signal }) =>
      client.call<AggregateOutput>(capabilityId(app, object, 'aggregate'), args as unknown as Record<string, unknown>, {
        signal,
      }),
  })
  // 人员、部门分组的值是 ID（第 7.4 节），按显示名展示（ref 分组后端已带 title）
  const items = useLabeledRowsFrom(picker, q.data?.items ?? [], schema)
  return (
    <DashboardWidgetCard
      schema={schema}
      widget={widget}
      viewFilter={viewFilter}
      loading={q.isPending}
      {...(q.data ? { result: { ...q.data, items } } : {})}
      {...(q.error ? { error: q.error } : {})}
    />
  )
}

/** 按部件类型分派：单对象统计、交叉表或多来源。 */
function WidgetSwitch({
  app,
  view,
  m,
  widget,
  picker,
}: {
  app: string
  view: ViewDef
  m: UiManifest
  widget: DashboardWidget
  picker: PickerSource | undefined
}) {
  const obj = widgetObject(widget, view.spec.object)
  // 视图过滤只作用于与视图同一对象的部件（ADR-088）
  const viewFilter = obj === view.spec.object ? view.spec.filter : undefined
  if (widget.sources) return <MultiWidgetContainer app={app} view={view} m={m} widget={widget} picker={picker} />
  const schema = objectSchema(m, obj)
  if (widget.type === 'pivot') {
    return (
      <Card data-widget="pivot" title={widget.title}>
        {widget.pivot ? (
          <PivotTable
            app={app}
            object={obj}
            schema={schema}
            spec={widget.pivot}
            {...(viewFilter !== undefined ? { filter: viewFilter } : {})}
            title={widget.title}
            picker={picker}
            maxHeight={420}
          />
        ) : null}
      </Card>
    )
  }
  return (
    <WidgetContainer
      app={app}
      object={obj}
      schema={schema}
      widget={widget}
      {...(viewFilter !== undefined ? { viewFilter } : {})}
      picker={picker}
    />
  )
}

const NO_ROWS: Record<string, unknown>[] = []

/**
 * 多来源部件（sources + join + computed，ADR-088）：每个来源一次 aggregate，按 join 字段合并，
 * 计算列在前端按 CEL 求值。表格、柱状图、折线图、指标卡可用。
 */
function MultiWidgetContainer({
  app,
  view,
  m,
  widget,
  picker,
}: {
  app: string
  view: ViewDef
  m: UiManifest
  widget: DashboardWidget
  picker: PickerSource | undefined
}) {
  const { t, i18n } = useTranslation()
  const client = useApiClient()
  const fmt = useFormatOptions()
  const { token } = theme.useToken()
  const [asTable, setAsTable] = useState(false)
  const labels = dashboardLabels(t)
  const list = Object.entries(widget.sources ?? {})
    .filter(([, src]) => !!m.objects[src.object])
    .slice(0, MAX_SOURCES)
    .map(([alias, src]) => {
      let input: AggregateInput | undefined
      try {
        input = sourceArgs(src, view.spec.object, view.spec.filter)
      } catch {
        input = undefined
      }
      return { alias, src, input, schema: objectSchema(m, src.object) }
    })
  const results = useQueries({
    queries: list.map((s) => ({
      queryKey: ['aggregate', app, s.src.object, s.input],
      enabled: s.input !== undefined,
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        client.call<AggregateOutput>(
          capabilityId(app, s.src.object, 'aggregate'),
          s.input as unknown as Record<string, unknown>,
          { signal },
        ),
    })),
  })
  // 人员、部门分组按显示名合并（每个来源各自解析；来源数固定上限 4，钩子调用次数不变）
  const l0 = useLabeledRowsFrom(picker, results[0]?.data?.items ?? NO_ROWS, list[0]?.schema ?? EMPTY_SCHEMA)
  const l1 = useLabeledRowsFrom(picker, results[1]?.data?.items ?? NO_ROWS, list[1]?.schema ?? EMPTY_SCHEMA)
  const l2 = useLabeledRowsFrom(picker, results[2]?.data?.items ?? NO_ROWS, list[2]?.schema ?? EMPTY_SCHEMA)
  const l3 = useLabeledRowsFrom(picker, results[3]?.data?.items ?? NO_ROWS, list[3]?.schema ?? EMPTY_SCHEMA)
  const labeled = [l0, l1, l2, l3]
  const invalid = list.find((s) => s.input === undefined)
  const error = results.find((r) => r.error)?.error
  const pending = results.some((r) => r.isPending)
  const join = widget.join ?? ''
  const ctx0 = dashboardContextOf(list[0]?.schema ?? EMPTY_SCHEMA, fmt, labels)
  const isChart = widget.type === 'bar' || widget.type === 'line' || widget.type === 'pie'
  let body: ReactNode
  if (invalid || !join) {
    body = <Alert type="warning" showIcon title={t('dashboard.invalidWidget', { message: invalid?.alias ?? 'join' })} />
  } else if (error) {
    body = <ErrorState error={error} />
  } else if (pending) {
    body = <Skeleton active paragraph={{ rows: widget.type === 'metric' ? 1 : 4 }} />
  } else {
    const inputs: JoinInput[] = list.map((s, i) => ({
      alias: s.alias,
      input: s.input as AggregateInput,
      items: labeled[i] ?? NO_ROWS,
      ctx: dashboardContextOf(s.schema, fmt, labels),
    }))
    const joined = joinSources(inputs, join, widget.computed, evaluateComputed)
    if (joined.rows.length === 0) {
      body = <EmptyState size="compact" illustration="list" title={t('dashboard.noDataTitle')} />
    } else if (widget.type === 'metric') {
      const c = widget.computed?.[0]
      const row = joined.rows[0]
      const table = multiTableData(joined, inputs, widget.computed, join, ctx0)
      const key = c?.as ?? inputs[0]?.input.metrics[0]?.as ?? ''
      const text = row ? (table.rows[0]?.[key] ?? '—') : '—'
      return <MetricCard title={widget.title} text={text} sources={list.length} />
    } else if (widget.type === 'table' || (isChart && asTable)) {
      const { columns, rows } = multiTableData(joined, inputs, widget.computed, join, ctx0)
      body = (
        <Table
          size="small"
          pagination={false}
          scroll={{ x: true }}
          dataSource={rows}
          columns={columns.map((c) => ({
            key: c.key,
            dataIndex: c.key,
            title: c.title,
            ...(c.numeric ? { align: 'right' as const } : {}),
          }))}
        />
      )
    } else {
      const d = multiCategoryData(joined, inputs, widget.computed, ctx0)
      const nf = new Intl.NumberFormat(fmt.locale, { maximumFractionDigits: 2 })
      const valueFormatter = (v: number) => nf.format(v)
      const dOpts = { format: valueFormatter, locale: fmt.locale }
      if (widget.type === 'pie') {
        const first = d.series[0]
        const sl = d.categories
          .map((name, i) => ({ name, value: first?.values[i] ?? null }))
          .filter((x): x is { name: string; value: number } => x.value !== null)
        const description = describeSlices(sl, dOpts)
        body = (
          <Chart
            option={pieOption(sl, { surface: token.colorBgContainer, valueFormatter, description })}
            title={widget.title}
            description={description}
            height={CHART_HEIGHT}
            locale={i18n.language}
          />
        )
      } else {
        const description = describeCategory(d, dOpts)
        const option =
          widget.type === 'line'
            ? lineOption(d, { valueFormatter, description })
            : barOption(d, { valueFormatter, description })
        body = (
          <Chart
            option={option}
            title={widget.title}
            description={description}
            height={CHART_HEIGHT}
            locale={i18n.language}
          />
        )
      }
    }
  }
  const toggle = isChart ? (
    <Button size="small" type="text" aria-pressed={asTable} onClick={() => setAsTable(!asTable)}>
      {asTable ? t('dashboard.showChart') : t('dashboard.showTable')}
    </Button>
  ) : undefined
  return (
    <Card
      data-widget={widget.type}
      data-sources={list.length}
      title={widget.title}
      {...(toggle ? { extra: toggle } : {})}
    >
      {body}
    </Card>
  )
}

const EMPTY_SCHEMA: ObjectSchema = { type: 'object', properties: {} }

/** DashboardView 渲染一个 View(dashboard)：每个 widget 独立加载，一个失败不影响其他。 */
export function DashboardView({ app, view, m }: { app: string; view: ViewDef; m: UiManifest }) {
  const object = view.spec.object
  const schema = objectSchema(m, object)
  // 部件对象不可读时跳过（manifest 已按读权限裁剪，这里再兜底）
  const widgets = ((view.spec.dashboard?.widgets ?? []) as DashboardWidget[]).filter((w) =>
    w.sources ? Object.values(w.sources).some((src) => !!m.objects[src.object]) : !!m.objects[widgetObject(w, object)],
  )
  const picker = usePicker(useApiClient(), app, m)
  const { t } = useTranslation()
  const fmt = useFormatOptions()
  const fields = useMemo(() => new Map(fieldsOf(schema).map((f) => [f.name, f])), [schema])
  // 视图的过滤条件决定统计口径（如资产价值不含已报废资产），在标题下写明，避免与记录总数对不上却无解释
  const scope = filterSummary(view.spec.filter, {
    fields,
    fmt,
    op: (o) => t(`view.op.${o}`, { defaultValue: o }),
    and: t('dashboard.scopeAnd'),
    or: t('dashboard.scopeOr'),
    not: t('dashboard.scopeNot'),
  })
  return (
    <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
      <PageHeader
        title={view.title ?? m.objects[object]?.title ?? object}
        {...(scope ? { description: <span data-dashboard-scope>{t('dashboard.scope', { text: scope })}</span> } : {})}
      />
      <DashboardGrid widgets={widgets}>
        {(w) => <WidgetSwitch app={app} view={view} m={m} widget={w} picker={picker} />}
      </DashboardGrid>
    </Space>
  )
}

/** /apps/:app/views/:view 中 type = dashboard 的视图页面。 */
export function DashboardPage({ app, view }: { app: string; view: string }) {
  const { t } = useTranslation()
  const manifest = useManifest(app)
  if (manifest.error) return <Alert type="error" showIcon title={errorText(t, manifest.error)} />
  if (!manifest.data) return <Skeleton active />
  const v = manifest.data.views?.[view]
  if (v?.spec.type !== 'dashboard' || !manifest.data.objects[v.spec.object]) {
    return <Alert type="error" showIcon title={`视图不存在或无权访问：${view}`} />
  }
  return <DashboardView app={app} view={v} m={manifest.data} />
}
