import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import type { AuditEntry, AuditOutcome, AuditQueryOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useUserNames } from '@zeokeel/renderer'
import { EmptyState, ErrorState, StatusTag, Toolbar, tokens } from '@zeokeel/ui'
import { Button, Card, DatePicker, Form, Select, Space, Table, Tooltip, Typography } from 'antd'
import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { useDateTime } from '../../shared/datetime.ts'
import { UserSearchSelect } from '../../shared/pickers.tsx'
import { AdminPage } from './AdminPage.tsx'
import { type AuditForm, auditArgs } from './adminLogic.ts'
import './audit.css'

const PAGE = 50
const OUTCOMES: AuditOutcome[] = ['ok', 'denied', 'invalid', 'error', 'confirm_required']

/** 审计条目的展开内容：参数按纯文本 JSON 显示。 */
export function AuditDetail({ e }: { e: AuditEntry }) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" size="small">
      {e.traceId && (
        <Typography.Text type="secondary">
          {t('audit.trace')}: {e.traceId}
        </Typography.Text>
      )}
      {e.objectId && (
        <Typography.Text type="secondary">
          {t('audit.object')}: {e.objectId}
        </Typography.Text>
      )}
      {e.recordIds && e.recordIds.length > 0 && (
        <Typography.Text type="secondary">
          {t('audit.records')}: {e.recordIds.join(', ')}
        </Typography.Text>
      )}
      {e.fieldReads && e.fieldReads.length > 0 && (
        <Typography.Text type="secondary">
          {t('audit.fieldReads')}: {e.fieldReads.join(', ')}
        </Typography.Text>
      )}
      {e.args !== undefined && (
        <pre style={{ margin: 0, whiteSpace: 'pre-wrap' }} data-testid="audit-args">
          {JSON.stringify(e.args, null, 2)}
        </pre>
      )}
    </Space>
  )
}

/** 审计结果的显示名（audit.outcomeName.<结果>）。 */
export function OutcomeTag({ outcome }: { outcome: string }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={outcome === 'ok' ? 'success' : outcome === 'confirm_required' ? 'warning' : 'error'}>
      {t(`audit.outcomeName.${outcome}`, { defaultValue: outcome })}
    </StatusTag>
  )
}

/** 审计列表：时间按本地时区，用户显示姓名，能力显示标题（能力 ID 不直接展示，第 12.10 节）。 */
export function AuditTable({
  rows,
  loading,
  userName,
  capabilityTitle,
}: {
  rows: AuditEntry[]
  loading?: boolean
  userName: (id: string | null | undefined) => string
  capabilityTitle: (id: string) => string
}) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  return (
    <Table<AuditEntry>
      rowKey="id"
      size="small"
      loading={loading}
      dataSource={rows}
      locale={{
        emptyText: (
          <EmptyState size="inline" illustration="search" title={t('audit.empty')} description={t('audit.emptyHint')} />
        ),
      }}
      pagination={false}
      tableLayout="fixed"
      scroll={{ x: 960 }}
      // 整行可点展开（第八轮审计：18×18 的展开图标太小；整行 44px 是有效点击目标）
      expandable={{ expandedRowRender: (e) => <AuditDetail e={e} />, expandRowByClick: true }}
      columns={[
        { title: t('audit.at'), dataIndex: 'at', width: 170, render: (v: string) => dt(v) },
        {
          title: t('audit.user'),
          key: 'user',
          width: 120,
          ellipsis: true,
          render: (_: unknown, e) => (e.userId ? userName(e.userId) : ''),
        },
        {
          title: t('audit.capability'),
          dataIndex: 'capabilityId',
          ellipsis: { showTitle: false },
          render: (id: string) => (
            <Tooltip title={id} placement="topLeft">
              <span>{capabilityTitle(id)}</span>
            </Tooltip>
          ),
        },
        {
          title: t('audit.channel'),
          dataIndex: 'channel',
          width: 96,
          render: (c?: string | null) => channelLabel(t, c),
        },
        {
          title: t('audit.client'),
          dataIndex: 'clientId',
          width: 140,
          ellipsis: true,
          render: (id?: string | null) => clientLabel(t, id),
        },
        {
          title: t('audit.outcome'),
          dataIndex: 'outcome',
          width: 96,
          render: (o: string) => <OutcomeTag outcome={o} />,
        },
        {
          title: t('audit.duration'),
          dataIndex: 'durationMs',
          width: 88,
          align: 'right',
          render: (d: number | null | undefined) => (typeof d === 'number' ? `${d} ms` : ''),
        },
      ]}
    />
  )
}

/** 能力 ID → 标题（/api/capabilities，按当前用户可见范围）；未知能力显示 ID。 */
function useCapabilityTitles() {
  const client = useApiClient()
  const q = useQuery({
    // 全部能力的数组；不能用 ['capabilities', 'titles']：应用键恰为 titles 时会与 useCapabilities 的 Set 缓存相撞（ADR-219）
    queryKey: ['capabilities'],
    staleTime: 300_000,
    queryFn: async () => await client.capabilities(),
  })
  const list = q.data ?? []
  const { t } = useTranslation()
  // 标题等于 ID 视同没有标题（不把 ID 当名称显示）
  const map = new Map(list.flatMap((c) => (c.title && c.title !== c.id ? [[c.id, c.title] as const] : [])))
  const apps = useApps()
  const appNames = new Map((apps.data ?? []).map((a) => [a.key, a.name] as const))
  return { list, title: (id: string) => capabilityLabel(t, map, id, appNames) }
}

/** /admin/audit：审计查询（platform.audit.query；带 app 时查询该应用的审计，第 8.11 节）。 */
export function AuditPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  // ?userId=（从用量成员排行「查看操作记录」跳来，第 20.6.6 节）作为初始筛选
  const [params] = useSearchParams()
  const initialUser = params.get('userId')?.trim() || undefined
  // ?capabilityId=（从 /admin/browser「查看浏览器操作审计」跳来，ADR-194）
  const initialCap = params.get('capabilityId')?.trim() || undefined
  const initialFilter: AuditForm = {
    ...(initialUser ? { userId: initialUser } : {}),
    ...(initialCap ? { capabilityId: initialCap } : {}),
  }
  const [filter, setFilter] = useState<AuditForm>(() => initialFilter)
  const [form] = Form.useForm()
  const apps = useApps()
  const caps = useCapabilityTitles()
  const q = useInfiniteQuery({
    queryKey: ['platform.audit.query', filter],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<AuditQueryOutput>('platform.audit.query', { ...auditArgs(filter, PAGE, pageParam) }, { signal }),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const rows = q.data?.pages.flatMap((p) => p.items) ?? []
  const userName = useUserNames(rows.map((r) => r.userId))
  const appSel = Form.useWatch('app', form) as string | undefined
  const capOptions = caps.list
    .filter((c) => (appSel ? c.app === appSel : !c.app || c.app === 'platform'))
    .map((c) => ({ value: c.id, label: caps.title(c.id) }))
  return (
    <AdminPage title={t('audit.title')}>
      <Card>
        <Toolbar>
          <Form
            form={form}
            className="zk-audit-filters"
            initialValues={initialUser || initialCap ? initialFilter : undefined}
            layout="inline"
            style={{ rowGap: tokens.space[2] }}
            onFinish={(v: {
              app?: string
              userId?: string
              capabilityId?: string
              outcome?: AuditOutcome
              range?: Array<{ toISOString(): string }>
            }) =>
              setFilter({
                ...v,
                range: v.range?.[0] && v.range[1] ? [v.range[0].toISOString(), v.range[1].toISOString()] : null,
              })
            }
          >
            <Form.Item name="app" label={t('audit.app')}>
              <Select
                allowClear
                showSearch={{ optionFilterProp: 'label' }}
                style={{ width: tokens.control.width.md }}
                placeholder={t('audit.platformScope')}
                aria-label={t('audit.app')}
                options={(apps.data ?? [])
                  .filter((a) => a.status !== 'deleted')
                  .map((a) => ({ value: a.key, label: a.name }))}
              />
            </Form.Item>
            <Form.Item name="userId" label={t('audit.user')}>
              <UserSearchSelect
                width={tokens.control.width.md}
                placeholder={t('audit.userPlaceholder')}
                aria-label={t('audit.user')}
              />
            </Form.Item>
            <Form.Item name="capabilityId" label={t('audit.capability')}>
              <Select
                allowClear
                showSearch={{ optionFilterProp: 'label' }}
                style={{ width: tokens.control.width.md }}
                placeholder={t('auditFilter.allCapabilities')}
                aria-label={t('audit.capability')}
                options={capOptions}
              />
            </Form.Item>
            <Form.Item name="outcome" label={t('audit.outcome')}>
              <Select
                allowClear
                style={{ width: tokens.control.width.sm }}
                placeholder={t('auditFilter.allOutcomes')}
                aria-label={t('audit.outcome')}
                options={OUTCOMES.map((o) => ({ value: o, label: t(`audit.outcomeName.${o}`) }))}
              />
            </Form.Item>
            <Form.Item name="range" label={t('audit.range')}>
              <DatePicker.RangePicker
                showTime
                aria-label={t('audit.range')}
                style={{ width: '100%', maxWidth: '100%' }}
              />
            </Form.Item>
            <Form.Item>
              <Space>
                <Button type="primary" htmlType="submit">
                  {t('ops.search')}
                </Button>
                <Button
                  onClick={() => {
                    form.resetFields()
                    setFilter({})
                  }}
                >
                  {t('ops.reset')}
                </Button>
              </Space>
            </Form.Item>
          </Form>
        </Toolbar>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {q.error && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <AuditTable rows={rows} loading={q.isPending} userName={userName} capabilityTitle={caps.title} />
        )}
        {q.hasNextPage && (
          <Button
            style={{ marginTop: tokens.space[3] }}
            loading={q.isFetchingNextPage}
            onClick={() => void q.fetchNextPage()}
          >
            {t('common.loadMore')}
          </Button>
        )}
      </Card>
    </AdminPage>
  )
}

/** 审计 "客户端" 列：平台内置客户端（web-console）显示业务名称，其余显示客户端标识（ADR-132）。 */
export function clientLabel(t: ReturnType<typeof useTranslation>['t'], id: string | null | undefined): string {
  if (!id) return ''
  // 带实例后缀的平台客户端（agent:<任务>、agent:routine:<定时任务>、workflow:<流程>）按前缀显示业务名称（B6，ADR-354）
  const kind = id.startsWith('agent:routine:')
    ? 'routine'
    : id.startsWith('agent:')
      ? 'agent'
      : id.startsWith('workflow:')
        ? 'workflow'
        : id
  // i18next 的键分隔符是 "."，带点的客户端 ID 不能作为键
  if (kind.includes('.')) return id
  return t(`states.clientName.${kind}`, { defaultValue: id })
}

/** 审计 "渠道" 列：调用通道的业务名称（B6，ADR-354）；未知通道显示 "其他渠道"，不露出英文标识（B9，ADR-369）。 */
export function channelLabel(t: ReturnType<typeof useTranslation>['t'], c: string | null | undefined): string {
  if (!c) return ''
  if (c.includes('.')) return t('states.channelName.other')
  return t(`states.channelName.${c}`, { defaultValue: t('states.channelName.other') })
}

/**
 * 审计 "能力" 列：可见能力的标题 → 平台内部能力的内置业务名称 → 按应用与动作的通用说法（B6 ADR-354，B9 ADR-369）。
 * 能力 ID 不直接显示（管理员悬停可看）。appNames：应用键 → 应用名称。
 */
export function capabilityLabel(
  t: ReturnType<typeof useTranslation>['t'],
  titles: ReadonlyMap<string, string>,
  id: string,
  appNames?: ReadonlyMap<string, string>,
): string {
  const known = titles.get(id)
  if (known) return known
  // 内置表按能力 ID 的 "." 分段嵌套；逐段取值，取到的不是字符串（不存在或是中间层）就用通用说法
  const table = t('states.internalCap', { returnObjects: true }) as unknown
  const segs = id.split('.')
  const builtin = segs.reduce<unknown>(
    (o, k) => (o && typeof o === 'object' ? (o as Record<string, unknown>)[k] : undefined),
    table,
  )
  if (typeof builtin === 'string') return builtin
  const head = segs[0] ?? ''
  const scope =
    head === 'platform' ? t('states.capFallback.platform') : appNames?.get(head) || t('states.capFallback.app')
  const verb = segs.length > 1 ? segs.at(-1) : undefined
  const actions = t('states.capFallback.action', { returnObjects: true }) as Record<string, string> | string
  const action = verb && typeof actions === 'object' ? actions[verb] : undefined
  return action ? t('states.capFallback.withAction', { scope, action }) : t('states.capFallback.plain', { scope })
}
