import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type Handover,
  type HandoverAppReport,
  type HandoverListOutput,
  type HandoverPreviewApp,
  type HandoverPreviewOutput,
  type HandoverStartOutput,
  handoverOutcome,
  handoverRunning,
  handoverTotals,
  type JobItem,
  type PlatformUser,
  type UserListOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useUserNames } from '@zeokeel/renderer'
import {
  ConfirmButton,
  EmptyState,
  errorText,
  queryEmpty,
  SectionTitle,
  StatusTag,
  type StatusTone,
  tokens,
  useDateTimeFormat,
} from '@zeokeel/ui'
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Col,
  Form,
  List,
  Radio,
  Result,
  Row,
  Select,
  Skeleton,
  Space,
  Spin,
  Table,
  Typography,
} from 'antd'
import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { UserSearchSelect } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { type HandoverForm, handoverInput, handoverRetryMode } from './org.ts'

const STATUS_TONE: Record<string, StatusTone> = {
  queued: 'neutral',
  pending: 'neutral',
  running: 'processing',
  done: 'success',
  succeeded: 'success',
  failed: 'error',
}

function HandoverStatusTag({ status }: { status: string }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={STATUS_TONE[status] ?? 'neutral'}>
      {t(`handover.statusName.${status}`, { defaultValue: status })}
    </StatusTag>
  )
}

/** 预览：将转移给接收人的内容（按应用）、合计，以及写死了离职员工、需要手工调整的流程或角色。 */
export function HandoverPreviewView({
  apps,
  fromName,
  toName,
}: {
  apps: HandoverPreviewApp[]
  fromName: string
  toName: string
}) {
  const { t } = useTranslation()
  const total = handoverTotals(apps)
  const manual = apps.flatMap((a) => a.staticRefs.map((r) => ({ app: a.title ?? a.app, ref: r })))
  const nonEmpty = apps.filter((a) => a.records + a.tasks + a.shares + a.staticRefs.length > 0)
  if (nonEmpty.length === 0)
    return <EmptyState size="compact" illustration="inbox" title={t('handover.previewEmpty', { name: fromName })} />
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-zk="handover-preview">
      <SectionTitle>{t('handover.previewTitle', { name: toName })}</SectionTitle>
      <Table<HandoverPreviewApp>
        size="small"
        rowKey="app"
        pagination={false}
        dataSource={nonEmpty}
        columns={[
          { key: 'app', title: t('handover.app'), render: (_, a) => a.title ?? a.app },
          { key: 'records', title: t('handover.records'), align: 'right', render: (_, a) => a.records },
          { key: 'tasks', title: t('handover.tasksCol'), align: 'right', render: (_, a) => a.tasks },
          { key: 'shares', title: t('handover.sharesCol'), align: 'right', render: (_, a) => a.shares },
          {
            key: 'manual',
            title: t('handover.manualCol'),
            align: 'right',
            render: (_, a) =>
              a.staticRefs.length > 0 ? <StatusTag tone="warning">{a.staticRefs.length}</StatusTag> : 0,
          },
        ]}
      />
      <Typography.Text strong>{t('handover.total', total)}</Typography.Text>
      {manual.length > 0 && (
        <Alert
          type="warning"
          showIcon
          title={t('handover.manualTitle', { name: fromName })}
          description={
            <ul style={{ margin: 0, paddingInlineStart: tokens.space[5] }}>
              {manual.map((m) => (
                <li key={`${m.app}/${m.ref}`}>
                  {m.app}：{m.ref}
                </li>
              ))}
            </ul>
          }
        />
      )}
    </Space>
  )
}

function AppLine({ a }: { a: HandoverAppReport }) {
  const { t } = useTranslation()
  return (
    <Space wrap size="small">
      <Typography.Text strong>{a.title ?? a.app}</Typography.Text>
      <Typography.Text type="secondary">{t('handover.moved', a.records)}</Typography.Text>
      <Typography.Text type="secondary">{t('handover.appTasks', { count: a.tasks })}</Typography.Text>
      <Typography.Text type="secondary">{t('handover.appShares', { count: a.shares })}</Typography.Text>
      {(a.roleBindings ?? 0) > 0 && (
        <Typography.Text type="secondary">{t('handover.appRoles', { count: a.roleBindings })}</Typography.Text>
      )}
    </Space>
  )
}

/** 交接进度与结果：进行中显示说明；完成后按 "已完成 / 失败 / 需人工处理" 分组。 */
export function HandoverReportView({
  handover: h,
  nameOf,
  onRetry,
  retryLabel,
}: {
  handover: Handover
  nameOf: (id: string | null | undefined) => string
  onRetry?: () => void
  retryLabel?: string
}) {
  const { t } = useTranslation()
  const df = useDateTimeFormat()
  const apps = h.report?.apps ?? []
  const o = handoverOutcome(apps)
  const running = handoverRunning(h.status)
  const title = t('handover.progressTitle', { from: nameOf(h.fromUser), to: nameOf(h.toUser) })
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-zk="handover-report">
      <Space wrap>
        <SectionTitle inline>{title}</SectionTitle>
        <HandoverStatusTag status={h.status} />
        <Typography.Text type="secondary">
          {t('handover.createdAt')} {df.dateTime(h.createdAt)}
          {h.finishedAt ? ` · ${t('handover.finishedAt')} ${df.dateTime(h.finishedAt)}` : ''}
        </Typography.Text>
      </Space>
      {running ? (
        <Alert type="info" showIcon icon={<Spin size="small" />} title={t('handover.running')} />
      ) : h.status === 'succeeded' || h.status === 'done' ? (
        <Result status="success" title={t('handover.succeededTitle')} style={{ padding: tokens.space[4] }} />
      ) : (
        <Result
          status="warning"
          title={t('handover.failedTitle')}
          subTitle={t('handover.failedHint')}
          style={{ padding: tokens.space[4] }}
          extra={
            onRetry && (
              <Button onClick={onRetry} data-action="handover-retry">
                {retryLabel ?? t('handover.retry')}
              </Button>
            )
          }
        />
      )}
      {o.failed.length > 0 && (
        <Card size="small" title={t('handover.groupFailed', { count: o.failed.length })} data-zk="handover-failed">
          <List
            dataSource={o.failed}
            renderItem={(a) => (
              <List.Item key={a.app}>
                <Space orientation="vertical" size={0}>
                  <AppLine a={a} />
                  {a.error && <Typography.Text type="danger">{a.error}</Typography.Text>}
                </Space>
              </List.Item>
            )}
          />
        </Card>
      )}
      {o.manual.length > 0 && (
        <Card size="small" title={t('handover.groupManual', { count: o.manual.length })} data-zk="handover-manual">
          <List
            dataSource={o.manual}
            renderItem={(a) => (
              <List.Item key={a.app}>
                <Space orientation="vertical" size={0}>
                  <Typography.Text strong>{a.title ?? a.app}</Typography.Text>
                  {a.staticRefs.map((r) => (
                    <Typography.Text key={r}>{r}</Typography.Text>
                  ))}
                  {(a.skippedTasks?.length ?? 0) > 0 && (
                    <Typography.Text type="secondary">{t('handover.skippedTasks')}</Typography.Text>
                  )}
                  {a.skippedTasks?.map((r) => (
                    <Typography.Text key={`skip/${r}`}>{r}</Typography.Text>
                  ))}
                </Space>
              </List.Item>
            )}
          />
        </Card>
      )}
      {o.succeeded.length > 0 && (
        <Card
          size="small"
          title={t('handover.groupSucceeded', { count: o.succeeded.length })}
          data-zk="handover-succeeded"
        >
          <List
            dataSource={o.succeeded}
            renderItem={(a) => (
              <List.Item key={a.app}>
                <AppLine a={a} />
              </List.Item>
            )}
          />
        </Card>
      )}
    </Space>
  )
}

/** 离职员工选择：按姓名搜索全部用户（含已停用；platform.user.list）。 */
function AnyUserSelect({
  value,
  onChange,
  initialLabel,
  ...rest
}: {
  value?: string
  onChange?: (v: string | undefined) => void
  initialLabel?: string | undefined
  id?: string
  placeholder?: string
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [query, setQuery] = useState('')
  const q = useQuery({
    queryKey: ['platform.user.list', 'handover', query],
    enabled: query.length > 0,
    queryFn: ({ signal }) => client.call<UserListOutput>('platform.user.list', { query, limit: 20 }, { signal }),
  })
  const options = (q.data?.items ?? []).map((u) => ({
    value: u.id,
    label: u.status === 'active' ? u.displayName : `${u.displayName}（${t('admin.user.statusName.disabled')}）`,
  }))
  if (value && initialLabel && !options.some((o) => o.value === value)) options.unshift({ value, label: initialLabel })
  return (
    <Select
      id={rest.id}
      style={{ width: '100%' }}
      showSearch={{ filterOption: false, onSearch: (s) => setQuery(s.trim()) }}
      value={value}
      onChange={(v) => onChange?.(v ?? undefined)}
      options={options}
      allowClear
      placeholder={rest.placeholder}
      loading={q.isFetching}
    />
  )
}

function HandoverStart({ onStarted }: { onStarted: (id: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const [search] = useSearchParams()
  const from = search.get('from') ?? undefined
  const [form] = Form.useForm<HandoverForm & { appMode: 'all' | 'some' }>()
  const [preview, setPreview] = useState<{ key: string; apps: HandoverPreviewApp[] }>()
  const fromUser = useQuery({
    queryKey: ['platform.user.get', from],
    enabled: !!from,
    queryFn: ({ signal }) => client.call<PlatformUser>('platform.user.get', { id: from }, { signal }),
  })
  const apps = useApps()
  const values = Form.useWatch([], form) as (HandoverForm & { appMode: 'all' | 'some' }) | undefined
  const names = useUserNames([values?.fromUser, values?.toUser])
  const current = values ? handoverInput(normalize(values), true) : undefined
  const key = JSON.stringify(current ?? {})
  const stale = preview !== undefined && preview.key !== key

  function normalize(v: HandoverForm & { appMode: 'all' | 'some' }): HandoverForm {
    return { ...v, apps: v.appMode === 'some' ? (v.apps ?? []) : undefined }
  }
  const fromName =
    fromUser.data && fromUser.data.id === values?.fromUser ? fromUser.data.displayName : names(values?.fromUser)
  const toName = names(values?.toUser)

  const doPreview = async () => {
    const v = await form.validateFields()
    const args = handoverInput(normalize(v), true)
    void run(async () => {
      // 预览是只读能力 platform.handover.preview（只按离职员工与应用范围统计）
      const out = await client.call<HandoverPreviewOutput>('platform.handover.preview', {
        userId: args.userId,
        ...(args.apps ? { apps: args.apps } : {}),
      })
      setPreview({ key: JSON.stringify(args), apps: out.apps })
    })
  }
  const submit = async () => {
    const v = await form.validateFields()
    void run(async () => {
      const out = await client.call<HandoverStartOutput>(
        'platform.user.handover',
        { ...handoverInput(normalize(v)) },
        idem(),
      )
      void message.success(t('handover.started'))
      setPreview(undefined)
      onStarted(out.id)
    })
  }
  if (from && fromUser.isPending) return <Skeleton active />
  return (
    <Card title={t('handover.start')}>
      <Form
        form={form}
        layout="vertical"
        initialValues={{
          fromUser: from,
          owner: true,
          tasks: true,
          shares: true,
          roleBindings: false,
          appMode: 'all',
        }}
      >
        <Row gutter={16}>
          <Col xs={24} md={12}>
            <Form.Item name="fromUser" label={t('handover.from')} rules={[{ required: true }]}>
              <AnyUserSelect placeholder={t('handover.fromPlaceholder')} initialLabel={fromUser.data?.displayName} />
            </Form.Item>
          </Col>
          <Col xs={24} md={12}>
            <Form.Item
              name="toUser"
              label={t('handover.to')}
              dependencies={['fromUser']}
              rules={[
                { required: true },
                ({ getFieldValue }) => ({
                  validator: (_r, v) =>
                    v && v === getFieldValue('fromUser')
                      ? Promise.reject(new Error(t('handover.sameUser')))
                      : Promise.resolve(),
                }),
              ]}
            >
              <UserSearchSelect placeholder={t('handover.toPlaceholder')} />
            </Form.Item>
          </Col>
        </Row>
        <Form.Item label={t('handover.content')} required>
          <Space orientation="vertical">
            {(['owner', 'tasks', 'shares', 'roleBindings'] as const).map((k) => (
              <Form.Item key={k} name={k} valuePropName="checked" noStyle>
                <Checkbox>
                  {t(`handover.${k}`)} <Typography.Text type="secondary">{t(`handover.${k}Hint`)}</Typography.Text>
                </Checkbox>
              </Form.Item>
            ))}
          </Space>
        </Form.Item>
        <Form.Item name="appMode" label={t('handover.apps')}>
          <Radio.Group
            options={[
              { value: 'all', label: t('handover.allApps') },
              { value: 'some', label: t('handover.someApps') },
            ]}
          />
        </Form.Item>
        {values?.appMode === 'some' && (
          <Form.Item name="apps" rules={[{ required: true, type: 'array', min: 1 }]}>
            <Select
              mode="multiple"
              aria-label={t('handover.pickApps')}
              placeholder={t('handover.pickApps')}
              loading={apps.isPending}
              options={(apps.data ?? []).map((a) => ({ value: a.key, label: a.name || a.key }))}
            />
          </Form.Item>
        )}
        <Space>
          <Button onClick={() => void doPreview()} loading={busy} data-action="handover-preview">
            {t('handover.preview')}
          </Button>
          <ConfirmButton
            type="primary"
            disabled={!preview || stale}
            loading={busy}
            data-action="handover-submit"
            confirm={{ title: t('handover.submitConfirm', { name: toName }) }}
            onConfirm={() => void submit()}
          >
            {t('handover.submit')}
          </ConfirmButton>
        </Space>
      </Form>
      {preview && (
        <div style={{ marginTop: tokens.space[6] }}>
          {stale && (
            <Alert type="info" showIcon title={t('handover.previewStale')} style={{ marginBottom: tokens.space[3] }} />
          )}
          <HandoverPreviewView apps={preview.apps} fromName={fromName} toName={toName} />
        </div>
      )}
    </Card>
  )
}

function HandoverDetail({ id, onBack }: { id: string; onBack: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, message } = useAction()
  const q = useQuery({
    queryKey: ['platform.handover.get', id],
    queryFn: ({ signal }) => client.call<Handover>('platform.handover.get', { id }, { signal }),
    refetchInterval: (query) => (query.state.data && !handoverRunning(query.state.data.status) ? false : 2000),
  })
  // 交接失败时看后台任务：已失败可重试原任务；仍在排队或执行说明队列正在自动重试
  const jobId = q.data?.status === 'failed' ? q.data.jobId : undefined
  const job = useQuery({
    queryKey: ['platform.job.get', jobId],
    enabled: !!jobId,
    retry: false,
    queryFn: ({ signal }) => client.call<JobItem>('platform.job.get', { id: jobId }, { signal }),
    refetchInterval: (query) =>
      query.state.data?.status === 'queued' || query.state.data?.status === 'running' ? 3000 : false,
  })
  const mode = q.data ? handoverRetryMode(q.data.status, job.data?.status) : 'none'
  const nameOf = useUserNames([q.data?.fromUser, q.data?.toUser])
  const [, setSearch] = useSearchParams()
  const retry = () =>
    void run(async () => {
      if (mode === 'retry' && jobId) {
        await client.call('platform.job.retry', { id: jobId }, idem())
        void message.success(t('handover.retried'))
        await qc.invalidateQueries({ queryKey: ['platform.job.get', jobId] })
        await qc.invalidateQueries({ queryKey: ['platform.handover.get', id] })
      } else if (q.data) {
        setSearch(new URLSearchParams({ from: q.data.fromUser }))
      }
    })
  return (
    <Card extra={<Button onClick={onBack}>{t('handover.back')}</Button>}>
      {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
      {mode === 'auto' && (
        <Alert type="info" showIcon style={{ marginBottom: tokens.space[3] }} title={t('handover.autoRetrying')} />
      )}
      {q.data ? (
        <HandoverReportView
          handover={q.data}
          nameOf={nameOf}
          {...(mode === 'retry' || mode === 'restart' ? { onRetry: retry, retryLabel: t(`handover.${mode}`) } : {})}
        />
      ) : (
        !q.error && <Skeleton active />
      )}
    </Card>
  )
}

function HandoverHistory({ onOpen }: { onOpen: (id: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const df = useDateTimeFormat()
  const q = useQuery({
    queryKey: ['platform.handover.list'],
    queryFn: ({ signal }) => client.call<HandoverListOutput>('platform.handover.list', {}, { signal }),
  })
  const items = q.data?.items ?? []
  const nameOf = useUserNames(items.flatMap((h) => [h.fromUser, h.toUser]))
  return (
    <Card title={t('handover.history')} style={{ marginTop: tokens.space[4] }}>
      <Table<Handover>
        rowKey="id"
        size="middle"
        loading={q.isPending}
        dataSource={items}
        pagination={false}
        locale={{
          emptyText: queryEmpty(
            q,
            <EmptyState
              size="compact"
              illustration="inbox"
              title={t('handover.historyEmpty')}
              description={t('handover.historyEmptyHint')}
            />,
          ),
        }}
        columns={[
          { key: 'from', title: t('handover.from'), render: (_, h) => nameOf(h.fromUser) },
          { key: 'to', title: t('handover.to'), render: (_, h) => nameOf(h.toUser) },
          { key: 'status', title: t('admin.user.status'), render: (_, h) => <HandoverStatusTag status={h.status} /> },
          { key: 'createdAt', title: t('handover.createdAt'), render: (_, h) => df.dateTime(h.createdAt) },
          {
            key: 'view',
            title: t('admin.actions'),
            render: (_, h) => (
              <Button size="small" onClick={() => onOpen(h.id)}>
                {t('handover.view')}
              </Button>
            ),
          },
        ]}
      />
    </Card>
  )
}

/** /admin/handover：离职交接（platform.user.handover 预览与执行、platform.handover.get / list；?from= 预填离职员工，?id= 查看一次交接）。 */
export function HandoverPage() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const [search, setSearch] = useSearchParams()
  const id = search.get('id')
  return (
    <AdminPage title={t('handover.title')} description={t('handover.subtitle')}>
      {id ? (
        <HandoverDetail
          id={id}
          onBack={() => {
            setSearch(new URLSearchParams())
            void qc.invalidateQueries({ queryKey: ['platform.handover.list'] })
          }}
        />
      ) : (
        <>
          <HandoverStart
            key={search.get('from') ?? ''}
            onStarted={(nid) => setSearch(new URLSearchParams({ id: nid }))}
          />
          <HandoverHistory onOpen={(hid) => setSearch(new URLSearchParams({ id: hid }))} />
        </>
      )}
    </AdminPage>
  )
}
