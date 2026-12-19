// 角色与权限：权限矩阵（第 12.2 节、第 14.7 节第 3 步、第 8.4–8.5 节）。编辑的是草稿，每次勾选即保存（触发测试版同步）。

import { PlusOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, Toolbar, tokens } from '@zeokeel/ui'
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Form,
  Input,
  Modal,
  Segmented,
  Select,
  Skeleton,
  Table,
  Tag,
  Tooltip,
} from 'antd'
import { type ReactNode, useState } from 'react'
import { useAction } from '../../shared/useAction.ts'
import { loadSource, saveSource } from '../modeling/session.ts'
import {
  addRole,
  MATRIX_ACTIONS,
  MATRIX_SCOPES,
  type MatrixAction,
  type MatrixObject,
  type MatrixScope,
  type PermissionMatrix,
  permissionMatrix,
  setPermission,
  setScope,
} from './permissions.ts'

/** 权限矩阵视图：所选角色 × 对象（显示名）× 查看 / 新建 / 编辑 / 删除 + 数据范围。 */
export function PermissionMatrixView({
  matrix,
  selected,
  busy,
  onRole,
  onToggle,
  onScope,
}: {
  matrix: PermissionMatrix
  /** 选中的角色名（默认第一个）。 */
  selected?: string | undefined
  busy?: boolean
  onRole?: (role: string) => void
  onToggle: (object: string, action: MatrixAction, granted: boolean) => void
  onScope: (object: string, scope: MatrixScope) => void
}) {
  const { t } = useTranslation()
  const current = matrix.roles.find((r) => r.name === selected) ?? matrix.roles[0]
  if (!current) return <EmptyState size="inline" illustration="list" title={t('appRoles.matrix.noRoles')} />
  const lockedTip = t('appRoles.matrix.locked')
  return (
    <div data-zk="permission-matrix" data-role={current.name}>
      {matrix.roles.length > 1 && (
        <Toolbar>
          <Segmented
            value={current.name}
            onChange={(v) => onRole?.(String(v))}
            options={matrix.roles.map((r) => ({ value: r.name, label: r.title }))}
          />
        </Toolbar>
      )}
      <Table<MatrixObject>
        rowKey="name"
        size="small"
        pagination={false}
        dataSource={matrix.objects}
        locale={{ emptyText: t('appRoles.matrix.noObjects') }}
        columns={[
          {
            title: t('appRoles.matrix.object'),
            key: 'object',
            render: (_: unknown, o) => (
              <span>
                {o.title}
                {matrix.cell(current.name, o.name).extra && (
                  <Tooltip title={t('appRoles.matrix.extraHint')}>
                    <Tag style={{ marginInlineStart: tokens.space[2] }}>{t('appRoles.matrix.extra')}</Tag>
                  </Tooltip>
                )}
              </span>
            ),
          },
          ...MATRIX_ACTIONS.map((a) => ({
            title: t(`appRoles.matrix.actions.${a}`),
            key: a,
            width: 72,
            align: 'center' as const,
            render: (_: unknown, o: MatrixObject) => {
              const c = matrix.cell(current.name, o.name)
              const box = (
                <Checkbox
                  checked={c.actions[a]}
                  disabled={busy || c.locked}
                  aria-label={`${o.title} ${t(`appRoles.matrix.actions.${a}`)}`}
                  data-perm={`${o.name}.${a}`}
                  onChange={(e) => onToggle(o.name, a, e.target.checked)}
                />
              )
              return c.locked ? <Tooltip title={lockedTip}>{box}</Tooltip> : box
            },
          })),
          {
            title: t('appRoles.matrix.scope'),
            key: 'scope',
            width: 170,
            render: (_: unknown, o) => {
              const c = matrix.cell(current.name, o.name)
              const fixed = c.locked || c.scope === 'custom'
              const sel = (
                <Select
                  size="small"
                  style={{ width: tokens.control.width.sm }}
                  value={c.scope}
                  disabled={busy || fixed}
                  aria-label={`${o.title} ${t('appRoles.matrix.scope')}`}
                  onChange={(v) => onScope(o.name, v as MatrixScope)}
                  options={[...MATRIX_SCOPES, ...(c.scope === 'custom' ? (['custom'] as const) : [])].map((s) => ({
                    value: s,
                    label: t(`appRoles.matrix.scopes.${s}`),
                  }))}
                />
              )
              return fixed ? <Tooltip title={lockedTip}>{sel}</Tooltip> : sel
            },
          },
        ]}
      />
    </div>
  )
}

/** 权限矩阵卡片：读取草稿（无草稿时从正式版开始），勾选后保存草稿。 */
export function RolePermissions({ app }: { app: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [role, setRole] = useState<string>()
  const [creating, setCreating] = useState(false)
  const [draftRole, setDraftRole] = useState({ name: '', title: '' })
  const loaded = useQuery({ queryKey: ['modeling.source', app], queryFn: () => loadSource(client, app) })

  // 保存整份源文本；与建模页相同，刷新构建工作室的草稿、同步状态与变更数
  const persist = (edit: (source: string) => string) =>
    run(async () => {
      const current = loaded.data?.source ?? ''
      const next = edit(current)
      if (next === current) return
      const r = await saveSource(client, app, next)
      qc.setQueryData(['modeling.source', app], { source: r.source, fromDraft: true })
      void qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith('builder.') })
      const n = r.diagnostics.filter((d) => d.severity === 'error').length
      if (n) void message.warning(t('appRoles.matrix.savedInvalid', { count: n }))
      else void message.success(t('appRoles.matrix.saved'))
    })

  let body: ReactNode
  if (loaded.error) body = <Alert type="error" showIcon title={errorText(t, loaded.error)} />
  else if (!loaded.data) body = <Skeleton active />
  else {
    const matrix = permissionMatrix(loaded.data.source)
    const current = matrix.roles.some((r) => r.name === role) ? role : matrix.roles[0]?.name
    body = (
      <PermissionMatrixView
        matrix={matrix}
        selected={current}
        busy={busy}
        onRole={setRole}
        onToggle={(object, action, granted) =>
          current && void persist((s) => setPermission(s, current, object, action, granted))
        }
        onScope={(object, scope) => current && void persist((s) => setScope(s, current, object, scope))}
      />
    )
  }
  return (
    <Card
      title={t('appRoles.matrix.title')}
      style={{ marginBottom: tokens.space[4] }}
      extra={
        <Button icon={<PlusOutlined />} disabled={!loaded.data} onClick={() => setCreating(true)}>
          {t('appRoles.matrix.newRole')}
        </Button>
      }
    >
      <Alert type="info" showIcon title={t('appRoles.matrix.hint')} style={{ marginBottom: tokens.space[3] }} />
      {body}
      <Modal
        okText={t('common.create')}
        open={creating}
        title={t('appRoles.matrix.newRole')}
        onCancel={() => setCreating(false)}
        okButtonProps={{ disabled: !draftRole.name || !draftRole.title }}
        confirmLoading={busy}
        onOk={() =>
          void persist((s) => addRole(s, draftRole.name, draftRole.title)).then((ok) => {
            if (!ok) return
            setRole(draftRole.name)
            setCreating(false)
            setDraftRole({ name: '', title: '' })
          })
        }
      >
        <Form layout="vertical">
          <Form.Item label={t('appRoles.matrix.roleTitle')}>
            <Input
              value={draftRole.title}
              aria-label={t('appRoles.matrix.roleTitle')}
              onChange={(e) => setDraftRole((d) => ({ ...d, title: e.target.value }))}
            />
          </Form.Item>
          <Form.Item label={t('appRoles.matrix.roleName')} help={t('appRoles.matrix.roleNameHelp')}>
            <Input
              value={draftRole.name}
              aria-label={t('appRoles.matrix.roleName')}
              onChange={(e) => setDraftRole((d) => ({ ...d, name: e.target.value.trim() }))}
            />
          </Form.Item>
        </Form>
      </Modal>
    </Card>
  )
}
