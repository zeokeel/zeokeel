import { useInfiniteQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, PageHeader, px, tokens } from '@zeokeel/ui'
import { Button, Card, Radio, Select, Skeleton, Space, Table, Typography } from 'antd'
import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { PageGuide } from '../../shared/PageGuide.tsx'
import {
  DEFAULT_USAGE_RANGE,
  fetchUsage,
  formatCost,
  formatTokens,
  purposeKey,
  USAGE_PURPOSES,
  USAGE_RANGE_OPTIONS,
  type UsageBreakdown,
  type UsageBreakdownRow,
  type UsageDays,
  type UsageItem,
  type UsagePurpose,
  type UsageRangeKind,
  type UsageTotals,
  usageBreakdown,
  usageQueryKey,
  usageTaskLink,
  usageTotals,
} from './usageLogic.ts'

type TFunc = ReturnType<typeof useTranslation>['t']

function rangeLabel(t: TFunc, kind: UsageRangeKind): string {
  return typeof kind === 'number' ? t(`meUsage.ranges.d${kind}`) : t(`meUsage.ranges.${kind}`)
}

/** 合计条：已加载记录数、输入/输出 tokens 与费用（明确是「已加载明细之和」）。 */
function UsageTotalsView({ totals }: { totals: UsageTotals }) {
  const { t } = useTranslation()
  const cell = (label: string, value: string, zk?: string, key?: string) => (
    <div key={key ?? zk} data-zk={zk}>
      <div
        style={{
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textSecondary'),
          lineHeight: px(tokens.font.lineHeight.xs),
        }}
      >
        {label}
      </div>
      <div
        style={{
          marginTop: tokens.space[1],
          fontSize: tokens.font.size.md,
          fontWeight: tokens.font.weight.semibold,
          color: cssVar('color.text'),
          fontVariantNumeric: 'tabular-nums',
        }}
      >
        {value}
      </div>
    </div>
  )
  return (
    <div
      data-zk="usage-totals"
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        gap: tokens.space[6],
        padding: tokens.space[4],
        borderRadius: tokens.radius.card,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        background: cssVar('color.bgLayout'),
      }}
    >
      {cell(t('meUsage.totals.records'), t('meUsage.recordsUnit', { count: totals.count }), 'usage-total-records')}
      {cell(t('meUsage.totals.input'), formatTokens(totals.inputTokens), 'usage-total-input')}
      {cell(t('meUsage.totals.output'), formatTokens(totals.outputTokens), 'usage-total-output')}
      {totals.costs.length === 0
        ? cell(t('meUsage.totals.cost'), formatCost(0, 'CNY'), 'usage-total-cost')
        : totals.costs.map((c) =>
            cell(
              t('meUsage.totals.cost'),
              formatCost(c.cost, c.currency),
              `usage-total-cost-${c.currency}`,
              c.currency,
            ),
          )}
    </div>
  )
}

function breakdownRow(t: TFunc, row: UsageBreakdownRow, kind: 'purpose' | 'model') {
  const label = kind === 'purpose' ? t(`meUsage.purpose.${purposeKey(row.key)}`) : row.key
  return (
    <div
      key={`${kind}:${row.key}`}
      data-zk={kind === 'purpose' ? 'usage-breakdown-purpose' : 'usage-breakdown-model'}
      data-key={row.key}
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'baseline',
        gap: tokens.space[2],
        padding: `${px(tokens.space[1])} 0`,
        borderTop: `solid ${cssVar('color.split')}`,
        borderTopWidth: 1,
      }}
    >
      <span
        style={{
          color: cssVar('color.text'),
          fontSize: tokens.font.size.base,
          fontFamily: kind === 'model' ? tokens.font.familyMono : undefined,
          overflowWrap: 'anywhere',
        }}
      >
        {label}
      </span>
      <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
        {t('meUsage.breakdown.rowStats', {
          count: row.count,
          input: formatTokens(row.inputTokens),
          output: formatTokens(row.outputTokens),
        })}
      </span>
      <span
        style={{
          marginInlineStart: 'auto',
          color: cssVar('color.text'),
          fontSize: tokens.font.size.xs,
          fontVariantNumeric: 'tabular-nums',
        }}
      >
        {row.costs.length === 0 ? '—' : row.costs.map((c) => formatCost(c.cost, c.currency)).join(' / ')}
      </span>
    </div>
  )
}

/** 合计区按用途 / 模型拆分（基于已加载明细；费用按币种分别汇总，不跨币种相加）。 */
export function UsageBreakdownView({ breakdown }: { breakdown: UsageBreakdown }) {
  const { t } = useTranslation()
  return (
    <div
      data-zk="usage-breakdown"
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[3],
        padding: tokens.space[4],
        borderRadius: tokens.radius.card,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        background: cssVar('color.bgContainer'),
      }}
    >
      <div>
        <div
          style={{
            color: cssVar('color.text'),
            fontSize: tokens.font.size.base,
            fontWeight: tokens.font.weight.semibold,
          }}
        >
          {t('meUsage.breakdown.title')}
        </div>
        <div style={{ marginTop: tokens.space[1], color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
          {t('meUsage.breakdown.hint')}
        </div>
      </div>
      {breakdown.byPurpose.length > 0 && (
        <div data-zk="usage-breakdown-by-purpose">
          <div
            style={{
              color: cssVar('color.textSecondary'),
              fontSize: tokens.font.size.xs,
              marginBottom: tokens.space[1],
            }}
          >
            {t('meUsage.breakdown.byPurpose')}
          </div>
          {breakdown.byPurpose.map((r) => breakdownRow(t, r, 'purpose'))}
        </div>
      )}
      {breakdown.byModel.length > 0 && (
        <div data-zk="usage-breakdown-by-model">
          <div
            style={{
              color: cssVar('color.textSecondary'),
              fontSize: tokens.font.size.xs,
              marginBottom: tokens.space[1],
            }}
          >
            {t('meUsage.breakdown.byModel')}
          </div>
          {breakdown.byModel.map((r) => breakdownRow(t, r, 'model'))}
        </div>
      )}
    </div>
  )
}

/** 用量明细表：时间 / 用途 / 模型 / 任务 / 输入 / 输出 / 费用；任务链接仅对 personal / skill 且 taskId 非空显示。 */
export function UsageTable({ items }: { items: readonly UsageItem[] }) {
  const { t } = useTranslation()
  const dt = useDateTime()
  return (
    <Table<UsageItem>
      rowKey="id"
      dataSource={[...items]}
      pagination={false}
      scroll={{ x: 860 }}
      columns={[
        {
          title: t('meUsage.col.at'),
          dataIndex: 'at',
          render: (v: string) => dt(v),
        },
        {
          title: t('meUsage.col.purpose'),
          dataIndex: 'purpose',
          render: (p: string) => t(`meUsage.purpose.${purposeKey(p)}`),
        },
        {
          title: t('meUsage.col.model'),
          dataIndex: 'modelId',
        },
        {
          title: t('meUsage.col.task'),
          key: 'task',
          width: 110,
          render: (_: unknown, it: UsageItem) => {
            const href = usageTaskLink(it)
            if (!href) {
              return <span style={{ color: cssVar('color.textTertiary') }}>—</span>
            }
            return (
              <Link
                to={href}
                data-action="usage-task-link"
                title={t('meUsage.taskHint')}
                style={{ color: cssVar('color.primary'), fontSize: tokens.font.size.xs }}
              >
                {t('meUsage.viewTask')}
              </Link>
            )
          },
        },
        {
          title: t('meUsage.col.input'),
          dataIndex: 'inputTokens',
          align: 'right',
          render: (n: number) => <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatTokens(n)}</span>,
        },
        {
          title: t('meUsage.col.output'),
          dataIndex: 'outputTokens',
          align: 'right',
          render: (n: number) => <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatTokens(n)}</span>,
        },
        {
          title: t('meUsage.col.cost'),
          key: 'cost',
          align: 'right',
          render: (_: unknown, it: UsageItem) => (
            <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatCost(it.cost, it.currency)}</span>
          ),
        },
      ]}
    />
  )
}

/**
 * /me/usage：用量明细（platform.billing.usage.query，仅本人范围，第 20.5.5 节）。
 * - 范围：今日 / 本月（本地日/月边界换算成 ISO 时刻）/ 近 7、30、90 天（默认近 30 天）；
 * - 固定窗口 baseNow：翻页/切换筛选复用同一 [from,to)，切换范围或刷新时更新；
 * - 用途 / 模型筛选（后端 purpose/modelId 入参）；合计与用途/模型拆分均基于已加载明细，多币种分别汇总；
 * - 任务链接：仅 purpose=personal|skill 且 taskId 非空 → /assistant/tasks/:taskId；
 * - 不做 CSV 导出（platform.billing.usage.export 仅 platform_admin），页内提示联系管理员。
 */
export function UsagePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const [range, setRange] = useState<UsageRangeKind>(DEFAULT_USAGE_RANGE)
  // 时间窗口：翻页/筛选期间冻结（同一 [from,to)，避免边界漂移漏记录）；切换范围或点“刷新”时更新窗口。
  const [baseNow, setBaseNow] = useState(() => Date.now())
  const [purpose, setPurpose] = useState<UsagePurpose | undefined>(undefined)
  const [modelId, setModelId] = useState<string | undefined>(undefined)
  const [knownModels, setKnownModels] = useState<string[]>([])

  const q = useInfiniteQuery({
    queryKey: usageQueryKey(range, baseNow, { purpose, modelId }),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      fetchUsage(client, {
        range,
        now: baseNow,
        cursor: pageParam,
        filters: { purpose, modelId },
        signal,
      }),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const items = useMemo(() => q.data?.pages.flatMap((p) => p.items) ?? [], [q.data])
  const totals = useMemo(() => usageTotals(items), [items])
  const breakdown = useMemo(() => usageBreakdown(items), [items])

  // 模型筛选可选值：累计已加载明细中出现过的模型（避免筛选后选项只剩当前模型而无法切换）；保留当前选中值。
  useEffect(() => {
    const seen = [...new Set(items.map((it) => it.modelId?.trim() ?? '').filter(Boolean))]
    if (seen.length === 0) return
    setKnownModels((prev) => {
      const next = [...new Set([...prev, ...seen])].sort()
      return next.length === prev.length ? prev : next
    })
  }, [items])
  const modelOptions = useMemo(
    () => [...new Set([...knownModels, ...(modelId ? [modelId] : [])])].sort(),
    [knownModels, modelId],
  )

  const refresh = () => setBaseNow(Date.now())
  const retry = () => {
    setBaseNow(Date.now())
    void q.refetch()
  }
  const changeRange = (kind: UsageRangeKind) => {
    setRange(kind)
    setBaseNow(Date.now())
  }
  const clearFilters = () => {
    setPurpose(undefined)
    setModelId(undefined)
  }
  const hasFilters = purpose !== undefined || (modelId !== undefined && modelId !== '')
  const hasMore = !!q.hasNextPage
  const errorOnly = q.isError && q.data === undefined

  return (
    <div data-zk="me-usage">
      <PageHeader title={t('meUsage.title')} description={t('meUsage.intro')} />
      <PageGuide
        text={{
          whatLabel: t('meGuide.whatLabel'),
          what: t('meGuide.usage.what'),
          todoLabel: t('meGuide.todoLabel'),
          todo: t('meGuide.usage.todo'),
        }}
        style={{ marginBottom: tokens.layout.cardGap }}
      />
      <Card>
        <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
          <div
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: tokens.space[2],
            }}
          >
            <Space wrap size={tokens.space[2]}>
              <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                {t('meUsage.range')}
              </span>
              <Radio.Group
                aria-label={t('meUsage.range')}
                data-zk="usage-range"
                value={range}
                onChange={(e) => {
                  const raw = e.target.value
                  const kind: UsageRangeKind = raw === 'today' || raw === 'month' ? raw : (Number(raw) as UsageDays)
                  changeRange(kind)
                }}
                options={USAGE_RANGE_OPTIONS.map((k) => ({ value: k, label: rangeLabel(t, k) }))}
              />
            </Space>
            <Space wrap size={tokens.space[2]}>
              <Typography.Text
                type="secondary"
                data-zk="usage-export-hint"
                style={{ fontSize: tokens.font.size.xs, maxWidth: 420 }}
              >
                {t('meUsage.exportHint')}
              </Typography.Text>
              <Button size="small" data-action="usage-refresh" loading={q.isFetching} onClick={refresh}>
                {t('ops.refresh')}
              </Button>
            </Space>
          </div>

          <div
            data-zk="usage-filters"
            style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}
          >
            <Select
              aria-label={t('meUsage.filters.purpose')}
              data-zk="usage-purpose-filter"
              value={purpose ?? ''}
              onChange={(v) => setPurpose(v ? (v as UsagePurpose) : undefined)}
              style={{ width: tokens.control.width.sm }}
              options={[
                { value: '', label: t('meUsage.filters.allPurposes') },
                ...USAGE_PURPOSES.map((p) => ({ value: p, label: t(`meUsage.purpose.${p}`) })),
              ]}
            />
            <Select
              aria-label={t('meUsage.filters.model')}
              data-zk="usage-model-filter"
              value={modelId ?? ''}
              onChange={(v) => setModelId(v ? String(v) : undefined)}
              style={{ width: tokens.control.width.md }}
              showSearch
              optionFilterProp="label"
              options={[
                { value: '', label: t('meUsage.filters.allModels') },
                ...modelOptions.map((m) => ({ value: m, label: m })),
              ]}
            />
            {hasFilters && (
              <Button size="small" data-action="usage-clear-filters" onClick={clearFilters}>
                {t('meUsage.filters.clear')}
              </Button>
            )}
          </div>

          {errorOnly ? (
            <ErrorState error={q.error} onRetry={retry} />
          ) : q.isPending ? (
            <Skeleton active paragraph={{ rows: 6 }} />
          ) : items.length === 0 ? (
            <EmptyState illustration="inbox" title={t('meUsage.emptyTitle')} description={t('meUsage.emptyHint')} />
          ) : (
            <>
              <UsageTotalsView totals={totals} />
              <UsageBreakdownView breakdown={breakdown} />
              <UsageTable items={items} />
              <Typography.Text type="secondary" data-zk="usage-task-hint" style={{ fontSize: tokens.font.size.xs }}>
                {t('meUsage.taskHint')}
              </Typography.Text>
              {hasMore && (
                <>
                  <Typography.Text
                    type="secondary"
                    data-zk="usage-partial-hint"
                    style={{ fontSize: tokens.font.size.xs }}
                  >
                    {t('meUsage.partialHint')}
                  </Typography.Text>
                  <div>
                    <Button
                      data-action="usage-load-more"
                      loading={q.isFetchingNextPage}
                      onClick={() => void q.fetchNextPage()}
                    >
                      {t('meUsage.loadMore')}
                    </Button>
                  </div>
                </>
              )}
            </>
          )}
        </Space>
      </Card>
    </div>
  )
}
