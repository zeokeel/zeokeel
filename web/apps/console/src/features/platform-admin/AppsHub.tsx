import { AppstoreOutlined, UnorderedListOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import { type AppItem, type AppItemV2, type AppJobOutput, type AppStatus, hasAbility } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import {
  AppCard,
  type AppStage,
  appStage,
  EmptyState,
  ErrorState,
  LinkButton,
  PageHeader,
  RowActions,
  tokens,
} from '@zeokeel/ui'
import { Alert, Button, Card, Checkbox, Form, Input, Modal, Segmented, Skeleton, Space } from 'antd'
import { type ReactNode, useState } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'
import { APPS_QUERY_KEY, useApps } from '../../shared/apps.ts'
import { useRecent } from '../../shared/recent.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { byRecentActivity, cardLinks, searchConsole } from '../../shared/workbenchLogic.ts'
import { useConsoleContext } from '../../shell/useConsole.ts'
import { AppImportDialog } from './AppImportDialog.tsx'
import { TakeoverDialog } from './AppOwnership.tsx'
import { type AppAction, type AppCreateForm, AppTable, appActions, appCreateInput, validAppKey } from './AppsPage.tsx'

// 统一的应用页（ADR-486）：/apps（卡片）与 /admin/apps（列表）是同一个页面、同一套操作，只是默认视图不同。
// 普通用户只看到自己能用的应用与 "打开 / 构建"；平台管理员在同一页上多出启停、导出、删除、接管、导入与按标识创建。

export type AppsViewMode = 'cards' | 'list'

/** 视图取 URL `?view=`（cards / list），否则取路由默认。 */
export function appsView(search: string, fallback: AppsViewMode): AppsViewMode {
  const v = new URLSearchParams(search).get('view')
  return v === 'cards' || v === 'list' ? v : fallback
}

export type HubFilter = 'all' | 'building' | 'pending' | 'live' | 'disabled'

/** 阶段筛选项：管理员多一个 "已停用"（停用的应用只有管理员能重新启用）。 */
export function hubFilters(manager: boolean): HubFilter[] {
  const base: HubFilter[] = ['all', 'building', 'pending', 'live']
  return manager ? [...base, 'disabled'] : base
}

/** 按阶段与关键字筛选（创建中只在 "全部" 中出现）。 */
export function filterApps<T extends AppItemV2>(apps: readonly T[], filter: HubFilter, q: string): T[] {
  const byText = q.trim() ? searchConsole(q, apps, []).apps : [...apps]
  return filter === 'all' ? byText : byText.filter((a) => appStage(a) === (filter as AppStage))
}

export type ManageAction = AppAction | 'takeover'

/** 卡片 "⋯" 里的管理操作（"打开 / 构建" 已在卡片上外露）。 */
export function manageActions(status: AppStatus | (string & {}), canTakeover: boolean): ManageAction[] {
  const ops: ManageAction[] = appActions(status)
  return ops.length > 0 && canTakeover ? [...ops, 'takeover'] : ops
}

export interface AppManage {
  canTakeover: boolean
  busy?: boolean
  onAction: (app: AppItem, action: AppAction) => void
  onTakeover?: (app: AppItem) => void
}

function ManageMenu({ app, manage }: { app: AppItem; manage: AppManage }) {
  const { t } = useTranslation()
  return (
    <RowActions
      inline={0}
      actions={manageActions(app.status, manage.canTakeover).map((act) => ({
        key: act,
        label: t(act === 'takeover' ? 'appOwnership.takeover' : `appsAdmin.${act}`),
        action: `app-${act}`,
        disabled: !!manage.busy,
        danger: act === 'delete' || act === 'takeover',
        ...(act === 'disable' ? { confirm: { title: t('appsAdmin.disableConfirm') } } : {}),
        onClick: () => (act === 'takeover' ? manage.onTakeover?.(app) : manage.onAction(app, act)),
      }))}
    />
  )
}

/** 卡片视图；传 manage 时每张卡片右上角带管理菜单。 */
export function AppsGrid({ apps, manage }: { apps: readonly AppItemV2[]; manage?: AppManage }) {
  const perms = usePermissionSet()
  return (
    <div className="zk-grid">
      {apps.map((a) => (
        <AppCard
          key={a.key}
          app={a}
          {...cardLinks(a, perms)}
          {...(manage ? { extra: <ManageMenu app={a as AppItem} manage={manage} /> } : {})}
        />
      ))}
    </div>
  )
}

/** 管理操作的状态与对话框（platform.app.create / enable / disable / export / import / delete / assign_owner）。 */
function useAppManage(): {
  manage: AppManage
  openCreate: () => void
  openImport: () => void
  dialogs: ReactNode
} {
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

  const onAction = (a: AppItem, action: AppAction) => {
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

  const dialogs = (
    <>
      <Modal
        okText={t('common.create')}
        open={creating}
        title={t('appsHub.createBlank')}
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
    </>
  )
  return {
    manage: { canTakeover, busy, onAction, ...(canTakeover ? { onTakeover: setTakeover } : {}) },
    openCreate: () => setCreating(true),
    openImport: () => setImporting(true),
    dialogs,
  }
}

const FILTER_LABEL: Record<HubFilter, string> = {
  all: 'workbench.filterAll',
  building: 'workbench.filterBuilding',
  pending: 'workbench.filterPending',
  live: 'workbench.filterLive',
  disabled: 'appsHub.filterDisabled',
}

/** 应用页：卡片 / 列表两种视图，同一套筛选与操作。 */
export function AppsHub({ defaultView }: { defaultView: AppsViewMode }) {
  const { t } = useTranslation()
  const ctx = useConsoleContext()
  const perms = usePermissionSet()
  const manager = hasAbility(perms, 'admin.apps')
  const apps = useApps()
  const recent = useRecent()
  const location = useLocation()
  const [, setParams] = useSearchParams()
  const view = manager ? appsView(location.search, defaultView) : 'cards'
  const [q, setQ] = useState('')
  const [filter, setFilter] = useState<HubFilter>('all')
  const { manage, openCreate, openImport, dialogs } = useAppManage()
  const list = byRecentActivity((apps.data ?? []) as AppItemV2[], recent.items)
  const shown = filterApps(list, filter, q)
  const builder = ctx.canBuild || manager
  const setView = (v: AppsViewMode) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        n.set('view', v)
        return n
      },
      { replace: true },
    )

  const actions = (
    <Space wrap>
      {manager && (
        <>
          <Button data-action="import-app" onClick={openImport}>
            {t('appBundle.import')}
          </Button>
          <Button data-action="create-app" onClick={openCreate}>
            {t('appsHub.createBlank')}
          </Button>
        </>
      )}
      {ctx.canCreate && (
        <LinkButton to="/new" type="primary">
          {t('shell.newApp')}
        </LinkButton>
      )}
    </Space>
  )

  const body =
    apps.error && apps.data === undefined ? (
      <div className="zk-section">
        <ErrorState error={apps.error} onRetry={() => void apps.refetch()} />
      </div>
    ) : apps.isPending ? (
      <Skeleton active />
    ) : list.length === 0 ? (
      <div className="zk-section">
        {builder ? (
          <EmptyState
            size="large"
            illustration="apps"
            title={t('workbench.emptyBuilder')}
            description={t('workbench.emptyBuilderHint')}
            action={
              ctx.canCreate ? (
                <LinkButton to="/new" type="primary" size="large">
                  {t('shell.newApp')}
                </LinkButton>
              ) : undefined
            }
            secondary={
              <LinkButton to="/templates" size="large">
                {t('workbench.browseTemplates')}
              </LinkButton>
            }
          />
        ) : (
          <EmptyState
            size="large"
            illustration="apps"
            title={t('workbench.emptyUser')}
            description={t('workbench.emptyUserHint')}
          />
        )}
      </div>
    ) : shown.length === 0 ? (
      <div className="zk-section">
        <EmptyState
          illustration="search"
          title={t('workbench.noMatch')}
          description={t('workbench.noMatchHint')}
          action={
            <Button
              onClick={() => {
                setQ('')
                setFilter('all')
              }}
            >
              {t('workbench.clearFilter')}
            </Button>
          }
        />
      </div>
    ) : view === 'list' ? (
      <Card>
        <AppTable
          items={shown as AppItem[]}
          busy={manage.busy}
          onAction={manage.onAction}
          {...(manage.onTakeover ? { onTakeover: manage.onTakeover } : {})}
        />
      </Card>
    ) : (
      <AppsGrid apps={shown} {...(manager ? { manage } : {})} />
    )

  return (
    <div className="zk-container-wide" data-page="my-apps" data-view={view}>
      <PageHeader
        title={t(manager ? 'appsHub.title' : 'workbench.allAppsTitle')}
        description={t(manager ? 'appsHub.hint' : 'workbench.allAppsHint')}
        actions={actions}
      />
      {list.length > 0 && (
        <div
          style={{
            display: 'flex',
            gap: tokens.space[3],
            alignItems: 'center',
            flexWrap: 'wrap',
            marginBottom: tokens.space[4],
          }}
        >
          {builder && (
            <Segmented<HubFilter>
              value={filter}
              onChange={setFilter}
              options={hubFilters(manager).map((f) => ({ value: f, label: t(FILTER_LABEL[f]) }))}
            />
          )}
          <Input.Search
            allowClear
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder={t('workbench.appsSearch')}
            aria-label={t('workbench.appsSearch')}
            style={{ width: tokens.control.width.lg }}
          />
          {manager && (
            <Segmented<AppsViewMode>
              data-action="apps-view"
              style={{ marginInlineStart: 'auto' }}
              value={view}
              onChange={setView}
              options={[
                { value: 'cards', icon: <AppstoreOutlined />, title: t('appsHub.viewCards') },
                { value: 'list', icon: <UnorderedListOutlined />, title: t('appsHub.viewList') },
              ]}
            />
          )}
        </div>
      )}
      {body}
      {manager && dialogs}
    </div>
  )
}

/** /apps：默认卡片视图。 */
export function MyAppsPage() {
  return <AppsHub defaultView="cards" />
}

/** /admin/apps：同一页面，默认列表视图（管理员从后台进入时更适合逐行管理）。 */
export function AppsPage() {
  return <AppsHub defaultView="list" />
}
