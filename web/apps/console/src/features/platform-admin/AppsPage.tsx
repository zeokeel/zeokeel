import { useQueryClient } from '@tanstack/react-query'
import { type AppCreateInput, type AppItem, type AppJobOutput, type AppStatus, hasAbility } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import { type AppStageInput, appStage, ErrorState, RowActions, StatusTag, type StatusTone } from '@zeokeel/ui'
import { Alert, Button, Card, Checkbox, Form, Input, Modal, Space, Table } from 'antd'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { APPS_QUERY_KEY, useApps } from '../../shared/apps.ts'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { AppImportDialog } from './AppImportDialog.tsx'
import { OwnerCountCell, TakeoverDialog } from './AppOwnership.tsx'

export type AppAction = 'enable' | 'disable' | 'export' | 'delete'

/** 各状态下可执行的操作：创建中、删除中、已删除的应用不能操作。 */
export function appActions(status: AppStatus | (string & {})): AppAction[] {
  if (status === 'active') return ['disable', 'export', 'delete']
  if (status === 'disabled') return ['enable', 'export', 'delete']
  return []
}

/** 行操作：外露最常用的 "构建"（进入构建工作室），打开站点、启停、导出、删除收进 "⋯"（ADR-140）。 */
export type AppRowAction = AppAction | 'build' | 'open'

export function appRowActions(status: AppStatus | (string & {})): AppRowAction[] {
  const ops = appActions(status)
  if (ops.length === 0) return []
  return ['build', ...(status === 'active' ? (['open'] as const) : []), ...ops]
}

const APP_KEY = /^[a-z][a-z0-9]{1,23}$/

/** 应用 key：小写字母开头，小写字母与数字，2–24 个字符（后端 platform/apps.go appKeySchema）。 */
export const validAppKey = (key: string) => APP_KEY.test(key)

export interface AppCreateForm {
  key: string
  name: string
  template?: string
}

export function appCreateInput(f: AppCreateForm): AppCreateInput {
  const out: AppCreateInput = { key: f.key.trim(), name: f.name.trim() }
  const tpl = f.template?.trim()
  if (tpl) out.template = tpl
  return out
}

/** 与工作台、我的应用的应用卡片同一配色（AppCard）。 */
const STAGE_TONE: Record<string, StatusTone> = {
  live: 'success',
  pending: 'warning',
  building: 'processing',
  disabled: 'neutral',
  provisioning: 'neutral',
  deleting: 'warning',
  deleted: 'error',
}

/** 状态列：与工作台、我的应用一致显示阶段（已上线 / 待发布 / 构建中 / 创建中 / 已停用），删除中、已删除单独显示。 */
function AppStatusTag({ app }: { app: AppItem }) {
  const { t } = useTranslation()
  if (app.status === 'deleting' || app.status === 'deleted')
    return (
      <StatusTag tone={STAGE_TONE[app.status] ?? 'neutral'} dot>
        {t(`system.appStatus.${app.status}`)}
      </StatusTag>
    )
  const s = appStage(app as AppStageInput)
  return (
    <StatusTag tone={STAGE_TONE[s] ?? 'neutral'} dot>
      {t(`zk.app.${s}`)}
    </StatusTag>
  )
}

/** 应用列表视图：名称按纯文本显示。 */
export function AppTable({
  items,
  loading,
  busy,
  onAction,
  onTakeover,
}: {
  items: AppItem[]
  loading?: boolean
  busy?: boolean
  onAction: (app: AppItem, action: AppAction) => void
  /** "接管应用"（platform.app.assign_owner，ADR-235）；提供时在行操作中显示。 */
  onTakeover?: (app: AppItem) => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const navigate = useNavigate()
  // 负责人人数只对平台管理员 / 审计员返回；没有时不显示该列
  const showOwners = items.some((a) => a.ownerCount !== undefined)
  return (
    <Table<AppItem>
      rowKey="key"
      loading={loading}
      dataSource={items}
      pagination={false}
      columns={[
        {
          title: t('ops.name'),
          dataIndex: 'name',
          render: (n: string, a) => (a.status === 'active' ? <Link to={`/apps/${a.key}`}>{n}</Link> : n),
        },
        { title: t('appsAdmin.key'), dataIndex: 'key' },
        { title: t('ops.status'), key: 'status', render: (_: unknown, a) => <AppStatusTag app={a} /> },
        ...(showOwners
          ? [
              {
                title: t('appOwnership.owners'),
                key: 'owners',
                render: (_: unknown, a: AppItem) => <OwnerCountCell count={a.ownerCount} />,
              },
            ]
          : []),
        { title: t('ops.createdAt'), dataIndex: 'createdAt', render: (v?: string) => dt(v) },
        {
          title: t('ops.actions'),
          key: 'ops',
          render: (_: unknown, a) => (
            <RowActions
              actions={[
                ...appRowActions(a.status).map((act) => ({
                  key: act,
                  label: t(`appsAdmin.${act}`),
                  action: `app-${act}`,
                  disabled: busy && act !== 'build' && act !== 'open',
                  danger: act === 'delete',
                  ...(act === 'disable' ? { confirm: { title: t('appsAdmin.disableConfirm') } } : {}),
                  onClick: () => {
                    const key = encodeURIComponent(a.key)
                    if (act === 'build') navigate(`/studio/${key}`)
                    else if (act === 'open') window.open(`/a/${key}/`, '_blank', 'noopener')
                    else onAction(a, act)
                  },
                })),
                ...(onTakeover && a.status !== 'deleting' && a.status !== 'deleted' && a.status !== 'provisioning'
                  ? [
                      {
                        key: 'takeover',
                        label: t('appOwnership.takeover'),
                        action: 'app-takeover',
                        danger: true,
                        disabled: !!busy,
                        onClick: () => onTakeover(a),
                      },
                    ]
                  : []),
              ]}
            />
          ),
        },
      ]}
    />
  )
}

/**
 * /admin/apps：应用管理（platform.app.list / create / enable / disable / export / import / delete，第 10.13 节；导入见 ADR-122）。
 * 写操作为 high / critical，由后端返回 428 后在确认对话框中确认；建库、导出、删除为后台任务，进度见 /me/jobs。
 */
export function AppsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [creating, setCreating] = useState(false)
  const [importing, setImporting] = useState(false)
  const [deleting, setDeleting] = useState<AppItem | null>(null)
  const [takeover, setTakeover] = useState<AppItem | null>(null)
  // "接管应用" 只对平台管理员（权限集 admin.app.takeover，ADR-235）
  const canTakeover = hasAbility(usePermissionSet(), 'admin.app.takeover')
  const [backup, setBackup] = useState(true)
  const [form] = Form.useForm<AppCreateForm>()
  const q = useApps()
  const refresh = () => qc.invalidateQueries({ queryKey: APPS_QUERY_KEY })
  const jobStarted = (jobId: string) =>
    void message.success(
      <span>
        {t('appsAdmin.jobStarted')} <Link to="/me/jobs">{jobId.slice(0, 8)}</Link>
      </span>,
    )

  const create = async () => {
    const v = await form.validateFields()
    await run(async () => {
      const out = await client.call<AppJobOutput>('platform.app.create', { ...appCreateInput(v) }, idem())
      jobStarted(out.jobId)
      setCreating(false)
      form.resetFields()
      await refresh()
    })
  }

  const act = (a: AppItem, action: AppAction) => {
    if (action === 'delete') {
      setBackup(true)
      setDeleting(a)
      return
    }
    void run(async () => {
      const out = await client.call<{ jobId?: string }>(`platform.app.${action}`, { key: a.key }, idem())
      if (out.jobId) jobStarted(out.jobId)
      else void message.success(t('ops.saved'))
      await refresh()
    })
  }

  const remove = () =>
    void run(async () => {
      if (!deleting) return
      const out = await client.call<AppJobOutput>(
        'platform.app.delete',
        { key: deleting.key, exportBackup: backup },
        idem(),
      )
      jobStarted(out.jobId)
      setDeleting(null)
      await refresh()
    })

  return (
    <AdminPage
      title={t('admin.apps')}
      actions={
        <Space>
          <Button data-action="import-app" onClick={() => setImporting(true)}>
            {t('appBundle.import')}
          </Button>
          <Button type="primary" data-action="create-app" onClick={() => setCreating(true)}>
            {t('adminNew.app')}
          </Button>
        </Space>
      }
    >
      <Card>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {q.error && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <AppTable
            items={q.data ?? []}
            loading={q.isPending}
            busy={busy}
            onAction={act}
            {...(canTakeover ? { onTakeover: setTakeover } : {})}
          />
        )}
        <Modal
          okText={t('common.create')}
          open={creating}
          title={t('adminNew.app')}
          onCancel={() => setCreating(false)}
          onOk={() => void create()}
          confirmLoading={busy}
          destroyOnHidden
        >
          <Form form={form} layout="vertical">
            <Form.Item
              name="key"
              label={t('appsAdmin.key')}
              extra={t('appsAdmin.keyHint')}
              rules={[
                {
                  validator: (_r, v?: string) =>
                    validAppKey(v ?? '') ? Promise.resolve() : Promise.reject(new Error(t('appsAdmin.keyInvalid'))),
                },
              ]}
            >
              <Input />
            </Form.Item>
            <Form.Item name="name" label={t('ops.name')} rules={[{ required: true, max: 100 }]}>
              <Input />
            </Form.Item>
            <Form.Item name="template" label={t('appsAdmin.template')} extra={t('appsAdmin.templateHint')}>
              <Input />
            </Form.Item>
          </Form>
        </Modal>
        {takeover && <TakeoverDialog app={takeover} onClose={() => setTakeover(null)} />}
        <AppImportDialog
          open={importing}
          onClose={() => setImporting(false)}
          onStarted={(jobId) => {
            jobStarted(jobId)
            void refresh()
          }}
        />
        <Modal
          okText={t('appsAdmin.delete')}
          open={deleting !== null}
          title={t('appsAdmin.delete')}
          onCancel={() => setDeleting(null)}
          onOk={remove}
          okButtonProps={{ danger: true }}
          confirmLoading={busy}
        >
          <Space orientation="vertical">
            <Alert type="error" showIcon title={t('appsAdmin.deleteConfirm', { name: deleting?.name ?? '' })} />
            <Checkbox checked={backup} onChange={(e) => setBackup(e.target.checked)}>
              {t('appsAdmin.exportBackup')}
            </Checkbox>
          </Space>
        </Modal>
      </Card>
    </AdminPage>
  )
}
