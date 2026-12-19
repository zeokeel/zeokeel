import type { AppCreateInput, AppItem, AppStatus } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { type AppStageInput, appStage, RowActions, StatusTag, type StatusTone } from '@zeokeel/ui'
import { Table } from 'antd'
import { Link, useNavigate } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { OwnerCountCell } from './AppOwnership.tsx'

// 应用列表视图与应用操作的纯逻辑；页面本身见 AppsHub.tsx（/apps 与 /admin/apps 同一页面，ADR-486）。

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
