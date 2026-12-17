import { useInfiniteQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useDepartmentNames, useUserNames } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, formatCount, formatMoney, StatusTag, tokens, useMediaQuery } from '@zeokeel/ui'
import { Button, Card, Input, Radio, Segmented, Select, Skeleton, Table, Typography } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { useDateTime } from '../../shared/datetime.ts'
import { DepartmentSelect, UserSearchSelect } from '../../shared/pickers.tsx'
import { usageTaskLink } from '../../shared/usageLogic.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { useSummary } from './aiAdminQueries.ts'
import {
  BILLING_RANGES,
  type BillingExportOutput,
  type BillingUsageOutput,
  csvFilename,
  downloadCsvFile,
  purposeKey,
  type UsageItem,
} from './billingLogic.ts'
import {
  reportRange,
  type SummaryGroupBy,
  type SummaryItem,
  summaryArgs,
  USAGE_GROUPS,
  type UsageFilter,
  usageExportArgs,
  usageQueryArgs,
} from './usageReportLogic.ts'

const SUMMARY_LIMIT = 200

function Totals({ calls, input, output, cost }: { calls: number; input: number; output: number; cost: string }) {
  const { t } = useTranslation()
  const cell = (zk: string, label: string, value: string) => (
    <div data-zk={zk}>
      <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{label}</div>
      <div className="zk-tabular" style={{ fontWeight: tokens.font.weight.semibold, color: cssVar('color.text') }}>
        {value}
      </div>
    </div>
  )
  return (
    <div
      data-zk="billing-usage-totals"
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        gap: tokens.space[6],
        padding: tokens.space[3],
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgLayout'),
      }}
    >
      {cell('billing-usage-cost', t('billingView.totals.cost'), cost)}
      {cell('billing-usage-calls', t('billingView.totals.calls'), formatCount(calls))}
      {cell('billing-usage-input', t('billingView.totals.input'), formatCount(input))}
      {cell('billing-usage-output', t('billingView.totals.output'), formatCount(output))}
    </div>
  )
}

/** 计费页「用量」页签：筛选（写入 URL）+ 明细 / 分组 + 按当前筛选导出（ADR-210/211）。 */
export function BillingUsageTab({
  filter,
  onFilter,
  canExport,
  scopeDepts,
}: {
  filter: UsageFilter
  onFilter: (f: UsageFilter) => void
  canExport: boolean
  scopeDepts?: ReadonlySet<string> | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const dt = useDateTime()
  const narrow = useMediaQuery(`(max-width: ${tokens.breakpoint.narrow - 1}px)`, false)
  const { run, message } = useAction()
  const [exporting, setExporting] = useState(false)
  // 固定时间窗口：筛选变化或刷新时更新；翻页复用同一窗口
  const [baseNow, setBaseNow] = useState(() => Date.now())
  const range = useMemo(() => reportRange(filter.range, baseNow), [filter.range, baseNow])
  const set = (patch: Partial<UsageFilter>) => {
    const next: UsageFilter = { ...filter, ...patch }
    for (const k of Object.keys(patch) as Array<keyof UsageFilter>) if (patch[k] === undefined) delete next[k]
    setBaseNow(Date.now())
    onFilter(next)
  }
  const detail = filter.group === 'detail'
  const groupBy = (detail ? 'user' : filter.group) as SummaryGroupBy
  // 合计总是来自聚合能力（全量），不再是「已加载明细之和」
  const summaryQ = useSummary(summaryArgs(filter, range, groupBy, SUMMARY_LIMIT), true)
  const detailQ = useInfiniteQuery({
    queryKey: ['platform.billing.usage.query', 'admin', filter, range],
    enabled: detail,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<BillingUsageOutput>('platform.billing.usage.query', usageQueryArgs(filter, range, pageParam), {
        signal,
      }),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const rows = useMemo(() => detailQ.data?.pages.flatMap((p) => p.items) ?? [], [detailQ.data])
  const deptName = useDepartmentNames()
  const userName = useUserNames([
    filter.userId,
    ...rows.map((r) => r.userId),
    ...(groupBy === 'user' ? (summaryQ.data?.items ?? []).slice(0, 100).map((i) => i.key) : []),
  ])
  const total = summaryQ.data?.totals
  const costText = total?.costs.length
    ? total.costs.map((c) => formatMoney(c.cost, c.currency)).join(' / ')
    : formatMoney(0, 'CNY')

  const exportCsv = () => {
    setExporting(true)
    void run(async () => {
      try {
        const out = await client.call<BillingExportOutput>(
          'platform.billing.usage.export',
          usageExportArgs(filter, range),
          idem(),
        )
        downloadCsvFile(csvFilename(range), out.csv)
        void message.success(t('billing.export.exported', { rows: out.rows }))
      } finally {
        setExporting(false)
      }
    })
  }

  // 应用：按名称选择与显示（ADR-218）；已删除或不可见的应用显示原标识
  const apps = useApps()
  const appNames = new Map((apps.data ?? []).map((a) => [a.key, a.name || a.key]))
  const appName = (key: string) => appNames.get(key) ?? key
  const appOptions = [
    ...(apps.data ?? []).map((a) => ({ value: a.key, label: a.name || a.key })),
    ...(filter.app && !appNames.has(filter.app) ? [{ value: filter.app, label: filter.app }] : []),
  ]

  const keyLabel = (it: SummaryItem): ReactNode => {
    switch (groupBy) {
      case 'user':
        return it.key ? (
          <Link to={`/admin/models/billing?tab=usage&user=${encodeURIComponent(it.key)}`}>{userName(it.key)}</Link>
        ) : (
          '—'
        )
      case 'department':
        return it.key ? (
          <Link to={`/admin/models/usage?dept=${encodeURIComponent(it.key)}`}>{deptName(it.key)}</Link>
        ) : (
          t('billingView.col.noDept')
        )
      case 'app':
        return it.key ? appName(it.key) : t('billingView.col.noApp')
      case 'purpose':
        return t(`billing.usage.purpose.${purposeKey(it.key)}`)
      default:
        return it.key
    }
  }

  const filters = (
    <div
      data-zk="billing-usage-filters"
      style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2], alignItems: 'center' }}
    >
      <Radio.Group
        aria-label={t('billingView.filters.range')}
        data-zk="billing-range"
        optionType="button"
        value={filter.range}
        onChange={(e) => set({ range: e.target.value })}
        options={BILLING_RANGES.map((k) => ({ value: k, label: t(`billing.usage.ranges.${k}`) }))}
      />
      <div style={{ width: narrow ? '100%' : 200 }}>
        <DepartmentSelect
          aria-label={t('billingView.filters.dept')}
          placeholder={t('billingView.filters.dept')}
          allowClear
          value={filter.departmentId ?? null}
          onChange={(v) => set({ departmentId: typeof v === 'string' ? v : undefined })}
          {...(scopeDepts ? { allowed: scopeDepts } : {})}
        />
      </div>
      <UserSearchSelect
        width={narrow ? '100%' : 180}
        aria-label={t('billingView.filters.user')}
        placeholder={t('billingView.filters.user')}
        value={filter.userId ?? null}
        {...(filter.userId ? { initialLabel: userName(filter.userId) } : {})}
        onChange={(v) => set({ userId: v })}
      />
      <Select
        allowClear
        aria-label={t('billingView.filters.purpose')}
        placeholder={t('billingView.filters.purpose')}
        style={{ width: narrow ? '100%' : 140 }}
        value={filter.purpose}
        onChange={(v) => set({ purpose: v })}
        options={(['build', 'data', 'personal', 'skill', 'routine', 'web_search'] as const).map((p) => ({
          value: p,
          label: t(`billing.usage.purpose.${p}`),
        }))}
      />
      <Input.Search
        allowClear
        aria-label={t('billingView.filters.model')}
        placeholder={t('billingView.filters.modelPlaceholder')}
        style={{ width: narrow ? '100%' : 160 }}
        defaultValue={filter.modelId}
        onSearch={(v) => set({ modelId: v.trim() || undefined })}
      />
      <Select
        allowClear
        data-zk="billing-app-filter"
        aria-label={t('billingView.filters.app')}
        placeholder={t('billingView.filters.appPlaceholder')}
        style={{ width: narrow ? '100%' : 180 }}
        value={filter.app}
        onChange={(v?: string) => set({ app: v || undefined })}
        showSearch={{ optionFilterProp: 'label' }}
        loading={apps.isPending}
        options={appOptions}
      />
      {(filter.userId || filter.departmentId || filter.modelId || filter.purpose || filter.app) && (
        <Button
          type="link"
          data-action="billing-usage-clear"
          onClick={() => {
            setBaseNow(Date.now())
            onFilter({ range: filter.range, group: filter.group })
          }}
        >
          {t('billingView.filters.clear')}
        </Button>
      )}
    </div>
  )

  return (
    <Card data-zk="billing-usage">
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
        {filters}
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2], justifyContent: 'space-between' }}>
          <div style={{ overflowX: 'auto', maxWidth: '100%' }}>
            <Segmented
              aria-label={t('billingView.filters.group')}
              data-zk="billing-usage-group"
              value={filter.group}
              onChange={(v) => set({ group: v as UsageFilter['group'] })}
              options={USAGE_GROUPS.map((g) => ({ value: g, label: t(`billingView.groups.${g}`) }))}
            />
          </div>
          {canExport && (
            <Button
              data-action="billing-export"
              loading={exporting}
              onClick={exportCsv}
              title={t('billing.export.hint')}
            >
              {t('billing.export.button')}
            </Button>
          )}
        </div>
        {summaryQ.isPending ? (
          <Skeleton active title={false} paragraph={{ rows: 1 }} />
        ) : summaryQ.isError ? (
          <ErrorState error={summaryQ.error} onRetry={() => void summaryQ.refetch()} />
        ) : (
          <Totals
            calls={total?.calls ?? 0}
            input={total?.inputTokens ?? 0}
            output={total?.outputTokens ?? 0}
            cost={costText}
          />
        )}
        {detail ? (
          detailQ.isPending ? (
            <Skeleton active paragraph={{ rows: 5 }} />
          ) : detailQ.isError && !detailQ.data ? (
            <ErrorState error={detailQ.error} onRetry={() => void detailQ.refetch()} />
          ) : rows.length === 0 ? (
            <EmptyState
              illustration="inbox"
              title={t('billing.usage.emptyTitle')}
              description={t('billing.usage.emptyHint')}
            />
          ) : (
            <>
              <Table<UsageItem>
                rowKey="id"
                size="middle"
                dataSource={rows}
                pagination={false}
                scroll={narrow ? undefined : { x: 980 }}
                columns={[
                  { title: t('billing.usage.col.at'), key: 'at', render: (_: unknown, r) => dt(r.at) },
                  {
                    title: t('billingView.col.user'),
                    key: 'user',
                    render: (_: unknown, r) => (
                      <Link
                        to={`/admin/models/billing?tab=usage&user=${encodeURIComponent(r.userId)}`}
                        data-zk="usage-user"
                      >
                        {userName(r.userId)}
                      </Link>
                    ),
                  },
                  ...(narrow
                    ? []
                    : [
                        {
                          title: t('billingView.col.dept'),
                          key: 'dept',
                          render: (_: unknown, r: UsageItem) =>
                            r.departmentId ? (
                              <span data-zk="usage-dept">{deptName(r.departmentId)}</span>
                            ) : (
                              t('billingView.col.noDept')
                            ),
                        },
                        {
                          title: t('billing.usage.col.purpose'),
                          key: 'purpose',
                          render: (_: unknown, r: UsageItem) => {
                            const label = t(`billing.usage.purpose.${purposeKey(r.purpose)}`)
                            const link = usageTaskLink(r)
                            return link ? <Link to={link}>{label}</Link> : label
                          },
                        },
                        {
                          title: t('billingView.col.app'),
                          key: 'app',
                          render: (_: unknown, r: UsageItem) => r.app || '—',
                        },
                        {
                          title: t('billing.usage.col.model'),
                          key: 'model',
                          render: (_: unknown, r: UsageItem) => r.modelId,
                        },
                        {
                          title: t('billingView.col.tokens'),
                          key: 'tokens',
                          align: 'right' as const,
                          render: (_: unknown, r: UsageItem) => (
                            <span className="zk-tabular">
                              {formatCount(r.inputTokens)} / {formatCount(r.outputTokens)}
                            </span>
                          ),
                        },
                      ]),
                  {
                    title: t('billing.usage.col.cost'),
                    key: 'cost',
                    align: 'right',
                    render: (_: unknown, r) => (
                      <span style={{ display: 'inline-flex', gap: tokens.space[1], alignItems: 'center' }}>
                        {r.estimated && (
                          <StatusTag tone="neutral" data-zk="usage-estimated" title={t('billingView.estimated.hint')}>
                            {t('billingView.estimated.tag')}
                          </StatusTag>
                        )}
                        <span className="zk-tabular" data-zk="usage-cost">
                          {formatMoney(r.cost, r.currency)}
                        </span>
                      </span>
                    ),
                  },
                ]}
              />
              {detailQ.hasNextPage && (
                <div>
                  <Button
                    data-action="billing-usage-load-more"
                    loading={detailQ.isFetchingNextPage}
                    onClick={() => void detailQ.fetchNextPage()}
                  >
                    {t('billing.usage.loadMore')}
                  </Button>
                </div>
              )}
            </>
          )
        ) : summaryQ.data && summaryQ.data.items.length === 0 ? (
          <EmptyState
            illustration="inbox"
            title={t('billing.usage.emptyTitle')}
            description={t('billing.usage.emptyHint')}
          />
        ) : summaryQ.data ? (
          <>
            <Table<SummaryItem>
              data-zk="billing-usage-summary"
              rowKey={(r) => `${r.key}:${r.currency}`}
              size="middle"
              dataSource={summaryQ.data.items}
              pagination={summaryQ.data.items.length > 50 ? { pageSize: 50, showSizeChanger: false } : false}
              columns={[
                {
                  title: t(`billingView.groups.${groupBy}`),
                  key: 'key',
                  render: (_: unknown, r) => <span data-zk="summary-key">{keyLabel(r)}</span>,
                },
                {
                  title: t('billingView.col.calls'),
                  key: 'calls',
                  align: 'right',
                  render: (_: unknown, r) => <span className="zk-tabular">{formatCount(r.calls)}</span>,
                },
                ...(narrow
                  ? []
                  : [
                      {
                        title: t('billingView.col.tokens'),
                        key: 'tokens',
                        align: 'right' as const,
                        render: (_: unknown, r: SummaryItem) => (
                          <span className="zk-tabular">
                            {formatCount(r.inputTokens)} / {formatCount(r.outputTokens)}
                          </span>
                        ),
                      },
                    ]),
                {
                  title: t('billing.usage.col.cost'),
                  key: 'cost',
                  align: 'right',
                  render: (_: unknown, r) => (
                    <span className="zk-tabular" data-zk="summary-cost">
                      {formatMoney(r.cost, r.currency)}
                    </span>
                  ),
                },
              ]}
            />
            {summaryQ.data.truncated && (
              <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                {t('billingView.truncated', { count: SUMMARY_LIMIT })}
              </Typography.Text>
            )}
          </>
        ) : null}
      </div>
    </Card>
  )
}
