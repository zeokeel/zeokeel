import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  ConfirmButton,
  EmptyState,
  errorText,
  LinkButton,
  PageHeader,
  SectionTitle,
  StatusTag,
  Toolbar,
  tokens,
} from '@zeokeel/ui'
import { Alert, Button, Card, Descriptions, Drawer, Select, Skeleton, Space, Table, Timeline, Typography } from 'antd'
import { useParams, useSearchParams } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { useCapabilities } from '../useNav.ts'
import {
  canCancelFlow,
  FLOW_STATUS_TONE,
  FLOW_STATUSES,
  type FlowGetOutput,
  type FlowInstance,
  flowErrorText,
  flowListArgs,
  workflowTitles,
} from './flowRuns.ts'

function FlowStatusTag({ status }: { status: string }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={FLOW_STATUS_TONE[status] ?? 'neutral'}>
      {t(`flowRuns.statuses.${status}`, { defaultValue: status })}
    </StatusTag>
  )
}

const json = (v: unknown) => (
  <Typography.Paragraph style={{ margin: 0 }}>
    <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>{JSON.stringify(v, null, 2)}</pre>
  </Typography.Paragraph>
)

/** 运行记录列表。 */
export function FlowRunsTableView({
  items,
  titles,
  loading,
  busy,
  canCancel,
  onView,
  onCancel,
}: {
  items: FlowInstance[]
  titles: ReadonlyMap<string, string>
  loading?: boolean
  busy?: boolean
  canCancel: boolean
  onView: (id: string) => void
  onCancel: (id: string) => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  return (
    <Table<FlowInstance>
      rowKey="id"
      size="small"
      loading={loading}
      dataSource={items}
      pagination={items.length > 20 ? { pageSize: 20, showSizeChanger: false } : false}
      locale={{
        emptyText: (
          <EmptyState illustration="inbox" title={t('flowRuns.empty')} description={t('flowRuns.emptyHint')} />
        ),
      }}
      columns={[
        {
          title: t('flowRuns.workflow'),
          dataIndex: 'workflow',
          render: (w: string | undefined, r) => (
            <Button type="link" size="small" style={{ paddingInline: 0 }} onClick={() => onView(r.id)}>
              {(w && titles.get(w)) || w || '—'}
            </Button>
          ),
        },
        { title: t('flowRuns.status'), dataIndex: 'status', render: (s: string) => <FlowStatusTag status={s} /> },
        { title: t('flowRuns.position'), dataIndex: 'position', render: (p?: string) => p || '—' },
        { title: t('flowRuns.startedAt'), dataIndex: 'startedAt', render: (v?: string) => dt(v) },
        { title: t('flowRuns.updatedAt'), dataIndex: 'updatedAt', render: (v?: string) => dt(v) },
        {
          title: t('flowRuns.actions'),
          key: 'ops',
          render: (_: unknown, r) => (
            <Space>
              <Button size="small" onClick={() => onView(r.id)}>
                {t('flowRuns.view')}
              </Button>
              {canCancel && canCancelFlow(r.status) && (
                <ConfirmButton
                  size="small"
                  danger
                  disabled={busy}
                  data-action="cancel-run"
                  confirm={{ title: t('flowRuns.cancelConfirm') }}
                  onConfirm={() => onCancel(r.id)}
                >
                  {t('flowRuns.cancel')}
                </ConfirmButton>
              )}
            </Space>
          ),
        },
      ]}
    />
  )
}

/** 运行详情：状态、当前步骤、出错原因、等待条件、触发数据与步骤记录。 */
export function FlowRunDetailView({ data, titles }: { data: FlowGetOutput; titles: ReadonlyMap<string, string> }) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  const i = data.instance
  const err = flowErrorText(i.error)
  return (
    <Space orientation="vertical" style={{ width: '100%' }} size="large">
      <Descriptions
        column={1}
        bordered
        size="small"
        items={[
          { key: 'wf', label: t('flowRuns.workflow'), children: (i.workflow && titles.get(i.workflow)) || i.workflow },
          { key: 'status', label: t('flowRuns.status'), children: <FlowStatusTag status={i.status} /> },
          { key: 'pos', label: t('flowRuns.position'), children: i.position || '—' },
          { key: 'start', label: t('flowRuns.startedAt'), children: dt(i.startedAt) },
          { key: 'upd', label: t('flowRuns.updatedAt'), children: dt(i.updatedAt) },
          { key: 'id', label: t('flowRuns.id'), children: <Typography.Text copyable>{i.id}</Typography.Text> },
          ...(err
            ? [
                {
                  key: 'err',
                  label: t('flowRuns.error'),
                  children: <Typography.Text type="danger">{err}</Typography.Text>,
                },
              ]
            : []),
          ...(i.waitingFor ? [{ key: 'wait', label: t('flowRuns.waitingFor'), children: json(i.waitingFor) }] : []),
          ...(i.input !== undefined && i.input !== null
            ? [{ key: 'in', label: t('flowRuns.input'), children: json(i.input) }]
            : []),
        ]}
      />
      <div>
        <SectionTitle>{t('flowRuns.steps')}</SectionTitle>
        {data.steps.length === 0 ? (
          <Typography.Text type="secondary">{t('flowRuns.noSteps')}</Typography.Text>
        ) : (
          <Timeline
            items={data.steps.map((s) => {
              const e = flowErrorText(s.error)
              return {
                key: s.seq,
                color: s.error ? 'red' : s.status === 'running' ? 'blue' : 'green',
                content: (
                  <Space orientation="vertical" size={0}>
                    <Space>
                      <Typography.Text strong>{s.position}</Typography.Text>
                      <FlowStatusTag status={s.status} />
                      <Typography.Text type="secondary">{dt(s.startedAt)}</Typography.Text>
                    </Space>
                    {e && <Typography.Text type="danger">{e}</Typography.Text>}
                  </Space>
                ),
              }
            })}
          />
        )}
      </div>
    </Space>
  )
}

/**
 * /studio/:app/runs：自动化流程运行记录（<app>.flow.list / get / cancel，应用管理员，ADR-124）。
 * 筛选状态与流程；详情在抽屉中显示（地址带 ?run=<ID>，可直接分享）；运行中、等待中的可以取消。
 */
export function FlowRunsPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const caps = useCapabilities(app)
  const [params, setParams] = useSearchParams()
  const status = params.get('status') ?? ''
  const workflow = params.get('workflow') ?? ''
  const runId = params.get('run') ?? ''
  const set = (k: string, v: string) => {
    const next = new URLSearchParams(params)
    if (v) next.set(k, v)
    else next.delete(k)
    setParams(next, { replace: true })
  }
  const dsl = useQuery({
    queryKey: [app, 'dsl.get'],
    queryFn: () => client.call<{ content?: unknown }>(`${app}.dsl.get`),
  })
  const titles = workflowTitles(dsl.data?.content)
  const listKey = [app, 'flow.list', status, workflow]
  const list = useQuery({
    queryKey: listKey,
    queryFn: ({ signal }) =>
      client.call<{ items: FlowInstance[] }>(`${app}.flow.list`, flowListArgs({ status, workflow }), { signal }),
  })
  const detail = useQuery({
    queryKey: [app, 'flow.get', runId],
    enabled: !!runId,
    queryFn: () => client.call<FlowGetOutput>(`${app}.flow.get`, { id: runId }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: [app] })
  const cancel = (id: string) =>
    void run(async () => {
      await client.call(`${app}.flow.cancel`, { id }, idem())
      void message.success(t('flowRuns.cancelled'))
      await Promise.all([
        qc.invalidateQueries({ queryKey: [app, 'flow.list'] }),
        qc.invalidateQueries({ queryKey: [app, 'flow.get'] }),
      ])
    })
  const canCancel = caps?.has(`${app}.flow.cancel`) ?? false
  // 下拉选项：已发布定义中的流程，加上列表中出现的（已删除的流程仍有历史运行）
  const names = new Map(titles)
  for (const i of list.data?.items ?? []) if (i.workflow && !names.has(i.workflow)) names.set(i.workflow, i.workflow)
  return (
    <div data-page="studio-runs">
      <PageHeader
        title={t('flowRuns.title')}
        description={t('flowRuns.intro')}
        actions={
          <Space>
            <LinkButton to={`/studio/${encodeURIComponent(app)}/flows`}>{t('flowRuns.designFlows')}</LinkButton>
            <Button onClick={() => void refresh()}>{t('flowRuns.refresh')}</Button>
          </Space>
        }
      />
      {/* 列表布局（第 12.10.4 节，ADR-480）：筛选工具栏与表格在页头下方的同一张卡片里 */}
      <Card data-zk="flow-runs-card">
        <Toolbar>
          <Select
            style={{ minWidth: tokens.control.width.md }}
            aria-label={t('flowRuns.workflow')}
            data-zk="runs-workflow"
            value={workflow}
            onChange={(v: string) => set('workflow', v)}
            options={[
              { value: '', label: t('flowRuns.allWorkflows') },
              ...[...names.entries()].map(([value, label]) => ({ value, label })),
            ]}
          />
          <Select
            style={{ minWidth: tokens.control.width.sm }}
            aria-label={t('flowRuns.status')}
            data-zk="runs-status"
            value={status}
            onChange={(v: string) => set('status', v)}
            options={[
              { value: '', label: t('flowRuns.allStatuses') },
              ...FLOW_STATUSES.map((s) => ({ value: s, label: t(`flowRuns.statuses.${s}`) })),
            ]}
          />
          <Typography.Text type="secondary">{t('flowRuns.limitHint')}</Typography.Text>
        </Toolbar>
        {list.error && (
          <Alert type="error" showIcon title={errorText(t, list.error)} style={{ marginBottom: tokens.space[3] }} />
        )}
        <FlowRunsTableView
          items={list.data?.items ?? []}
          titles={titles}
          loading={list.isPending}
          busy={busy}
          canCancel={canCancel}
          onView={(id) => set('run', id)}
          onCancel={cancel}
        />
      </Card>
      <Drawer
        open={!!runId}
        title={t('flowRuns.detail')}
        size="large"
        onClose={() => set('run', '')}
        extra={
          canCancel && detail.data && canCancelFlow(detail.data.instance.status) ? (
            <ConfirmButton
              danger
              disabled={busy}
              data-action="cancel-run-detail"
              confirm={{ title: t('flowRuns.cancelConfirm') }}
              onConfirm={() => cancel(runId)}
            >
              {t('flowRuns.cancel')}
            </ConfirmButton>
          ) : null
        }
      >
        {detail.error ? (
          <Alert type="error" showIcon title={errorText(t, detail.error)} />
        ) : detail.data ? (
          <FlowRunDetailView data={detail.data} titles={titles} />
        ) : (
          <Skeleton active />
        )}
      </Drawer>
    </div>
  )
}
