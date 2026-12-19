import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  hasAbility,
  type OrgUser,
  type PlatformUser,
  primaryPosition,
  type UserDisableOutput,
  type UserListOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe, usePermissionSet } from '@zeokeel/renderer'
import { queryEmpty, RowActions, StatusTag, Toolbar, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { App, Button, Card, Drawer, Form, Input, Modal, Radio, Select, Space, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { DepartmentSelect, UserSearchSelect, useOrgTree } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { DelegateManager } from '../me/DelegatePage.tsx'
import { UserLoginSessions } from '../me/LoginSessions.tsx'
import { AdminPage } from './AdminPage.tsx'
import { AdminScopeBanner } from './AdminScopeBanner.tsx'
import { UserAppAccess } from './AppOwnership.tsx'
import { useAdminScope } from './adminScope.ts'
import { type LineUser, reportingLine, type UserPositionRow, userPositionsInput } from './org.ts'
import { usePositions } from './PositionsPage.tsx'
import { UserRuntimeLimits } from './RuntimeLimitsCard.tsx'
import { type UserAction, type UserForm, userActionBlocks, userCreateInput, userUpdatePatch } from './users.ts'

const USERS_KEY = 'platform.user.list'

type UserDepartment = { id: string; name: string; isPrimary?: boolean; title?: string | null }

/** 所属部门列：没有部门时显示「未分配部门」（与岗位「未分配岗位」一致）。 */
export function UserDepartmentsCell({ departments }: { departments: readonly UserDepartment[] }) {
  const { t } = useTranslation()
  if (departments.length === 0) {
    return <Typography.Text type="secondary">{t('orgUser.noDepartment')}</Typography.Text>
  }
  return (
    <>
      {departments.map((d) => (
        <StatusTag key={d.id} tone={d.isPrimary ? 'processing' : 'neutral'}>
          {d.title ? `${d.name} · ${d.title}` : d.name}
        </StatusTag>
      ))}
    </>
  )
}

/** 汇报线：直属上级逐级向上（第一个为直属上级）。 */
export function ReportingLineView({ line }: { line: Pick<LineUser, 'id' | 'displayName'>[] }) {
  const { t } = useTranslation()
  if (line.length === 0) return <Typography.Text type="secondary">{t('orgUser.reportingLineEmpty')}</Typography.Text>
  return (
    <Space wrap size={4} data-zk="reporting-line">
      {line.map((u, i) => (
        <span key={u.id}>
          {i > 0 && <Typography.Text type="secondary">{' → '}</Typography.Text>}
          <StatusTag tone={i === 0 ? 'processing' : 'neutral'}>{u.displayName}</StatusTag>
        </span>
      ))}
    </Space>
  )
}

/** 从 managerId 开始逐级取上级（platform.user.get，至多 8 层；遇到循环停止）。 */
function useReportingLine(managerId: string | null | undefined) {
  const client = useApiClient()
  return useQuery({
    queryKey: ['platform.user.reportingLine', managerId],
    enabled: !!managerId,
    staleTime: 60_000,
    queryFn: async ({ signal }) => {
      const seen = new Map<string, LineUser>()
      let id = managerId ?? undefined
      for (let i = 0; id && !seen.has(id) && i < 8; i++) {
        const u = await client.call<PlatformUser>('platform.user.get', { id }, { signal })
        seen.set(u.id, { id: u.id, displayName: u.displayName, managerId: u.managerId })
        id = u.managerId ?? undefined
      }
      return reportingLine(managerId, (x) => seen.get(x))
    },
  })
}

const positionRows = (u: OrgUser): UserPositionRow[] =>
  (u.positions ?? []).map((p) => ({
    positionId: p.positionId,
    departmentId: p.departmentId ?? undefined,
    isPrimary: p.isPrimary,
  }))

const samePositions = (a: UserPositionRow[], b: UserPositionRow[]) =>
  JSON.stringify(userPositionsInput('', a).positions) === JSON.stringify(userPositionsInput('', b).positions)

type Dialog = { mode: 'create' } | { mode: 'edit'; user: OrgUser } | { mode: 'password'; user: PlatformUser }

type UserFormValues = UserForm & { positions?: UserPositionRow[] }

/** /admin/users：用户管理（platform.user.list / create / update / disable / enable / reset_password / revoke_sessions）。 */
export function UsersPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const { modal } = App.useApp()
  const [filter, setFilter] = useState<{ query: string; status?: string; departmentId?: string }>({ query: '' })
  const [dialog, setDialog] = useState<Dialog>()
  // 管理员替该员工设置审批委托（platform.delegate.* 带 userId）
  const [delegateFor, setDelegateFor] = useState<PlatformUser>()
  // 人员详情 "应用与角色"（platform.user.app_access，ADR-239）
  const [accessFor, setAccessFor] = useState<PlatformUser>()
  const [sessionsFor, setSessionsFor] = useState<PlatformUser>()
  // 员工资源限额（ADR-462）：只有平台管理员可设置，分级管理员看不到入口
  const [limitsFor, setLimitsFor] = useState<PlatformUser>()
  const perms = usePermissionSet()
  const [form] = Form.useForm<UserFormValues>()
  const navigate = useNavigate()
  const positions = usePositions(true)
  const scope = useAdminScope()
  const [pwForm] = Form.useForm<{ password: string }>()
  const me = useMe()
  const df = useDateTimeFormat()

  const list = useInfiniteQuery({
    queryKey: [USERS_KEY, filter],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => {
      const args: Record<string, unknown> = { limit: 50 }
      if (filter.query) args.query = filter.query
      if (filter.status) args.status = filter.status
      if (filter.departmentId) args.departmentId = filter.departmentId
      if (pageParam) args.cursor = pageParam
      return client.call<UserListOutput>('platform.user.list', args, { signal })
    },
    getNextPageParam: (last) => last.nextCursor || undefined,
  })

  const done = async () => {
    void message.success(t('admin.saved'))
    setDialog(undefined)
    await qc.invalidateQueries({ queryKey: [USERS_KEY] })
  }

  const open = (d: Dialog) => {
    setDialog(d)
    form.resetFields()
    pwForm.resetFields()
    if (d.mode === 'edit') {
      const u = d.user
      form.setFieldsValue({
        username: u.username,
        displayName: u.displayName,
        email: u.email ?? '',
        phone: u.phone ?? '',
        managerId: u.managerId ?? undefined,
        departmentIds: u.departments.map((x) => x.id),
        primaryDepartmentId: u.departments.find((x) => x.isPrimary)?.id,
        positions: positionRows(u),
      })
    }
  }

  const submit = async () => {
    if (!dialog) return
    if (dialog.mode === 'password') {
      const v = await pwForm.validateFields()
      void run(async () => {
        await client.call('platform.user.reset_password', { id: dialog.user.id, password: v.password }, idem())
        await done()
      })
      return
    }
    const v = await form.validateFields()
    void run(async () => {
      // isPrimary 不是登记的表单项，validateFields 的结果中没有它：从表单仓库取完整的行
      const rows = (form.getFieldValue('positions') ?? []) as UserPositionRow[]
      if (dialog.mode === 'create') {
        const created = await client.call<{ id: string }>('platform.user.create', { ...userCreateInput(v) }, idem())
        if (rows.some((r) => r.positionId) && created?.id)
          await client.call('platform.user.set_positions', { ...userPositionsInput(created.id, rows) }, idem())
      } else {
        const patch = userUpdatePatch(dialog.user, v)
        if (Object.keys(patch).length > 1) await client.call('platform.user.update', { ...patch }, idem())
        if (!samePositions(rows, positionRows(dialog.user)))
          await client.call('platform.user.set_positions', { ...userPositionsInput(dialog.user.id, rows) }, idem())
      }
      await done()
    })
  }

  const simple = (cap: string, u: PlatformUser) =>
    void run(async () => {
      const out = await client.call<UserDisableOutput | undefined>(cap, { id: u.id }, idem())
      await done()
      // 停用后建议离职交接：负责的记录与待办审批转给其他人（ADR-076）
      if (cap === 'platform.user.disable' && out?.handoverSuggested)
        modal.confirm({
          title: t('orgUser.disabledTitle', { name: u.displayName }),
          content: t('orgUser.handoverPrompt', { name: u.displayName }),
          okText: t('orgUser.handoverNow'),
          cancelText: t('orgUser.handoverLater'),
          onOk: () => navigate(`/admin/handover?from=${encodeURIComponent(u.id)}`),
        })
    })

  const users = list.data?.pages.flatMap((p) => p.items) ?? []
  const deptIds = Form.useWatch('departmentIds', form) ?? []
  const tree = useOrgTree()
  const managerId = dialog?.mode === 'edit' ? dialog.user.managerId : null
  const watchedManager = Form.useWatch('managerId', form) as string | undefined
  const line = useReportingLine(dialog && dialog.mode !== 'password' ? watchedManager : undefined)
  const positionOptions = (positions.data?.items ?? []).map((p) => ({
    value: p.id,
    label: `${p.name} · ${t('positions.levelValue', { level: p.level })}`,
    disabled: p.status === 'archived',
  }))
  const manager = useQuery({
    queryKey: ['platform.user.get', managerId],
    enabled: !!managerId,
    queryFn: ({ signal }) => client.call<PlatformUser>('platform.user.get', { id: managerId }, { signal }),
  })
  const deptNames = new Map((tree.data?.departments ?? []).map((d) => [d.id, d.name]))
  return (
    <AdminPage
      title={t('admin.users')}
      actions={
        <Button type="primary" onClick={() => open({ mode: 'create' })}>
          {t('adminNew.user')}
        </Button>
      }
    >
      <AdminScopeBanner />
      <Card>
        <Toolbar>
          <Input.Search
            allowClear
            placeholder={t('admin.search')}
            aria-label={t('admin.search')}
            onSearch={(query) => setFilter((f) => ({ ...f, query: query.trim() }))}
            style={{ width: tokens.control.width.lg }}
          />
          <Select
            style={{ width: tokens.control.width.sm }}
            aria-label={t('admin.user.status')}
            value={filter.status ?? ''}
            onChange={(s) => setFilter((f) => ({ ...f, status: s || undefined }))}
            options={[
              { value: '', label: t('admin.user.allStatus') },
              { value: 'active', label: t('admin.user.statusName.active') },
              { value: 'disabled', label: t('admin.user.statusName.disabled') },
            ]}
          />
          <div style={{ width: tokens.control.width.lg }}>
            <DepartmentSelect
              allowClear
              aria-label={t('admin.user.departments')}
              placeholder={t('admin.user.departments')}
              value={filter.departmentId}
              onChange={(d) => setFilter((f) => ({ ...f, departmentId: typeof d === 'string' ? d : undefined }))}
            />
          </div>
        </Toolbar>
        <Table
          size="middle"
          rowKey="id"
          loading={list.isPending}
          locale={{ emptyText: queryEmpty(list, undefined) }}
          dataSource={users}
          pagination={false}
          columns={[
            { key: 'username', title: t('admin.user.username'), dataIndex: 'username' },
            {
              key: 'displayName',
              title: t('admin.user.displayName'),
              render: (_, u) => (
                <>
                  {u.displayName} {u.isService && <Tag>{t('admin.user.service')}</Tag>}
                </>
              ),
            },
            {
              key: 'departments',
              title: t('admin.user.departments'),
              render: (_, u) => <UserDepartmentsCell departments={u.departments} />,
            },
            {
              key: 'position',
              title: t('orgUser.positions'),
              render: (_, u: OrgUser) => {
                const p = primaryPosition(u.positions)
                if (!p) return <Typography.Text type="secondary">{t('orgUser.noPosition')}</Typography.Text>
                const more = (u.positions?.length ?? 0) - 1
                return (
                  <Space size={4}>
                    {p.name}
                    <StatusTag tone="neutral">{t('positions.levelValue', { level: p.level })}</StatusTag>
                    {more > 0 && <Typography.Text type="secondary">+{more}</Typography.Text>}
                  </Space>
                )
              },
            },
            {
              key: 'status',
              title: t('admin.user.status'),
              render: (_, u) => (
                <StatusTag tone={u.status === 'active' ? 'success' : 'neutral'}>
                  {t(`admin.user.statusName.${u.status}`, { defaultValue: u.status })}
                </StatusTag>
              ),
            },
            {
              key: 'lastLogin',
              title: t('admin.user.lastLogin'),
              render: (_, u) => (u.lastLoginAt ? df.dateTime(u.lastLoginAt) : ''),
            },
            {
              key: 'actions',
              title: t('admin.actions'),
              render: (_, u) => {
                const blocks = userActionBlocks(u, me.data?.id)
                // 不可执行的操作在 "更多" 菜单中显示为禁用，并说明原因
                const why = (action: UserAction) => {
                  const b = blocks[action]
                  return b ? { disabledReason: t(`admin.user.guard.${b}`) } : {}
                }
                return (
                  <RowActions
                    actions={[
                      {
                        key: 'edit',
                        label: t('admin.edit'),
                        action: 'user-edit',
                        ...why('edit'),
                        onClick: () => open({ mode: 'edit', user: u }),
                      },
                      u.status === 'active'
                        ? {
                            key: 'disable',
                            label: t('admin.user.disable'),
                            action: 'user-disable',
                            danger: true,
                            ...why('disable'),
                            confirm: { title: t('admin.user.disableConfirm') },
                            onClick: () => simple('platform.user.disable', u),
                          }
                        : {
                            key: 'enable',
                            label: t('admin.user.enable'),
                            action: 'user-enable',
                            onClick: () => simple('platform.user.enable', u),
                          },
                      {
                        key: 'resetPassword',
                        label: t('admin.user.resetPassword'),
                        action: 'user-reset-password',
                        ...why('resetPassword'),
                        onClick: () => open({ mode: 'password', user: u }),
                      },
                      {
                        key: 'appAccess',
                        label: t('appOwnership.accessTitle'),
                        action: 'user-app-access',
                        hidden: u.isService,
                        onClick: () => setAccessFor(u),
                      },
                      {
                        key: 'delegate',
                        label: t('delegate.forOther'),
                        action: 'user-delegate',
                        hidden: u.status !== 'active' || u.isService,
                        onClick: () => setDelegateFor(u),
                      },
                      {
                        // 登录设备（ADR-292）：查看并按设备下线
                        key: 'loginSessions',
                        label: t('loginSessions.adminTitle'),
                        action: 'user-login-sessions',
                        hidden: u.isService,
                        onClick: () => setSessionsFor(u),
                      },
                      {
                        key: 'runtimeLimits',
                        label: t('runtimeLimits.userTitle'),
                        action: 'user-runtime-limits',
                        hidden: u.isService || !hasAbility(perms, 'admin.overview'),
                        onClick: () => setLimitsFor(u),
                      },
                      {
                        key: 'revokeSessions',
                        label: t('admin.user.revokeSessions'),
                        action: 'user-revoke-sessions',
                        ...why('revokeSessions'),
                        confirm: { title: t('admin.user.revokeConfirm') },
                        onClick: () => simple('platform.user.revoke_sessions', u),
                      },
                    ]}
                  />
                )
              },
            },
          ]}
        />
        {list.hasNextPage && (
          <div style={{ textAlign: 'center', marginTop: tokens.space[4] }}>
            <Button onClick={() => void list.fetchNextPage()} loading={list.isFetchingNextPage}>
              {t('common.loadMore')}
            </Button>
          </div>
        )}
        <Drawer
          open={accessFor !== undefined}
          size="large"
          title={accessFor ? `${t('appOwnership.accessTitle')} · ${accessFor.displayName}` : ''}
          onClose={() => setAccessFor(undefined)}
          destroyOnHidden
        >
          {accessFor && (
            <Space orientation="vertical" style={{ width: '100%' }}>
              <Typography.Paragraph type="secondary">{t('appOwnership.accessHint')}</Typography.Paragraph>
              <UserAppAccess userId={accessFor.id} canTakeover={hasAbility(perms, 'admin.app.takeover')} />
            </Space>
          )}
        </Drawer>
        <Drawer
          open={sessionsFor !== undefined}
          size="large"
          title={sessionsFor ? `${t('loginSessions.adminTitle')} · ${sessionsFor.displayName}` : ''}
          onClose={() => setSessionsFor(undefined)}
          destroyOnHidden
        >
          {sessionsFor && <UserLoginSessions userId={sessionsFor.id} />}
        </Drawer>
        <Drawer
          open={limitsFor !== undefined}
          size="large"
          title={limitsFor ? `${t('runtimeLimits.userTitle')} · ${limitsFor.displayName}` : ''}
          onClose={() => setLimitsFor(undefined)}
          destroyOnHidden
        >
          {limitsFor && <UserRuntimeLimits userId={limitsFor.id} />}
        </Drawer>
        <Drawer
          open={delegateFor !== undefined}
          size="large"
          title={delegateFor ? `${t('delegate.forOther')} · ${delegateFor.displayName}` : ''}
          onClose={() => setDelegateFor(undefined)}
          destroyOnHidden
        >
          {delegateFor && (
            <Space orientation="vertical" style={{ width: '100%' }}>
              <Typography.Paragraph type="secondary">{t('delegate.forOtherIntro')}</Typography.Paragraph>
              <DelegateManager userId={delegateFor.id} userName={delegateFor.displayName} />
            </Space>
          )}
        </Drawer>
        <Modal
          open={dialog !== undefined}
          title={
            dialog?.mode === 'password'
              ? t('admin.user.resetPassword')
              : dialog?.mode === 'edit'
                ? t('admin.edit')
                : t('adminNew.user')
          }
          onCancel={() => setDialog(undefined)}
          onOk={() => void submit()}
          okText={t('common.save')}
          cancelText={t('common.cancel')}
          okButtonProps={{ loading: busy }}
          forceRender
        >
          <Form form={pwForm} layout="vertical" hidden={dialog?.mode !== 'password'}>
            <Form.Item
              name="password"
              label={t('admin.user.newPassword')}
              rules={[{ required: dialog?.mode === 'password', min: 10 }]}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          </Form>
          <Form form={form} layout="vertical" hidden={dialog?.mode === 'password'}>
            <Form.Item name="username" label={t('admin.user.username')} rules={[{ required: true, whitespace: true }]}>
              <Input disabled={dialog?.mode === 'edit'} autoComplete="off" />
            </Form.Item>
            <Form.Item
              name="displayName"
              label={t('admin.user.displayName')}
              rules={[{ required: true, whitespace: true, max: 100 }]}
            >
              <Input />
            </Form.Item>
            <Form.Item name="email" label={t('admin.user.email')} rules={[{ type: 'email', max: 254 }]}>
              <Input />
            </Form.Item>
            <Form.Item name="phone" label={t('admin.user.phone')} rules={[{ max: 32 }]}>
              <Input />
            </Form.Item>
            {dialog?.mode === 'create' && (
              <Form.Item name="password" label={t('admin.user.password')} rules={[{ min: 10 }]}>
                <Input.Password autoComplete="new-password" />
              </Form.Item>
            )}
            <Form.Item name="managerId" label={t('admin.user.manager')}>
              <UserSearchSelect {...(manager.data ? { initialLabel: manager.data.displayName } : {})} />
            </Form.Item>
            <Form.Item label={t('orgUser.reportingLine')} extra={t('orgUser.reportingLineHint')}>
              <ReportingLineView line={watchedManager ? (line.data ?? []) : []} />
            </Form.Item>
            <Form.Item name="departmentIds" label={t('admin.user.departments')}>
              <DepartmentSelect multiple allowClear {...(scope ? { allowed: scope.depts } : {})} />
            </Form.Item>
            <Form.Item name="primaryDepartmentId" label={t('admin.user.primaryDepartment')}>
              <Select
                allowClear
                options={(deptIds as string[]).map((id) => ({ value: id, label: deptNames.get(id) ?? id }))}
              />
            </Form.Item>
            <Form.Item label={t('orgUser.positions')} extra={t('orgUser.positionsHint')}>
              <Form.List name="positions">
                {(fields, { add, remove }) => (
                  <Space orientation="vertical" style={{ width: '100%' }} data-zk="user-positions">
                    {fields.map((f, i) => (
                      <Space key={f.key} align="start" wrap>
                        <Form.Item name={[f.name, 'positionId']} noStyle rules={[{ required: true }]}>
                          <Select
                            style={{ width: tokens.control.width.md }}
                            aria-label={t('orgUser.position')}
                            placeholder={t('orgUser.position')}
                            options={positionOptions}
                            showSearch={{ optionFilterProp: 'label' }}
                          />
                        </Form.Item>
                        <div style={{ width: tokens.control.width.md }}>
                          <Form.Item name={[f.name, 'departmentId']} noStyle>
                            <DepartmentSelect allowClear placeholder={t('orgUser.positionDept')} />
                          </Form.Item>
                        </div>
                        <Form.Item noStyle shouldUpdate>
                          {({ getFieldValue, setFieldValue }) => (
                            <Radio
                              checked={getFieldValue(['positions', f.name, 'isPrimary']) === true}
                              onChange={() => {
                                const rows = (getFieldValue('positions') ?? []) as UserPositionRow[]
                                setFieldValue(
                                  'positions',
                                  rows.map((r, j) => ({ ...r, isPrimary: j === i })),
                                )
                              }}
                            >
                              {t('orgUser.primary')}
                            </Radio>
                          )}
                        </Form.Item>
                        <Button type="link" danger onClick={() => remove(f.name)}>
                          {t('orgUser.removePosition')}
                        </Button>
                      </Space>
                    ))}
                    <Button
                      size="small"
                      onClick={() => add({ positionId: undefined, isPrimary: fields.length === 0 })}
                      data-action="add-position"
                    >
                      {t('orgUser.addPosition')}
                    </Button>
                  </Space>
                )}
              </Form.List>
            </Form.Item>
          </Form>
        </Modal>
      </Card>
    </AdminPage>
  )
}
