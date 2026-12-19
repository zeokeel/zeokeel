import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type AppItemV2,
  type AppRoleExplainOutput,
  type AppRoleImpact,
  type AppRoleItem,
  type AppRoleMember,
  type AppRoleMembersOutput,
  appPermission,
  type ExplainedRole,
  type RoleBindInput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { shortId, useApiClient, usePermissionSet } from '@zeokeel/renderer'
import {
  cssVar,
  EmptyState,
  errorText,
  hairline,
  PageHeader,
  px,
  queryEmpty,
  RowActions,
  StatusTag,
  type StatusTone,
  tokens,
} from '@zeokeel/ui'
import { Alert, Button, Card, Checkbox, Col, List, Modal, Radio, Row, Select, Space, Tabs, Tag, Typography } from 'antd'
import { useState } from 'react'
import { useParams } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { SubjectPicker, type SubjectType, UserSearchSelect } from '../../shared/pickers.tsx'
import { RoleScopeFields, useScopeLabel } from '../../shared/RoleScopeFields.tsx'
import { memberKey, type RoleScope, roleBindArgs, roleBindBlocker, roleUnbindArgs } from '../../shared/roleScope.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { RolePermissions } from './PermissionMatrix.tsx'
import {
  canBindRole,
  defaultRoleName,
  groupRoles,
  isHighRole,
  type RoleAccess,
  roleAccessFrom,
  roleRef,
  sourceText,
} from './roleMembers.ts'

const LEVEL_TONE: Record<string, StatusTone> = { owner: 'error', developer: 'warning', biz_admin: 'warning' }

/** 等级标记：负责人红色，开发者、业务管理员橙色；业务角色不显示。 */
function LevelTag({ role }: { role: Pick<AppRoleItem, 'builtin' | 'level'> }) {
  const { t } = useTranslation()
  if (!isHighRole(role)) return null
  const level = role.level ?? 'owner'
  return (
    <StatusTag tone={LEVEL_TONE[level] ?? 'warning'} data-zk="role-level">
      {t(`appRoles.level.${level}`, { defaultValue: t('appRoles.builtin') })}
    </StatusTag>
  )
}

/** 角色成员列表视图。canEdit = false 时不显示移除操作。 */
export function RoleMembersView({
  members,
  busy,
  onUnbind,
  canEdit = true,
}: {
  members: AppRoleMember[]
  busy?: boolean
  onUnbind: (m: AppRoleMember) => void
  canEdit?: boolean
}) {
  const { t } = useTranslation()
  const scopeOf = useScopeLabel()
  return (
    <List
      dataSource={members}
      locale={{
        emptyText: (
          <EmptyState
            size="compact"
            illustration="inbox"
            title={t('appRoles.noMembers')}
            description={canEdit ? t('appRoles.noMembersHint') : undefined}
          />
        ),
      }}
      renderItem={(m) => (
        <List.Item
          key={memberKey(m)}
          actions={
            canEdit
              ? [
                  <RowActions
                    key="rm"
                    actions={[
                      {
                        key: 'remove',
                        label: t('ops.remove'),
                        action: 'role-unbind',
                        danger: true,
                        disabled: !!busy,
                        confirm: { title: t('appRoles.unbindConfirm') },
                        onClick: () => onUnbind(m),
                      },
                    ]}
                  />,
                ]
              : []
          }
        >
          <Space>
            <Tag>{t(`subject.${m.subjectType}`)}</Tag>
            {m.displayName || shortId(m.subjectId)}
            {m.includeSubDepartments && <StatusTag tone="neutral">{t('appRoles.includeSub')}</StatusTag>}
            {m.scopeDepartmentId && (
              <StatusTag tone="accent" data-zk="member-scope">
                {scopeOf(m)}
              </StatusTag>
            )}
          </Space>
        </List.Item>
      )}
    />
  )
}

/** 一组角色：单选行，标题 + 等级标记 + 一句说明 + 成员数。 */
function RoleGroup({
  title,
  roles,
  selected,
  onSelect,
  empty,
}: {
  title: string
  roles: AppRoleItem[]
  selected: string | undefined
  onSelect: (name: string) => void
  empty?: string
}) {
  const { t } = useTranslation()
  return (
    <div>
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {title}
      </Typography.Text>
      {roles.length === 0 && empty && (
        <div style={{ color: cssVar('color.textTertiary'), padding: `${px(tokens.space[2])} 0` }}>{empty}</div>
      )}
      <Radio.Group
        value={selected ?? null}
        onChange={(e) => onSelect(String(e.target.value))}
        style={{ display: 'flex', flexDirection: 'column', width: '100%' }}
      >
        {roles.map((r) => (
          <div
            key={r.name}
            data-zk="role-row"
            data-role={r.name}
            style={{ padding: `${px(tokens.space[2])} 0`, borderBottom: hairline(cssVar('color.split')) }}
          >
            <Radio value={r.name} style={{ alignItems: 'flex-start' }}>
              <Space size={tokens.space[1]} wrap>
                <Typography.Text strong>{r.title || r.name}</Typography.Text>
                <LevelTag role={r} />
                {r.default && <StatusTag tone="processing">{t('appRoles.defaultRole')}</StatusTag>}
                {r.scopedByDepartment && <StatusTag tone="accent">{t('appRoles.scopedRole')}</StatusTag>}
                <Typography.Text type="secondary" data-zk="role-member-count">
                  {t('appRoles.memberCountValue', { count: r.memberCount })}
                </Typography.Text>
              </Space>
              {r.summary && (
                <span style={{ display: 'block', color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                  {r.summary}
                </span>
              )}
            </Radio>
          </div>
        ))}
      </Radio.Group>
    </div>
  )
}

/** 角色列表：内置角色与业务角色两组（第 12.11.5 节）。 */
export function RoleGroupsView({
  roles,
  selected,
  onSelect,
}: {
  roles: AppRoleItem[]
  selected: string | undefined
  onSelect: (name: string) => void
}) {
  const { t } = useTranslation()
  const g = groupRoles(roles)
  return (
    <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
      {g.builtin.length > 0 && (
        <RoleGroup title={t('appRoles.groupBuiltin')} roles={g.builtin} selected={selected} onSelect={onSelect} />
      )}
      <RoleGroup
        title={t('appRoles.groupBusiness')}
        roles={g.business}
        selected={selected}
        onSelect={onSelect}
        empty={t('appRoles.groupBusinessEmpty')}
      />
    </Space>
  )
}

/** 高权限授予的红色警示：服务端影响说明、影响人数、警告，必须勾选 "我了解"（ADR-230）。 */
export function RoleImpactNotice({
  impact,
  fallback,
  loading,
  error,
  showCount,
  acknowledged,
  onAcknowledge,
}: {
  impact?: AppRoleImpact | undefined
  /** 影响说明尚未返回时显示的角色说明。 */
  fallback?: string | undefined
  loading?: boolean
  error?: unknown
  /** 部门 / 用户组时显示 "将影响约 N 人"。 */
  showCount?: boolean
  acknowledged: boolean
  onAcknowledge: (v: boolean) => void
}) {
  const { t } = useTranslation()
  const description = (
    <Space orientation="vertical" size={tokens.space[1]} style={{ width: '100%' }}>
      {loading && !impact && <span>{t('appRoles.impactLoading')}</span>}
      {error !== undefined && error !== null && (
        <span>{t('appRoles.impactFailed', { error: errorText(t, error) })}</span>
      )}
      {impact && showCount && (
        <Typography.Text strong data-zk="role-impact-count">
          {t('appRoles.affected', { count: impact.affectedUsers })}
        </Typography.Text>
      )}
      {impact && impact.warnings.length > 0 && (
        <ul style={{ margin: 0, paddingInlineStart: tokens.space[5] }}>
          {impact.warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      )}
      <Checkbox checked={acknowledged} onChange={(e) => onAcknowledge(e.target.checked)} data-zk="role-impact-ack">
        {t('appRoles.ack')}
      </Checkbox>
    </Space>
  )
  return (
    <Alert
      data-zk="role-impact"
      type="error"
      showIcon
      title={impact?.summary || fallback || t('appRoles.highTitle')}
      description={description}
    />
  )
}

/** 按人查看：有效角色与来源；没有角色时说明并可添加（ADR-239）。 */
export function RoleExplainView({
  data,
  canAdd,
  onAdd,
}: {
  data: AppRoleExplainOutput
  canAdd: boolean
  onAdd: () => void
}) {
  const { t } = useTranslation()
  const test = Array.isArray(data.test) ? data.test : (data.test?.roles ?? [])
  const rolesList = (roles: ExplainedRole[]) => (
    <List
      size="small"
      dataSource={roles}
      renderItem={(r) => (
        <List.Item key={r.id} data-zk="explain-role">
          <Space orientation="vertical" size={2}>
            <Space size={tokens.space[1]}>
              <Typography.Text strong>{r.title || r.name}</Typography.Text>
              <LevelTag role={{ builtin: r.level !== 'business', level: r.level }} />
            </Space>
            <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
              {r.sources.map((s) => sourceText(t, s)).join('；')}
            </span>
          </Space>
        </List.Item>
      )}
    />
  )
  return (
    <div data-zk="role-explain">
      {data.roles.length === 0 ? (
        <Alert
          type="warning"
          showIcon
          title={data.reason || t('appRoles.noRole')}
          description={data.reason ? t('appRoles.noRole') : undefined}
          action={
            canAdd ? (
              <Button size="small" type="primary" onClick={onAdd} data-action="explain-add">
                {t('appRoles.addToRole')}
              </Button>
            ) : undefined
          }
        />
      ) : (
        <>
          <Alert type="success" showIcon title={t('appRoles.canUse')} style={{ marginBottom: tokens.space[2] }} />
          {rolesList(data.roles)}
          {canAdd && (
            <Button size="small" onClick={onAdd} data-action="explain-add" style={{ marginTop: tokens.space[2] }}>
              {t('appRoles.addToRole')}
            </Button>
          )}
        </>
      )}
      {test.length > 0 && (
        <div style={{ marginTop: tokens.space[3] }}>
          <Typography.Text type="secondary">{t('appRoles.testRoles')}</Typography.Text>
          {rolesList(test)}
        </div>
      )}
    </div>
  )
}

interface Subject {
  subjectType: SubjectType
  subjectId?: string | undefined
}

/**
 * 添加成员弹窗：标题写明目标角色；内置角色时显示 role.impact 的红色警示并要求勾选 "我了解"（ADR-230）。
 * presetUser 来自 "按人查看"：成员固定为此人，弹窗内选择目标角色（默认 DSL 默认业务角色）。
 */
function AddMemberModal({
  app,
  roles,
  access,
  initialRole,
  presetUser,
  onClose,
  onDone,
}: {
  app: string
  roles: AppRoleItem[]
  access: RoleAccess
  initialRole: string | undefined
  presetUser?: { id: string; displayName: string } | undefined
  onClose: () => void
  onDone: () => Promise<unknown>
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run } = useAction()
  const [roleName, setRoleName] = useState(initialRole)
  const [subject, setSubject] = useState<Subject>(
    presetUser ? { subjectType: 'user', subjectId: presetUser.id } : { subjectType: 'user' },
  )
  const [includeSub, setIncludeSub] = useState(false)
  const [scope, setScope] = useState<RoleScope>({ includeChildren: true })
  const [ack, setAck] = useState(false)
  const role = roles.find((r) => r.name === roleName)
  const high = !!role && isHighRole(role)
  const scoped = !!role?.scopedByDepartment
  const blocker = roleBindBlocker(scoped, scope)
  const input: RoleBindInput | undefined =
    role && subject.subjectId
      ? roleBindArgs(
          {
            role: roleRef(role),
            subjectType: subject.subjectType,
            subjectId: subject.subjectId,
            ...(subject.subjectType === 'department' ? { includeSubDepartments: includeSub } : {}),
          },
          scoped,
          scope,
        )
      : undefined
  const impact = useQuery({
    queryKey: [app, 'role.impact', input],
    enabled: high && !!input,
    retry: false,
    queryFn: ({ signal }) => client.call<AppRoleImpact>(`${app}.role.impact`, { ...input }, { signal }),
  })
  const choosable = roles.filter((r) => canBindRole(r, access))
  const title = role ? t('appRoles.bindTo', { role: role.title || role.name }) : t('appRoles.bind')
  return (
    <Modal
      okText={t('common.save')}
      open
      title={title}
      onCancel={onClose}
      okButtonProps={{
        disabled: !input || !!blocker || (high && !ack),
        danger: high,
        ...({ 'data-action': 'role-bind-ok' } as object),
      }}
      confirmLoading={busy}
      onOk={() =>
        void run(async () => {
          if (!input) return
          await client.call(`${app}.role.bind`, { ...input }, idem())
          onClose()
          await onDone()
        })
      }
    >
      <Space orientation="vertical" style={{ width: '100%' }}>
        {presetUser && (
          <Select
            aria-label={t('appRoles.targetRole')}
            placeholder={t('appRoles.targetRole')}
            style={{ width: '100%' }}
            value={roleName}
            onChange={(v: string) => {
              setRoleName(v)
              setAck(false)
            }}
            options={choosable.map((r) => ({ value: r.name, label: r.title || r.name }))}
          />
        )}
        {high && (
          <RoleImpactNotice
            impact={impact.data}
            fallback={role?.summary}
            loading={impact.isFetching}
            error={impact.error ?? undefined}
            showCount={subject.subjectType !== 'user'}
            acknowledged={ack}
            onAcknowledge={setAck}
          />
        )}
        {presetUser ? (
          <Typography.Text>
            <Tag>{t('subject.user')}</Tag>
            {presetUser.displayName}
          </Typography.Text>
        ) : (
          <SubjectPicker
            types={['user', 'group', 'department']}
            value={subject}
            onChange={(v) => {
              setSubject(v)
              setAck(false)
            }}
          />
        )}
        {subject.subjectType === 'department' && (
          <Checkbox checked={includeSub} onChange={(e) => setIncludeSub(e.target.checked)}>
            {t('appRoles.includeSub')}
          </Checkbox>
        )}
        {scoped && <RoleScopeFields value={scope} onChange={setScope} />}
      </Space>
    </Modal>
  )
}

/** "按人查看" 页签：选择一个人 → role.explain。 */
function PersonTab({
  app,
  canAdd,
  onAdd,
}: {
  app: string
  canAdd: boolean
  onAdd: (u: { id: string; displayName: string }) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [user, setUser] = useState<{ id: string; label?: string | undefined }>()
  const q = useQuery({
    queryKey: [app, 'role.explain', user?.id],
    enabled: !!user,
    queryFn: ({ signal }) => client.call<AppRoleExplainOutput>(`${app}.role.explain`, { userId: user?.id }, { signal }),
  })
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Typography.Text type="secondary">{t('appRoles.personHint')}</Typography.Text>
      <UserSearchSelect
        aria-label={t('appRoles.personPick')}
        placeholder={t('appRoles.personPick')}
        value={user?.id ?? null}
        initialLabel={user?.label}
        onChange={(id, label) => setUser(id ? { id, label } : undefined)}
      />
      {!user ? (
        <EmptyState size="compact" illustration="search" title={t('appRoles.personEmpty')} />
      ) : q.error ? (
        <Alert type="error" showIcon title={errorText(t, q.error)} />
      ) : q.data ? (
        <RoleExplainView
          data={q.data}
          canAdd={canAdd}
          onAdd={() => onAdd({ id: q.data.user.id, displayName: q.data.user.displayName || user.label || '' })}
        />
      ) : null}
    </Space>
  )
}

/** /studio/:app/roles：角色与权限——权限矩阵（编辑草稿中的 Role，第 12.2 节）与正式版成员（<app>.role.*，第 8.3 节、12.11.5 节）。 */
export function RolesPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const [role, setRole] = useState<string>()
  const [adding, setAdding] = useState<{ role: string | undefined; user?: { id: string; displayName: string } }>()
  const roles = useQuery({
    queryKey: [app, 'role.list'],
    queryFn: () => client.call<{ roles: AppRoleItem[] }>(`${app}.role.list`),
  })
  const apps = useApps()
  // 成员管理权限：统一权限集 apps[].owner / manage（ADR-232）；尚未加载时退回 platform.app.list 的 myAccess
  const ap = appPermission(usePermissionSet(), app)
  const access: RoleAccess = ap
    ? { owner: ap.owner, manage: ap.owner || ap.manage }
    : roleAccessFrom(((apps.data ?? []) as AppItemV2[]).find((a) => a.key === app)?.myAccess)
  const myApp = ((apps.data ?? []) as AppItemV2[]).find((a) => a.key === app)
  const canDesign = ap ? ap.develop : Boolean(myApp?.myAccess?.develop ?? myApp?.myAccess?.admin)
  const list = roles.data?.roles ?? []
  // 默认选中 DSL 默认业务角色；没有时不选中任何角色（ADR-231）
  const selected = role ?? defaultRoleName(list)
  const selectedRole = list.find((r) => r.name === selected)
  const canEdit = !!selectedRole && canBindRole(selectedRole, access)
  const members = useQuery({
    queryKey: [app, 'role.members', selected],
    enabled: !!selectedRole,
    queryFn: () =>
      client.call<AppRoleMembersOutput>(`${app}.role.members`, { role: selectedRole ? roleRef(selectedRole) : '' }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: [app] })
  const unbind = (m: AppRoleMember) =>
    void run(async () => {
      if (!selectedRole) return
      await client.call(`${app}.role.unbind`, roleUnbindArgs(roleRef(selectedRole), m), idem())
      await refresh()
    })
  const readOnlyHint = selectedRole && !canEdit
  return (
    <div data-page="studio-roles">
      <PageHeader title={t('appRoles.pageTitle')} />
      {/* 角色定义（权限矩阵）是应用结构：只对负责人 / 开发者显示；业务管理员只管成员（8.3.1） */}
      {canDesign && <RolePermissions app={app} />}
      {/* 窄屏（< 768）角色列表与成员上下堆叠，不挤成两窄列 */}
      <Row gutter={[16, 16]}>
        <Col xs={24} md={10}>
          <Card title={t('appRoles.title')} loading={roles.isPending}>
            {roles.error ? (
              queryEmpty(roles, undefined)
            ) : (
              <RoleGroupsView roles={list} selected={selected} onSelect={setRole} />
            )}
          </Card>
        </Col>
        <Col xs={24} md={14}>
          <Card>
            <Tabs
              items={[
                {
                  key: 'role',
                  label: t('appRoles.tabRole'),
                  children: !selectedRole ? (
                    <div data-zk="pick-role-first">
                      <EmptyState
                        size="compact"
                        illustration="start"
                        title={t('appRoles.pickRoleFirst')}
                        description={t('appRoles.pickRoleFirstHint')}
                      />
                    </div>
                  ) : (
                    <Space orientation="vertical" style={{ width: '100%' }}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                        <Typography.Text strong>
                          {`${t('appRoles.members')} · ${selectedRole.title || selectedRole.name}`}
                        </Typography.Text>
                        {canEdit && (
                          <Button
                            type="primary"
                            danger={isHighRole(selectedRole)}
                            onClick={() => setAdding({ role: selectedRole.name })}
                            data-action="role-add-member"
                          >
                            {t('appRoles.bind')}
                          </Button>
                        )}
                      </div>
                      {readOnlyHint && (
                        <Alert
                          type="info"
                          showIcon
                          title={
                            isHighRole(selectedRole) && access.manage
                              ? t('appRoles.builtinReadOnly')
                              : t('appRoles.readOnly')
                          }
                        />
                      )}
                      {members.error && <Alert type="error" showIcon title={errorText(t, members.error)} />}
                      <RoleMembersView
                        members={members.data?.members ?? []}
                        busy={busy}
                        onUnbind={unbind}
                        canEdit={canEdit}
                      />
                    </Space>
                  ),
                },
                {
                  key: 'person',
                  label: t('appRoles.tabPerson'),
                  children: (
                    <PersonTab
                      app={app}
                      canAdd={access.manage}
                      onAdd={(u) => setAdding({ role: defaultRoleName(list), user: u })}
                    />
                  ),
                },
              ]}
            />
          </Card>
        </Col>
      </Row>
      {adding && (
        <AddMemberModal
          app={app}
          roles={list}
          access={access}
          initialRole={adding.role}
          presetUser={adding.user}
          onClose={() => setAdding(undefined)}
          onDone={refresh}
        />
      )}
    </div>
  )
}
