import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { hasAbility } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { shortId, useApiClient, usePermissions, useUserNames } from '@zeokeel/renderer'
import { ConfirmButton, cssVar, EmptyState, ErrorState, px, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Drawer, Select, Skeleton, Space, Table, Tabs, Typography } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { UserSearchSelect } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { useReadiness } from './aiAdminQueries.ts'
import { NoPermission } from './NoPermission.tsx'
import { RuntimeConcurrencyCard } from './RuntimeConcurrencyCard.tsx'
import { RuntimeLimitsCard } from './RuntimeLimitsCard.tsx'
import { RuntimeMirrorsCard } from './RuntimeMirrorsCard.tsx'
import {
  fetchRuntimeDetail,
  fetchRuntimeEgress,
  fetchRuntimeList,
  formatBytes,
  formatCapacityMb,
  formatCpu,
  RUNTIME_EGRESS_KEY,
  RUNTIME_FILTER_STATES,
  RUNTIME_LIST_KEY,
  type RuntimeDetail,
  type RuntimeEventItem,
  type RuntimeGcResult,
  type RuntimeItem,
  type RuntimeListFilter,
  resetRuntime,
  runRuntimeGC,
  runtimeDetailKey,
  runtimeEndReasonKey,
  runtimeEventDetailPairs,
  runtimeEventKindKey,
  runtimeEventKindTone,
  runtimeExpiresShown,
  runtimeListKey,
  runtimeRowActions,
  runtimeStateKey,
  runtimeStateTone,
  runtimeSummary,
  runtimeUnavailableInfo,
  stopRuntime,
} from './runtimeLogic.ts'

type TFunc = ReturnType<typeof useTranslation>['t']

const EVENT_DETAIL_KEYS: readonly string[] = [
  'hostUid',
  'oldHostUid',
  'newHostUid',
  'prevState',
  'reason',
  'stage',
  'error',
  'expiredAt',
  'sessionId',
]

/** 回收/重置原因（ADR-316～318）：代码 → 业务文字；未知原因（如管理员填写的说明）原样显示。 */
const EVENT_REASONS: readonly string[] = [
  'ttl',
  'idle',
  'superseded',
  'conversation_deleted',
  'stale',
  'uid-migrate',
  'reuse-terminal',
  'expired',
]

function detailKeyLabel(t: TFunc, key: string): string {
  return EVENT_DETAIL_KEYS.includes(key) ? t(`runtime.eventDetail.${key}`) : key
}

/** 状态值业务化（prevState 等）；非状态值原样展示。 */
function detailValueLabel(t: TFunc, key: string, value: string): string {
  if (key === 'reason' && EVENT_REASONS.includes(value)) {
    return t(`runtime.eventReason.${value.replace(/-/g, '_')}`)
  }
  if (key.endsWith('State') && (RUNTIME_FILTER_STATES as readonly string[]).includes(value)) {
    return t(`runtime.state.${runtimeStateKey(value)}`)
  }
  return value
}

/** 事件时间线：业务化动作（创建/启动/停止/重置/强杀/失败/过期）、操作者显示名、detail 键值对。 */
export function RuntimeEventTimeline({
  events,
  userName,
}: {
  events: readonly RuntimeEventItem[]
  userName: (id: string | null | undefined) => string
}) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  return (
    <div data-zk="runtime-events" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      <div
        style={{
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textSecondary'),
          fontWeight: tokens.font.weight.medium,
        }}
      >
        {t('runtime.events.title')}
      </div>
      {events.length === 0 ? (
        <Typography.Text type="secondary">{t('runtime.events.empty')}</Typography.Text>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          {events.map((ev) => {
            const kind = runtimeEventKindKey(ev.kind)
            const pairs = runtimeEventDetailPairs(ev.detail)
            return (
              <div
                key={`${ev.at}:${ev.kind}:${ev.actor ?? 'system'}:${ev.detail === undefined ? '' : JSON.stringify(ev.detail)}`}
                data-zk="runtime-event"
                style={{ display: 'flex', gap: tokens.space[2], alignItems: 'flex-start' }}
              >
                <div style={{ flex: '0 0 auto' }}>
                  <StatusTag tone={runtimeEventKindTone(ev.kind)}>{t(`runtime.event.${kind}`)}</StatusTag>
                </div>
                <div style={{ minWidth: 0, flex: 1 }}>
                  <div
                    style={{
                      display: 'flex',
                      flexWrap: 'wrap',
                      gap: tokens.space[2],
                      alignItems: 'baseline',
                    }}
                  >
                    <span
                      style={{
                        fontSize: tokens.font.size.xs,
                        color: cssVar('color.textSecondary'),
                        fontVariantNumeric: 'tabular-nums',
                      }}
                    >
                      {dt(ev.at)}
                    </span>
                    <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
                      {ev.actor ? userName(ev.actor) : t('runtime.event.system')}
                    </span>
                  </div>
                  {pairs.length > 0 && (
                    <div
                      style={{
                        marginTop: tokens.space[1],
                        display: 'flex',
                        flexWrap: 'wrap',
                        gap: `${px(tokens.space[1])} ${px(tokens.space[3])}`,
                      }}
                    >
                      {pairs.map((p) => (
                        <span
                          key={p.key}
                          style={{
                            fontSize: tokens.font.size.xs,
                            color: cssVar('color.text'),
                            overflowWrap: 'anywhere',
                          }}
                        >
                          <span style={{ color: cssVar('color.textTertiary') }}>{detailKeyLabel(t, p.key)}：</span>
                          {detailValueLabel(t, p.key, p.value)}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

function InfoCell({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div style={{ flex: '1 1 28%', minWidth: 0 }}>
      <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{label}</div>
      <div
        style={{
          marginTop: tokens.space[1],
          fontSize: tokens.font.size.base,
          color: cssVar('color.text'),
          overflowWrap: 'anywhere',
        }}
      >
        {children}
      </div>
    </div>
  )
}

/** 详情抽屉内容：运行时的用户/状态/占用摘要 + 事件时间线（不执行任何操作）。 */
export function RuntimeDetailView({
  detail,
  userName,
}: {
  detail: RuntimeDetail
  userName: (id: string | null | undefined) => string
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const expired = detail.state === 'running' && Date.parse(detail.expiresAt) <= Date.now()
  return (
    <div data-zk="runtime-detail" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
        <span
          style={{
            fontSize: tokens.font.size.md,
            fontWeight: tokens.font.weight.semibold,
            color: cssVar('color.text'),
          }}
        >
          {userName(detail.userId)}
        </span>
        <StatusTag tone={runtimeStateTone(detail.state)}>
          {t(`runtime.state.${runtimeStateKey(detail.state)}`)}
        </StatusTag>
        <span
          style={{
            fontFamily: tokens.font.familyMono,
            fontSize: tokens.font.size.xs,
            color: cssVar('color.textSecondary'),
          }}
          title={detail.sessionId}
        >
          {t('runtime.detail.sessionShort', { id: shortId(detail.sessionId) })}
        </span>
        {expired && <StatusTag tone="warning">{t('runtime.list.expiredTag')}</StatusTag>}
      </div>
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          gap: tokens.space[3],
          padding: tokens.space[3],
          borderRadius: tokens.radius.control,
          border: `solid ${cssVar('color.border')}`,
          borderWidth: 1,
          background: cssVar('color.bgLayout'),
        }}
      >
        <InfoCell label={t('runtime.detail.user')}>{userName(detail.userId)}</InfoCell>
        <InfoCell label={t('runtime.detail.resources')}>
          {t('runtime.list.resources', {
            cpu: formatCpu(detail.cpuMillis),
            memory: formatCapacityMb(detail.memoryMb),
            disk: formatCapacityMb(detail.diskMb),
            pids: detail.pidsLimit,
          })}
        </InfoCell>
        <InfoCell label={t('runtime.detail.hostUid')}>
          <span style={{ fontVariantNumeric: 'tabular-nums' }}>{detail.hostUid}</span>
        </InfoCell>
        <InfoCell label={t('runtime.detail.lastActive')}>{dt(detail.lastActiveAt)}</InfoCell>
        {runtimeExpiresShown(detail) && <InfoCell label={t('runtime.detail.expires')}>{dt(detail.expiresAt)}</InfoCell>}
        <InfoCell label={t('runtime.detail.created')}>{dt(detail.createdAt)}</InfoCell>
      </div>
      <RuntimeEventTimeline events={detail.events} userName={userName} />
    </div>
  )
}

/** GC 结果提示：预览显示「预计回收」，实际回收显示「已回收」。 */
export function GcOutcome({ dryRun, result }: { dryRun: boolean; result: RuntimeGcResult }) {
  const { t } = useTranslation()
  const size = formatBytes(result.freedBytes)
  return (
    <Alert
      type={dryRun ? 'info' : 'success'}
      showIcon
      data-zk="gc-result"
      title={
        dryRun
          ? t('runtime.gc.dryResult', { deleted: result.deleted, size })
          : t('runtime.gc.doneResult', { deleted: result.deleted, size })
      }
      style={{ marginTop: tokens.space[3] }}
    />
  )
}

function SummaryCell({ statKey, label, value }: { statKey: string; label: string; value: number }) {
  return (
    <div data-zk={`runtime-summary-${statKey}`} data-count={value}>
      <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{label}</div>
      <div
        style={{
          marginTop: tokens.space[1],
          fontSize: tokens.font.size.lg,
          fontWeight: tokens.font.weight.semibold,
          color: cssVar('color.text'),
          fontVariantNumeric: 'tabular-nums',
        }}
      >
        {value}
      </div>
    </div>
  )
}

/** 运行环境状态卡（ADR-214）：可以使用 / 未开启（可选）/ 服务器环境不支持；原因原文只在技术详情。 */
export function RuntimeStatusCard({
  status,
  reason,
  hint,
  children,
}: {
  status: 'ok' | 'off' | 'unsupported'
  reason?: string | undefined
  hint?: string | undefined
  children?: ReactNode
}) {
  const { t } = useTranslation()
  const tone = status === 'ok' ? 'success' : status === 'off' ? 'neutral' : 'warning'
  return (
    <Card data-zk="runtime-status" data-status={status}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
          <StatusTag tone={tone}>{t(`runtimeView.status.${status}`)}</StatusTag>
        </div>
        <Typography.Text type="secondary">{t(`runtimeView.status.${status}Desc`)}</Typography.Text>
        {children}
        {(reason || hint) && status !== 'ok' && (
          <details data-zk="runtime-tech" style={{ fontSize: tokens.font.size.xs }}>
            <summary style={{ cursor: 'pointer', color: cssVar('color.textTertiary') }}>
              {t('runtimeView.techDetail')}
            </summary>
            {reason && (
              <div data-zk="runtime-unsupported-reason">
                {t('runtimeView.reasonLabel')}：{reason}
              </div>
            )}
            {hint && (
              <div data-zk="runtime-unsupported-hint">
                {t('runtime.unsupportedHint')}：{hint}
              </div>
            )}
          </details>
        )}
      </div>
    </Card>
  )
}

/**
 * /admin/runtime：用户隔离运行时（platform.runtime.*，第 20.2、20.2.5、20.2.6 节，仅 platform_admin）。
 * 概览 + 运行时列表（筛选/加载更多/详情抽屉）+ stop/reset（危险确认 + 428）+ GC 预览/实际回收 + 出网流量聚合。
 * runtime.* 返回 unavailable 时页顶常驻「当前环境不支持沙箱，已禁用」+ 原因/建议（显式降级，不静默失败）。
 */
export function RuntimePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const dt = useDateTime()
  const [stateFilter, setStateFilter] = useState<string>('')
  const [userFilter, setUserFilter] = useState<string | undefined>(undefined)
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [gcMode, setGcMode] = useState<'preview' | 'run' | null>(null)
  const [gcResult, setGcResult] = useState<{ dryRun: boolean; result: RuntimeGcResult } | null>(null)
  // 直访兜底：可见性只读权限集（ADR-232）；路由守卫已拦住没有 admin.runtime 的人
  const me = usePermissions()
  const platformAdmin = hasAbility(me.data, 'admin.runtime')
  const readiness = useReadiness(platformAdmin)

  const filter: RuntimeListFilter = {
    ...(userFilter ? { userId: userFilter } : {}),
    ...(stateFilter ? { state: stateFilter } : {}),
  }
  const listQ = useInfiniteQuery({
    queryKey: runtimeListKey(filter),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => fetchRuntimeList(client, filter, { cursor: pageParam, signal }),
    getNextPageParam: (last) => last.nextCursor || undefined,
    enabled: platformAdmin,
    retry: false,
  })
  const unsupported = runtimeUnavailableInfo(listQ.error)
  const egressQ = useInfiniteQuery({
    queryKey: RUNTIME_EGRESS_KEY,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => fetchRuntimeEgress(client, { cursor: pageParam, signal }),
    getNextPageParam: (last) => last.nextCursor || undefined,
    enabled: platformAdmin && unsupported === undefined && !(listQ.isError && listQ.data === undefined),
    retry: false,
  })

  const items = useMemo(() => listQ.data?.pages.flatMap((p) => p.items) ?? [], [listQ.data])
  const egressItems = useMemo(() => egressQ.data?.pages.flatMap((p) => p.items) ?? [], [egressQ.data])
  const hasMore = !!listQ.hasNextPage
  const egressHasMore = !!egressQ.hasNextPage
  const summary = runtimeSummary(items, Date.now())
  const userName = useUserNames([...items.map((i) => i.userId), ...egressItems.map((e) => e.userId)])

  const detailQ = useQuery({
    queryKey: runtimeDetailKey(selectedId ?? ''),
    enabled: platformAdmin && selectedId !== null,
    queryFn: ({ signal }) => fetchRuntimeDetail(client, selectedId ?? '', { signal }),
    retry: false,
  })
  const detailUserName = useUserNames([detailQ.data?.userId, ...(detailQ.data?.events ?? []).map((ev) => ev.actor)])

  const refreshAll = () => {
    void qc.invalidateQueries({ queryKey: RUNTIME_LIST_KEY })
    void qc.invalidateQueries({ queryKey: RUNTIME_EGRESS_KEY })
  }
  const refreshDetail = (runtimeId: string) => {
    void qc.invalidateQueries({ queryKey: runtimeDetailKey(runtimeId) })
  }

  const stopOne = (item: RuntimeItem) =>
    void run(async () => {
      await stopRuntime(client, item.id, idem())
      void message.success(t('runtime.list.stoppedMsg'))
      refreshDetail(item.id)
      await qc.invalidateQueries({ queryKey: RUNTIME_LIST_KEY })
    })
  const resetOne = (item: RuntimeItem) =>
    void run(async () => {
      await resetRuntime(client, item.id, idem())
      void message.success(t('runtime.list.resetMsg'))
      refreshDetail(item.id)
      await qc.invalidateQueries({ queryKey: RUNTIME_LIST_KEY })
    })
  const gc = (dryRun: boolean) => {
    setGcMode(dryRun ? 'preview' : 'run')
    setGcResult(null)
    void run(async () => {
      try {
        const result = await runRuntimeGC(client, dryRun, idem())
        setGcResult({ dryRun, result })
        if (!dryRun) {
          void message.success(t('runtime.gc.doneMsg'))
          await qc.invalidateQueries({ queryKey: RUNTIME_LIST_KEY })
          await qc.invalidateQueries({ queryKey: RUNTIME_EGRESS_KEY })
        }
      } finally {
        setGcMode(null)
      }
    })
  }

  const header = { title: t('runtime.title'), description: t('runtime.subtitle') }

  // 角色守卫（仅 platform_admin；第 20.2 节）：未确认身份时显示加载态，非平台管理员直访显示无权限且不调用 runtime.*。
  if (me.isPending) {
    return (
      <div data-zk="runtime-page" data-state="loading">
        <AdminPage {...header}>
          <Card>
            <Skeleton active paragraph={{ rows: 5 }} />
          </Card>
        </AdminPage>
      </div>
    )
  }
  if (me.isError) {
    return (
      <div data-zk="runtime-page" data-state="error">
        <AdminPage {...header}>
          <Card>
            <ErrorState error={me.error} onRetry={() => void me.refetch()} />
          </Card>
        </AdminPage>
      </div>
    )
  }
  if (!platformAdmin) {
    return (
      <div data-zk="runtime-page" data-state="forbidden">
        <NoPermission pageKey="runtime" zk="runtime-no-access" />
      </div>
    )
  }

  // 不可用：状态卡区分「未开启（可选）」与「服务器环境不支持」，原因原文折叠在技术详情（ADR-214）
  if (unsupported) {
    const off = readiness.data?.items.find((i) => i.key === 'runtime')?.status === 'off'
    return (
      <div data-zk="runtime-unsupported">
        <AdminPage {...header}>
          <RuntimeStatusCard status={off ? 'off' : 'unsupported'} reason={unsupported.reason} hint={unsupported.hint} />
        </AdminPage>
      </div>
    )
  }

  // 其他读取错误：区分于「不支持沙箱」，显示 ErrorState 与重试
  if (listQ.isError && listQ.data === undefined) {
    return (
      <AdminPage {...header}>
        <Card>
          <ErrorState error={listQ.error} onRetry={() => void listQ.refetch()} />
        </Card>
      </AdminPage>
    )
  }

  const activeUsers = new Set(items.filter((i) => i.state === 'running').map((i) => i.userId)).size
  const egressCard = (
    <Card data-zk="runtime-egress" title={t('runtime.egress.title')}>
      <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
        {t('runtime.egress.desc')}
      </Typography.Paragraph>
      {egressQ.isPending ? (
        <Skeleton active paragraph={{ rows: 3 }} />
      ) : egressQ.isError && egressQ.data === undefined ? (
        <ErrorState error={egressQ.error} onRetry={() => void egressQ.refetch()} />
      ) : egressItems.length === 0 ? (
        <EmptyState
          size="inline"
          illustration="inbox"
          title={t('runtime.egress.emptyTitle')}
          description={t('runtime.egress.emptyHint')}
        />
      ) : (
        <>
          <Table
            rowKey={(it) => `${it.taskId}:${it.host}:${it.port}`}
            dataSource={egressItems}
            pagination={false}
            scroll={{ x: 980 }}
            columns={[
              {
                title: t('runtime.egress.colHost'),
                key: 'host',
                render: (_: unknown, it) => (
                  <span style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}>
                    {it.host}:{it.port}
                  </span>
                ),
              },
              {
                title: t('runtime.egress.colTask'),
                key: 'task',
                render: (_: unknown, it) => (
                  <span title={it.taskId} style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}>
                    {shortId(it.taskId)}
                  </span>
                ),
              },
              {
                title: t('runtime.egress.colUser'),
                key: 'user',
                render: (_: unknown, it) => userName(it.userId),
              },
              {
                title: t('runtime.egress.colRequests'),
                dataIndex: 'requestCount',
                align: 'right',
                render: (n: number) => <span style={{ fontVariantNumeric: 'tabular-nums' }}>{n}</span>,
              },
              {
                title: t('runtime.egress.colOut'),
                dataIndex: 'bytesOut',
                align: 'right',
                render: (n: number) => <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatBytes(n)}</span>,
              },
              {
                title: t('runtime.egress.colIn'),
                dataIndex: 'bytesIn',
                align: 'right',
                render: (n: number) => <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatBytes(n)}</span>,
              },
              {
                title: t('runtime.egress.colFirst'),
                key: 'firstAt',
                render: (_: unknown, it) => dt(it.firstAt),
              },
              {
                title: t('runtime.egress.colLast'),
                key: 'lastAt',
                render: (_: unknown, it) => dt(it.lastAt),
              },
            ]}
          />
          {egressHasMore && (
            <div style={{ marginTop: tokens.space[3] }}>
              <Button
                data-action="egress-load-more"
                loading={egressQ.isFetchingNextPage}
                onClick={() => void egressQ.fetchNextPage()}
              >
                {t('runtime.egress.loadMore')}
              </Button>
            </div>
          )}
        </>
      )}
    </Card>
  )

  return (
    <AdminPage {...header}>
      <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
        <RuntimeStatusCard status="ok">
          {listQ.isPending ? (
            <Skeleton active paragraph={{ rows: 1 }} />
          ) : (
            <div
              data-zk="runtime-overview"
              style={{ display: 'flex', flexWrap: 'wrap', gap: `${px(tokens.space[3])} ${px(tokens.space[6])}` }}
            >
              <SummaryCell statKey="running" label={t('runtimeView.usage.running')} value={summary.running} />
              <SummaryCell statKey="users" label={t('runtimeView.usage.users')} value={activeUsers} />
              <SummaryCell statKey="total" label={t('runtimeView.usage.total')} value={summary.total} />
              {summary.failed > 0 && (
                <SummaryCell statKey="failed" label={t('runtime.overview.failed')} value={summary.failed} />
              )}
            </div>
          )}
          {hasMore && (
            <Typography.Text type="secondary" data-zk="runtime-overview-hint" style={{ fontSize: tokens.font.size.xs }}>
              {t('runtime.overview.partialHint', { count: items.length })}
            </Typography.Text>
          )}
        </RuntimeStatusCard>

        <Tabs
          data-zk="runtime-tabs"
          items={[
            {
              key: 'sessions',
              label: t('runtimeView.tabs.sessions'),
              children: (
                <Card
                  data-zk="runtime-list"
                  title={t('runtime.list.title')}
                  extra={
                    <Button size="small" data-action="runtime-refresh" loading={listQ.isFetching} onClick={refreshAll}>
                      {t('ops.refresh')}
                    </Button>
                  }
                >
                  <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
                    <Space wrap size={tokens.space[2]}>
                      <Select
                        aria-label={t('runtime.list.stateFilter')}
                        data-zk="runtime-state-filter"
                        value={stateFilter}
                        onChange={(v) => setStateFilter(v)}
                        style={{ width: tokens.control.width.sm }}
                        options={[
                          { value: '', label: t('runtime.list.allStates') },
                          ...RUNTIME_FILTER_STATES.map((s) => ({ value: s, label: t(`runtime.state.${s}`) })),
                        ]}
                      />
                      <div style={{ width: tokens.control.width.lg }}>
                        <UserSearchSelect
                          value={userFilter ?? null}
                          onChange={(v) => setUserFilter(v)}
                          placeholder={t('runtime.list.userFilterPlaceholder')}
                          aria-label={t('runtime.list.userFilter')}
                        />
                      </div>
                    </Space>
                    {listQ.isPending ? (
                      <Skeleton active paragraph={{ rows: 5 }} />
                    ) : items.length === 0 ? (
                      <EmptyState
                        illustration="inbox"
                        title={t('runtime.list.emptyTitle')}
                        description={t('runtime.list.emptyHint')}
                      />
                    ) : (
                      <>
                        <Table<RuntimeItem>
                          rowKey="id"
                          size="middle"
                          dataSource={items}
                          pagination={false}
                          scroll={{ x: 1180 }}
                          columns={[
                            {
                              title: t('runtime.list.colUser'),
                              key: 'user',
                              render: (_: unknown, item: RuntimeItem) => userName(item.userId),
                            },
                            {
                              title: t('runtime.list.colSession'),
                              key: 'session',
                              render: (_: unknown, item: RuntimeItem) => (
                                <span
                                  title={item.sessionId}
                                  style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}
                                >
                                  {shortId(item.sessionId)}
                                </span>
                              ),
                            },
                            {
                              title: t('runtime.list.colState'),
                              key: 'state',
                              render: (_: unknown, item: RuntimeItem) => (
                                <StatusTag tone={runtimeStateTone(item.state)} data-zk="runtime-state">
                                  {t(`runtime.state.${runtimeStateKey(item.state)}`)}
                                </StatusTag>
                              ),
                            },
                            {
                              title: t('runtime.list.colResources'),
                              key: 'resources',
                              width: 260,
                              render: (_: unknown, item: RuntimeItem) => (
                                <span
                                  data-zk="runtime-resources"
                                  style={{
                                    fontSize: tokens.font.size.xs,
                                    color: cssVar('color.textSecondary'),
                                    whiteSpace: 'nowrap',
                                  }}
                                >
                                  {t('runtime.list.resources', {
                                    cpu: formatCpu(item.cpuMillis),
                                    memory: formatCapacityMb(item.memoryMb),
                                    disk: formatCapacityMb(item.diskMb),
                                    pids: item.pidsLimit,
                                  })}
                                </span>
                              ),
                            },
                            {
                              title: t('runtimeView.workspace.col'),
                              key: 'workspace',
                              render: (_: unknown, item: RuntimeItem) => {
                                if (item.limitMB === undefined || item.usedMB === undefined) return '—'
                                const near = item.limitMB > 0 && item.usedMB / item.limitMB >= 0.9
                                return (
                                  <Space size={tokens.space[1]} wrap data-zk="runtime-workspace">
                                    <span className="zk-tabular">
                                      {t('runtimeView.workspace.value', { used: item.usedMB, limit: item.limitMB })}
                                    </span>
                                    {near && <StatusTag tone="warning">{t('runtimeView.workspace.near')}</StatusTag>}
                                  </Space>
                                )
                              },
                            },
                            {
                              title: t('runtime.list.colLastActive'),
                              key: 'lastActive',
                              width: 140,
                              render: (_: unknown, item: RuntimeItem) => (
                                <span data-zk="runtime-last-active" style={{ whiteSpace: 'nowrap' }}>
                                  {dt(item.lastActiveAt)}
                                </span>
                              ),
                            },
                            {
                              title: t('runtime.list.colEndReason'),
                              key: 'endReason',
                              render: (_: unknown, item: RuntimeItem) => {
                                const key = runtimeEndReasonKey(item)
                                return key ? (
                                  <span data-zk="runtime-end-reason">{t(key)}</span>
                                ) : (
                                  <span style={{ color: cssVar('color.textTertiary') }}>—</span>
                                )
                              },
                            },
                            {
                              title: t('runtime.list.colExpires'),
                              key: 'expires',
                              render: (_: unknown, item: RuntimeItem) => {
                                // 已停止 / 失败的不显示到期时间（U15）：未来的到期时间容易误解
                                if (!runtimeExpiresShown(item))
                                  return <span style={{ color: cssVar('color.textTertiary') }}>—</span>
                                const expired = item.state === 'running' && Date.parse(item.expiresAt) <= Date.now()
                                return (
                                  <Space size={tokens.space[1]} wrap>
                                    <span>{dt(item.expiresAt)}</span>
                                    {expired && (
                                      <StatusTag tone="warning" data-zk="runtime-expired">
                                        {t('runtime.list.expiredTag')}
                                      </StatusTag>
                                    )}
                                  </Space>
                                )
                              },
                            },
                            {
                              title: t('runtime.list.colActions'),
                              key: 'actions',
                              width: 110,
                              render: (_: unknown, item: RuntimeItem) => (
                                <RowActions
                                  inline={1}
                                  actions={runtimeRowActions(item.state).map((op) => {
                                    if (op === 'detail') {
                                      return {
                                        key: 'detail',
                                        label: t('runtime.list.detail'),
                                        action: 'runtime-detail',
                                        onClick: () => setSelectedId(item.id),
                                      }
                                    }
                                    if (op === 'stop') {
                                      return {
                                        key: 'stop',
                                        label: t('runtime.list.stop'),
                                        action: 'runtime-stop',
                                        danger: true,
                                        disabled: busy,
                                        confirm: {
                                          title: t('runtime.list.stopConfirm'),
                                          description: t('runtimeView.sessionStopDesc'),
                                        },
                                        onClick: () => stopOne(item),
                                      }
                                    }
                                    return {
                                      key: 'reset',
                                      label: t('runtime.list.reset'),
                                      action: 'runtime-reset',
                                      danger: true,
                                      disabled: busy,
                                      confirm: {
                                        title: t('runtime.list.resetConfirm'),
                                        description: t('runtimeView.sessionResetDesc'),
                                      },
                                      onClick: () => resetOne(item),
                                    }
                                  })}
                                />
                              ),
                            },
                          ]}
                        />
                        {hasMore && (
                          <div>
                            <Button
                              data-action="runtime-load-more"
                              loading={listQ.isFetchingNextPage}
                              onClick={() => void listQ.fetchNextPage()}
                            >
                              {t('runtime.list.loadMore')}
                            </Button>
                          </div>
                        )}
                      </>
                    )}
                  </Space>
                </Card>
              ),
            },
            {
              key: 'egress',
              label: t('runtimeView.tabs.egress'),
              children: egressCard,
            },
            {
              // 资源限额（ADR-462）：全员默认的 CPU、内存、工作区空间、会话临时空间；员工单独设置在人员页
              key: 'limits',
              label: t('runtimeLimits.title'),
              children: (
                <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
                  {/* 同时执行数（ADR-524）：每台服务器同时执行多少个员工的助理任务；默认按本机内存 × 80% */}
                  <RuntimeConcurrencyCard />
                  <RuntimeLimitsCard />
                </div>
              ),
            },
            {
              // 软件源（ADR-418）：员工沙箱里 npm / PyPI 的下载地址，默认国内镜像，可改为企业私有源
              key: 'mirrors',
              label: t('runtimeMirrors.title'),
              children: <RuntimeMirrorsCard />,
            },
            {
              key: 'gc',
              label: t('runtimeView.tabs.gc'),
              children: (
                <Card data-zk="runtime-gc">
                  <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
                    {t('runtimeView.gcDesc')}
                  </Typography.Paragraph>
                  <Space wrap size={tokens.space[2]}>
                    <Button
                      type="primary"
                      data-action="runtime-gc-preview"
                      loading={gcMode === 'preview'}
                      disabled={busy || gcMode !== null}
                      onClick={() => gc(true)}
                    >
                      {t('runtimeView.gcPreview')}
                    </Button>
                    <ConfirmButton
                      danger
                      data-action="runtime-gc-run"
                      loading={gcMode === 'run'}
                      disabled={busy || gcMode !== null}
                      confirm={{
                        title: t('runtime.gc.runConfirm'),
                        description: t('runtime.gc.runConfirmDesc'),
                        okText: t('runtimeView.gcRun'),
                      }}
                      onConfirm={() => gc(false)}
                    >
                      {t('runtimeView.gcRun')}
                    </ConfirmButton>
                  </Space>
                  {gcResult && <GcOutcome dryRun={gcResult.dryRun} result={gcResult.result} />}
                </Card>
              ),
            },
          ]}
        />
      </Space>

      <Drawer
        open={selectedId !== null}
        title={t('runtime.detail.title')}
        width={720}
        onClose={() => setSelectedId(null)}
        destroyOnHidden
        footer={
          <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <Button onClick={() => setSelectedId(null)}>{t('runtime.detail.close')}</Button>
          </div>
        }
      >
        {detailQ.isPending ? (
          <Skeleton active paragraph={{ rows: 8 }} />
        ) : detailQ.isError && detailQ.data === undefined ? (
          <ErrorState error={detailQ.error} onRetry={() => void detailQ.refetch()} />
        ) : detailQ.data ? (
          <RuntimeDetailView detail={detailQ.data} userName={detailUserName} />
        ) : null}
      </Drawer>
    </AdminPage>
  )
}
