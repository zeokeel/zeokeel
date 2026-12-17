import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, PageHeader, px, StatusTag, tokens, useNow } from '@zeokeel/ui'
import { Alert, Button, Card, Collapse, Popconfirm, Skeleton, Space, Tag, Typography } from 'antd'
import { useMemo, useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { PageGuide } from '../../shared/PageGuide.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { type BrowserPolicy, browserPolicyQuery } from '../platform-admin/browserPolicy.ts'
import { BrowserConnectCard } from './BrowserConnectCard.tsx'
import {
  ACTIVITY_POLL_MS,
  ACTIVITY_QUERY_KEY,
  activityActionKey,
  activityOutcomeKey,
  activityOutcomeTone,
  activityResultFolded,
  activityResultPreview,
  activityResultText,
  activitySite,
  BROWSER_POLL_MS,
  type BrowserActivityItem,
  type BrowserConfirmation,
  type BrowserDecisionOutput,
  browserStatus,
  CONFIRMATIONS_QUERY_KEY,
  confirmationsQuery,
  decideConfirmation,
  fetchBrowserActivity,
  isPendingExpired,
  pendingKind,
  pendingRemainingSeconds,
  remainingParts,
  sortPending,
  stopAllSessions,
} from './browserActivity.ts'

/** 一张待确认请求卡片：业务化种类、站点/URL、方法/资源类型、脚本全文（折叠、只读、不执行）、到期倒计时与允许/拒绝。 */
export function PendingCard({
  item,
  now,
  deciding,
  decided,
  onDecide,
}: {
  item: BrowserConfirmation
  now: number
  deciding: 'allow' | 'deny' | null
  decided: BrowserDecisionOutput['status'] | undefined
  onDecide: (allow: boolean) => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  const kind = pendingKind(item.kind)
  const expired = isPendingExpired(item, now)
  const remaining = remainingParts(pendingRemainingSeconds(item.expiresAt, now))
  const remainingText = expired
    ? t('meBrowser.expired')
    : remaining.minutes > 0
      ? t('meBrowser.remainingMinSec', remaining)
      : t('meBrowser.remainingSec', remaining)
  const disabled = !!decided || expired || deciding !== null
  const decidedLabel =
    decided === 'allowed'
      ? t('meBrowser.allowed')
      : decided === 'denied'
        ? t('meBrowser.denied')
        : decided === 'expired'
          ? t('meBrowser.expired')
          : undefined
  return (
    <div
      data-zk="pending-card"
      data-kind={kind}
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
          <StatusTag tone="warning">{t(`meBrowser.kind.${kind}`)}</StatusTag>
          {decidedLabel && (
            <StatusTag tone={decided === 'allowed' ? 'success' : 'neutral'} data-zk="pending-decided">
              {decidedLabel}
            </StatusTag>
          )}
        </Space>
        <span
          data-zk="pending-expiry"
          style={{
            color: expired ? cssVar('color.error') : cssVar('color.textSecondary'),
            fontSize: tokens.font.size.xs,
            lineHeight: px(tokens.font.lineHeight.xs),
          }}
        >
          {t('meBrowser.expiresAt', { time: dt(item.expiresAt) })} · {remainingText}
        </span>
      </div>

      <div style={{ minWidth: 0 }}>
        <div
          data-zk="pending-prompt"
          style={{
            fontSize: tokens.font.size.base,
            fontWeight: tokens.font.weight.medium,
            color: cssVar('color.text'),
            marginBottom: tokens.space[1],
          }}
        >
          {kind === 'network_request' ? t('meBrowser.promptNetwork') : t('meBrowser.promptDomain')}
        </div>
        <div
          data-zk="pending-kind-note"
          style={{
            color: cssVar('color.textSecondary'),
            fontSize: tokens.font.size.xs,
            lineHeight: px(tokens.font.lineHeight.xs),
            marginBottom: tokens.space[2],
            overflowWrap: 'anywhere',
          }}
        >
          {kind === 'network_request'
            ? item.afterScript
              ? t('meBrowser.afterScriptNote')
              : t('meBrowser.networkNote')
            : t('meBrowser.domainNote')}
        </div>
        {item.purpose && (
          <div data-zk="pending-purpose" style={{ color: cssVar('color.text'), marginBottom: tokens.space[2] }}>
            {t('meBrowser.purpose', { purpose: item.purpose })}
          </div>
        )}
        <div
          style={{
            fontSize: tokens.font.size.md,
            fontWeight: tokens.font.weight.medium,
            color: cssVar('color.text'),
            overflowWrap: 'anywhere',
          }}
        >
          {item.origin}
        </div>
        <div
          style={{
            color: cssVar('color.textSecondary'),
            fontSize: tokens.font.size.xs,
            lineHeight: px(tokens.font.lineHeight.xs),
            overflowWrap: 'anywhere',
          }}
        >
          {item.url}
        </div>
        {(item.method || item.resourceType) && (
          <Space wrap size={tokens.space[1]} style={{ marginTop: tokens.space[2] }}>
            {item.method && <Tag>{item.method}</Tag>}
            {item.resourceType && <Tag>{item.resourceType}</Tag>}
          </Space>
        )}
      </div>

      <details data-zk="pending-script-details" style={{ minWidth: 0 }}>
        <summary
          style={{
            cursor: 'pointer',
            color: cssVar('color.primary'),
            fontSize: tokens.font.size.base,
            lineHeight: px(tokens.font.lineHeight.base),
            userSelect: 'none',
          }}
        >
          {t('meBrowser.viewScript')}
        </summary>
        <div>
          <Typography.Text type="secondary" data-zk="pending-script-label" style={{ fontSize: tokens.font.size.xs }}>
            {kind === 'network_request' ? t('meBrowser.scriptLabelNetwork') : t('meBrowser.scriptLabel')}
          </Typography.Text>
          <pre
            data-zk="pending-script"
            style={{
              margin: `${px(tokens.space[2])} 0 0`,
              padding: tokens.space[3],
              background: cssVar('color.bgLayout'),
              borderRadius: tokens.radius.control,
              border: `solid ${cssVar('color.border')}`,
              borderWidth: 1,
              fontFamily: tokens.font.familyMono,
              fontSize: tokens.font.size.xs,
              lineHeight: px(tokens.font.lineHeight.xs),
              whiteSpace: 'pre-wrap',
              overflowWrap: 'anywhere',
              maxHeight: 240,
              overflowY: 'auto',
            }}
          >
            {item.script}
          </pre>
        </div>
      </details>

      <Space wrap>
        <Button
          data-action="pending-allow"
          loading={deciding === 'allow'}
          disabled={disabled}
          onClick={() => onDecide(true)}
        >
          {t('meBrowser.allow')}
        </Button>
        <Button
          data-action="pending-deny"
          danger
          loading={deciding === 'deny'}
          disabled={disabled}
          onClick={() => onDecide(false)}
        >
          {t('meBrowser.deny')}
        </Button>
      </Space>
    </div>
  )
}

/** 活动时间线：业务化动作/结果、站点、脚本摘要、耗时；空态 / 加载 / 错误 / 加载更多。 */
export function ActivityList({
  items,
  loading,
  error,
  hasMore,
  loadingMore,
  onLoadMore,
  onRetry,
}: {
  items: readonly BrowserActivityItem[]
  loading: boolean
  error?: unknown
  hasMore: boolean
  loadingMore: boolean
  onLoadMore: () => void
  onRetry: () => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  if (error !== undefined && items.length === 0) return <ErrorState size="inline" error={error} onRetry={onRetry} />
  if (loading && items.length === 0) return <Skeleton active paragraph={{ rows: 4 }} />
  if (items.length === 0)
    return (
      <EmptyState
        size="inline"
        illustration="inbox"
        title={t('meBrowser.activityEmptyTitle')}
        description={t('meBrowser.activityEmptyHint')}
      />
    )
  return (
    <div data-zk="activity-list">
      <div style={{ display: 'flex', flexDirection: 'column' }}>
        {items.map((it) => {
          const action = activityActionKey(it.action)
          const outcome = activityOutcomeKey(it.outcome)
          const outcomeTone = activityOutcomeTone(it.outcome)
          const site = activitySite(it)
          const resultText = activityResultText(it.result)
          const key = `${it.at}|${it.action}|${it.url}|${it.scriptSha256 ?? ''}`
          return (
            <div
              key={key}
              data-zk="activity-item"
              data-action={action}
              style={{
                display: 'flex',
                flexDirection: 'column',
                gap: tokens.space[1],
                padding: `${px(tokens.space[3])} 0`,
                borderTop: `solid ${cssVar('color.split')}`,
                borderTopWidth: 1,
              }}
            >
              <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
                <StatusTag tone={outcomeTone} data-zk="activity-outcome">
                  {t(`meBrowser.outcome.${outcome}`)}
                </StatusTag>
                <span style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }}>
                  {t(`meBrowser.action.${action}`)}
                </span>
                <span
                  style={{
                    color: cssVar('color.textSecondary'),
                    fontSize: tokens.font.size.xs,
                    overflowWrap: 'anywhere',
                  }}
                >
                  {site}
                </span>
                <span
                  style={{
                    color: cssVar('color.textTertiary'),
                    fontSize: tokens.font.size.xs,
                    marginInlineStart: 'auto',
                  }}
                >
                  {dt(it.at)}
                </span>
              </div>
              {it.scriptSummary && (
                <div
                  data-zk="activity-summary"
                  style={{
                    fontFamily: tokens.font.familyMono,
                    fontSize: tokens.font.size.xs,
                    color: cssVar('color.text'),
                    overflowWrap: 'anywhere',
                  }}
                >
                  {it.scriptSummary}
                </div>
              )}
              {resultText !== undefined &&
                (activityResultFolded(resultText) ? (
                  <details data-zk="activity-result-details" style={{ minWidth: 0 }}>
                    <summary
                      style={{
                        cursor: 'pointer',
                        display: 'flex',
                        flexWrap: 'wrap',
                        alignItems: 'baseline',
                        gap: tokens.space[1],
                        fontSize: tokens.font.size.xs,
                        lineHeight: px(tokens.font.lineHeight.xs),
                        minWidth: 0,
                        userSelect: 'none',
                      }}
                    >
                      <span style={{ color: cssVar('color.textSecondary'), flex: '0 0 auto' }}>
                        {t('meBrowser.resultLabel')}
                      </span>
                      <span
                        data-zk="activity-result-preview"
                        title={resultText}
                        style={{
                          color: cssVar('color.text'),
                          fontFamily: tokens.font.familyMono,
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                          maxWidth: '100%',
                        }}
                      >
                        {activityResultPreview(resultText)}
                      </span>
                      <span style={{ color: cssVar('color.textTertiary'), flex: '0 0 auto' }}>
                        {t('meBrowser.resultExpand')}
                      </span>
                    </summary>
                    <pre
                      data-zk="activity-result-full"
                      style={{
                        margin: `${px(tokens.space[2])} 0 0`,
                        padding: tokens.space[3],
                        background: cssVar('color.bgLayout'),
                        borderRadius: tokens.radius.control,
                        border: `solid ${cssVar('color.border')}`,
                        borderWidth: 1,
                        fontFamily: tokens.font.familyMono,
                        fontSize: tokens.font.size.xs,
                        lineHeight: px(tokens.font.lineHeight.xs),
                        whiteSpace: 'pre-wrap',
                        overflowWrap: 'anywhere',
                        maxHeight: 200,
                        overflowY: 'auto',
                      }}
                    >
                      {resultText}
                    </pre>
                  </details>
                ) : (
                  <div
                    data-zk="activity-result"
                    style={{
                      display: 'flex',
                      flexWrap: 'wrap',
                      alignItems: 'baseline',
                      gap: tokens.space[1],
                      fontSize: tokens.font.size.xs,
                      lineHeight: px(tokens.font.lineHeight.xs),
                      minWidth: 0,
                    }}
                  >
                    <span style={{ color: cssVar('color.textSecondary'), flex: '0 0 auto' }}>
                      {t('meBrowser.resultLabel')}
                    </span>
                    <span
                      title={resultText}
                      style={{
                        color: cssVar('color.text'),
                        fontFamily: tokens.font.familyMono,
                        overflowWrap: 'anywhere',
                        whiteSpace: 'pre-wrap',
                        minWidth: 0,
                      }}
                    >
                      {resultText}
                    </span>
                  </div>
                ))}
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  gap: tokens.space[2],
                  color: cssVar('color.textTertiary'),
                  fontSize: tokens.font.size.xs,
                }}
              >
                {it.url && it.url !== site && <span style={{ overflowWrap: 'anywhere' }}>{it.url}</span>}
                {typeof it.durationMs === 'number' && (
                  <span data-zk="activity-duration">{t('meBrowser.duration', { ms: it.durationMs })}</span>
                )}
              </div>
            </div>
          )
        })}
      </div>
      {hasMore && (
        <div style={{ marginTop: tokens.space[3] }}>
          <Button data-action="activity-load-more" loading={loadingMore} onClick={onLoadMore}>
            {t('meBrowser.activityLoadMore')}
          </Button>
        </div>
      )}
    </div>
  )
}

/** 只读黑名单摘要：有读取权限时展示真实名单与硬禁止项；403 / 失败时降级为业务说明（不展示原始错误）。 */
export function BrowserPolicyReadonly({
  policy,
  loading,
  error,
  forbidden,
  onRetry,
}: {
  policy?: BrowserPolicy | undefined
  loading?: boolean | undefined
  error?: unknown
  forbidden?: boolean | undefined
  onRetry?: (() => void) | undefined
}) {
  const { t } = useTranslation()
  if (loading && !policy) return <Skeleton active paragraph={{ rows: 2 }} />
  if (!policy) {
    return (
      <div data-zk="browser-policy-fallback">
        <Typography.Paragraph style={{ marginTop: 0 }}>{t('meBrowser.policyFallback')}</Typography.Paragraph>
        {error !== undefined && !forbidden && (
          <Space wrap>
            <Typography.Text type="warning" style={{ fontSize: tokens.font.size.xs }}>
              {t('meBrowser.policyLoadFailed')}
            </Typography.Text>
            <Button size="small" data-action="policy-retry" onClick={onRetry}>
              {t('zk.empty.retry')}
            </Button>
          </Space>
        )}
      </div>
    )
  }
  const label = policy.isDefault ? t('meBrowser.policyDefault') : t('meBrowser.policyCustom')
  return (
    <Space orientation="vertical" size={tokens.space[3]} style={{ width: '100%' }} data-zk="browser-policy-readonly">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
        <StatusTag tone={policy.isDefault ? 'neutral' : 'processing'}>{label}</StatusTag>
        <span data-zk="policy-summary">
          {t('meBrowser.policySummary', { label, count: policy.siteBlocklist.length })}
        </span>
      </div>
      {policy.siteBlocklist.length === 0 ? (
        <EmptyState size="inline" illustration="list" title={t('meBrowser.policyEmpty')} />
      ) : (
        <Collapse
          ghost
          items={[
            {
              key: 'sites',
              label: t('meBrowser.policyListLabel', { count: policy.siteBlocklist.length }),
              children: (
                <Space wrap size={tokens.space[1]}>
                  {policy.siteBlocklist.map((s) => (
                    <Tag key={s}>{s}</Tag>
                  ))}
                </Space>
              ),
            },
          ]}
        />
      )}
      <div>
        <div
          style={{
            fontSize: tokens.font.size.xs,
            color: cssVar('color.textSecondary'),
            marginBottom: tokens.space[1],
          }}
        >
          {t('meBrowser.policyHardLabel')}
        </div>
        <Space wrap size={tokens.space[1]}>
          {policy.hardForbidden.map((s) => (
            <Tag key={s} style={{ fontFamily: tokens.font.familyMono }}>
              {s}
            </Tag>
          ))}
        </Space>
      </div>
    </Space>
  )
}

/**
 * /me/browser：浏览器活动与控制（第 20.6.5 节）。
 * 顶部常驻状态 + 唯一主操作「断开全部连接」（危险确认）；待确认请求 2s 轮询、允许/拒绝即决策、过期/已处理自动消失；
 * 活动时间线支持刷新与 cursor 分页；只读展示站点黑名单/硬禁止项，并说明 Chrome Infobar 属正常现象。
 */
export function BrowserPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const dt = useDateTime({ seconds: true })
  const now = useNow(1000)
  const [deciding, setDeciding] = useState<{ id: string; allow: boolean } | null>(null)
  const [decided, setDecided] = useState<Record<string, BrowserDecisionOutput['status']>>({})
  const [stopping, setStopping] = useState(false)

  const confQ = useQuery({ ...confirmationsQuery(client), refetchInterval: BROWSER_POLL_MS })
  const actQ = useInfiniteQuery({
    queryKey: ACTIVITY_QUERY_KEY,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => fetchBrowserActivity(client, { limit: 20, cursor: pageParam, signal }),
    getNextPageParam: (last) => last.nextCursor || undefined,
    refetchInterval: ACTIVITY_POLL_MS,
  })
  const policyQ = useQuery({ ...browserPolicyQuery(client), retry: false })

  const pendingItems = useMemo(() => sortPending(confQ.data?.items ?? [], now), [confQ.data, now])
  const activityItems = useMemo(() => actQ.data?.pages.flatMap((p) => p.items) ?? [], [actQ.data])
  const lastActivityAt = activityItems[0]?.at
  const status = browserStatus(pendingItems.length, lastActivityAt, now)
  const statusTitle =
    status === 'confirm'
      ? t('meBrowser.statusConfirmTitle', { count: pendingItems.length })
      : status === 'active'
        ? t('meBrowser.statusActiveTitle')
        : t('meBrowser.statusIdleTitle')
  const statusDesc =
    status === 'confirm'
      ? t('meBrowser.statusConfirmDesc')
      : status === 'active'
        ? t('meBrowser.statusActiveDesc', { time: lastActivityAt ? dt(lastActivityAt) : '' })
        : t('meBrowser.statusIdleDesc')

  const refreshActivity = () => {
    void qc.invalidateQueries({ queryKey: ACTIVITY_QUERY_KEY })
  }

  const onDecide = (item: BrowserConfirmation, allow: boolean) => {
    setDeciding({ id: item.id, allow })
    void run(async () => {
      try {
        const out = await decideConfirmation(client, item.id, allow, idem())
        setDecided((prev) => ({ ...prev, [item.id]: out.status }))
        const text =
          out.status === 'allowed'
            ? t('meBrowser.decidedAllowed')
            : out.status === 'denied'
              ? t('meBrowser.decidedDenied')
              : t('meBrowser.decidedExpired')
        if (out.status === 'expired') void message.warning(text)
        else void message.success(text)
      } finally {
        setDeciding(null)
        await Promise.all([
          qc.invalidateQueries({ queryKey: CONFIRMATIONS_QUERY_KEY }),
          qc.invalidateQueries({ queryKey: ACTIVITY_QUERY_KEY }),
        ])
      }
    })
  }

  const stopAll = () => {
    setStopping(true)
    void run(async () => {
      try {
        const out = await stopAllSessions(client, idem())
        void message.success(
          out.stopped > 0 ? t('meBrowser.stopped', { count: out.stopped }) : t('meBrowser.stoppedNone'),
        )
      } finally {
        setStopping(false)
        await Promise.all([
          qc.invalidateQueries({ queryKey: CONFIRMATIONS_QUERY_KEY }),
          qc.invalidateQueries({ queryKey: ACTIVITY_QUERY_KEY }),
        ])
      }
    })
  }

  return (
    <div data-zk="me-browser" style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      <PageHeader
        title={t('meBrowser.title')}
        description={t('meBrowser.intro')}
        actions={
          <Popconfirm
            title={t('meBrowser.stopConfirmTitle')}
            description={t('meBrowser.stopConfirmDesc')}
            okText={t('meBrowser.stopConfirmOk')}
            cancelText={t('common.cancel')}
            okButtonProps={{ danger: true }}
            onConfirm={stopAll}
          >
            <Button danger data-action="browser-stop-all" loading={stopping} disabled={busy && !stopping}>
              {t('meBrowser.stopAll')}
            </Button>
          </Popconfirm>
        }
      />
      <PageGuide
        text={{
          whatLabel: t('meGuide.whatLabel'),
          what: t('meGuide.browser.what'),
          todoLabel: t('meGuide.todoLabel'),
          todo: t('meGuide.browser.todo'),
        }}
      />
      <BrowserConnectCard now={now} />
      <Alert
        data-zk="browser-status"
        data-status={status}
        type={status === 'confirm' ? 'warning' : 'info'}
        showIcon
        title={statusTitle}
        description={statusDesc}
      />
      <Typography.Text
        type="secondary"
        data-zk="browser-infobar-note"
        style={{ fontSize: tokens.font.size.xs, lineHeight: px(tokens.font.lineHeight.xs) }}
      >
        {t('meBrowser.infobarNote')}
      </Typography.Text>

      <Space orientation="vertical" size={tokens.layout.cardGap} style={{ width: '100%' }}>
        <Card
          data-zk="browser-pending"
          title={t('meBrowser.pendingTitle')}
          extra={
            pendingItems.length > 0 ? (
              <StatusTag tone="warning" data-zk="pending-badge">
                {t('meBrowser.pendingBadge', { count: pendingItems.length })}
              </StatusTag>
            ) : undefined
          }
        >
          {confQ.isError && confQ.data === undefined ? (
            <ErrorState size="inline" error={confQ.error} onRetry={() => void confQ.refetch()} />
          ) : confQ.isPending ? (
            <Skeleton active paragraph={{ rows: 2 }} />
          ) : pendingItems.length === 0 ? (
            <EmptyState
              size="inline"
              illustration="inbox"
              title={t('meBrowser.pendingEmptyTitle')}
              description={t('meBrowser.pendingEmptyHint')}
            />
          ) : (
            <Space orientation="vertical" size={tokens.space[3]} style={{ width: '100%' }}>
              {pendingItems.map((item) => (
                <PendingCard
                  key={item.id}
                  item={item}
                  now={now}
                  deciding={deciding?.id === item.id ? (deciding.allow ? 'allow' : 'deny') : null}
                  decided={decided[item.id]}
                  onDecide={(allow) => onDecide(item, allow)}
                />
              ))}
            </Space>
          )}
        </Card>

        <Card
          data-zk="browser-activity"
          title={t('meBrowser.activityTitle')}
          extra={
            <Button
              size="small"
              data-action="browser-activity-refresh"
              loading={actQ.isFetching}
              onClick={refreshActivity}
            >
              {t('ops.refresh')}
            </Button>
          }
        >
          <ActivityList
            items={activityItems}
            loading={actQ.isPending}
            error={actQ.isError && actQ.data === undefined ? actQ.error : undefined}
            hasMore={!!actQ.hasNextPage}
            loadingMore={actQ.isFetchingNextPage}
            onLoadMore={() => void actQ.fetchNextPage()}
            onRetry={() => void actQ.refetch()}
          />
        </Card>

        <Card data-zk="browser-policy" title={t('meBrowser.policyTitle')}>
          <BrowserPolicyReadonly
            policy={policyQ.data}
            loading={policyQ.isPending}
            error={policyQ.error}
            forbidden={policyQ.error instanceof ApiError && policyQ.error.code === 'forbidden'}
            onRetry={() => void policyQ.refetch()}
          />
        </Card>
      </Space>
    </div>
  )
}
