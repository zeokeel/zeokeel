// 测试版 / 正式版成员：邀请（role.bind）与 "从测试版复制成员"（第 6.20.6、6.20.7 节）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { AppRoleItem, AppRoleMembersOutput, RoleBindInput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Checkbox, Modal, Select, Skeleton, Table, Tag } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { SubjectPicker, type SubjectType } from '../../shared/pickers.tsx'
import { RoleScopeFields, useScopeLabel } from '../../shared/RoleScopeFields.tsx'
import { memberKey, type RoleScope, roleBindArgs, roleBindBlocker } from '../../shared/roleScope.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { useTestEnv } from './api.ts'
import { type CopyRow, copyCandidates, testEnvLoaded } from './logic.ts'
import { invitableRoles, splitHighCopyRows } from './memberLogic.ts'

export type MemberEnv = 'test' | 'prod'

const membersKey = (app: string, env: MemberEnv) => ['builder.members', app, env] as const

interface RoleWithMembers {
  role: { name: string; title: string }
  members: AppRoleMembersOutput['members']
}

/** 一个环境的全部角色及成员（role.list + 逐个 role.members）。 */
export interface EnvMembers {
  roles: AppRoleItem[]
  members: RoleWithMembers[]
  /** 测试版的能力分区尚未加载（未创建、创建中或失败）：没有调用 role.*，roles / members 为空。 */
  testEnvMissing?: boolean
}

const MISSING: EnvMembers = { roles: [], members: [], testEnvMissing: true }

/**
 * 一个环境的全部角色及成员。测试版只在能力分区已加载时（testEnvLoaded）调用 role.*：
 * 否则注册表中没有 "<key>@test" 分区，调用只会得到 "能力 <key>.role.list 不存在"。
 */
export function useEnvMembers(app: string, env: MemberEnv, enabled = true) {
  const client = useApiClient()
  const te = useTestEnv(app, enabled && env === 'test')
  const loaded = env === 'prod' || testEnvLoaded(te.data?.status)
  const missing: EnvMembers | undefined = !loaded && !te.isPending ? MISSING : undefined
  return useQuery({
    queryKey: [...membersKey(app, env), loaded],
    enabled: enabled && app !== '' && (env === 'prod' || !te.isPending),
    retry: false,
    initialData: missing,
    queryFn: async (): Promise<EnvMembers> => {
      if (!loaded) return MISSING
      const o = { env }
      const { roles } = await client.call<{ roles: AppRoleItem[] }>(`${app}.role.list`, {}, o)
      const members = await Promise.all(
        roles.map(async (r) => {
          const m = await client.call<AppRoleMembersOutput>(`${app}.role.members`, { role: r.name }, o)
          return { role: { name: r.name, title: r.title || r.name }, members: m.members }
        }),
      )
      return { roles, members }
    },
  })
}

/** 邀请：选人 / 用户组 / 部门 + 选角色 → <app>.role.bind（env 决定绑定到测试版还是正式版）。 */
export function InviteMembers({ app, env }: { app: string; env: MemberEnv }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const data = useEnvMembers(app, env)
  const [subject, setSubject] = useState<{ subjectType: SubjectType; subjectId?: string | undefined }>({
    subjectType: 'user',
  })
  const [role, setRole] = useState<string>()
  const [scope, setScope] = useState<RoleScope>({ includeChildren: true })
  const scopeOf = useScopeLabel()
  if (data.error) return <ErrorState error={data.error} onRetry={() => void data.refetch()} />
  if (data.isPending) return <Skeleton active />
  if (data.data.testEnvMissing)
    return <EmptyState size="compact" illustration="start" title={t('builder.members.testEnvMissing')} />
  // 只列业务角色：内置角色在测试版中来自正式版，正式版的内置角色在 "角色与成员" 页单独授予（ADR-231）
  const roles = invitableRoles(data.data.roles, env)
  const scoped = !!roles.find((r) => r.name === role)?.scopedByDepartment
  const blocker = roleBindBlocker(scoped, scope)
  const rows = data.data.members.flatMap((r) => r.members.map((m) => ({ ...m, role: r.role })))
  const bind = () =>
    run(async () => {
      if (!role || !subject.subjectId || blocker) return
      const input: RoleBindInput = roleBindArgs(
        { role, subjectType: subject.subjectType, subjectId: subject.subjectId },
        scoped,
        scope,
      )
      await client.call(`${app}.role.bind`, { ...input }, { ...idem(), env })
      setSubject({ subjectType: subject.subjectType })
      void message.success(t('builder.members.invited'))
      await qc.invalidateQueries({ queryKey: membersKey(app, env) })
    })
  return (
    <div data-zk={`members-${env}`} style={{ display: 'grid', gap: tokens.space[3] }}>
      <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <div style={{ flex: `1 1 ${px(320)}`, minWidth: 0 }}>
          <SubjectPicker types={['user', 'group', 'department']} value={subject} onChange={setSubject} />
        </div>
        <Select
          aria-label={t('builder.members.role')}
          placeholder={t('builder.members.role')}
          style={{ width: tokens.control.width.md }}
          value={role}
          onChange={setRole}
          options={roles.map((r) => ({ value: r.name, label: r.title || r.name }))}
        />
        <Button
          type="primary"
          disabled={!role || !subject.subjectId || !!blocker}
          loading={busy}
          onClick={() => void bind()}
          data-action="invite"
        >
          {t('builder.members.invite')}
        </Button>
      </div>
      {scoped && <RoleScopeFields value={scope} onChange={setScope} />}
      <Table
        size="small"
        rowKey={(r) => `${r.role.name}/${memberKey(r)}`}
        pagination={false}
        dataSource={rows}
        locale={{ emptyText: <EmptyState size="compact" illustration="inbox" title={t('builder.members.empty')} /> }}
        columns={[
          { key: 'name', title: t('builder.members.member'), render: (_, r) => r.displayName || r.subjectId },
          { key: 'type', title: t('subject.type'), render: (_, r) => t(`subject.${r.subjectType}`) },
          {
            key: 'role',
            title: t('builder.members.role'),
            render: (_, r) => (
              <>
                <Tag>{r.role.title}</Tag>
                {r.scopeDepartmentId && <StatusTag tone="accent">{scopeOf(r)}</StatusTag>}
              </>
            ),
          },
        ]}
      />
    </div>
  )
}

/** "从测试版复制成员"：列出测试版有、正式版没有的绑定，用户勾选后逐行以正式版调用 role.bind（第 6.20.7 节）。 */
export function CopyTestMembers({ app }: { app: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [open, setOpen] = useState(false)
  const test = useEnvMembers(app, 'test', open)
  const prod = useEnvMembers(app, 'prod', open)
  // 高权限角色（内置角色）的成员默认跳过，只说明跳过数（ADR-231）
  const split =
    test.data && prod.data
      ? splitHighCopyRows(copyCandidates(test.data.members, prod.data.members), [
          ...test.data.roles,
          ...prod.data.roles,
        ])
      : { rows: [] as CopyRow[], skipped: 0 }
  const rows = split.rows
  const [picked, setPicked] = useState<ReadonlySet<string>>()
  const sel = picked ?? new Set(rows.map((r) => r.key))
  const copy = () =>
    run(async () => {
      let n = 0
      for (const r of rows.filter((x) => sel.has(x.key))) {
        const input: RoleBindInput = {
          role: r.role,
          subjectType: r.subjectType,
          subjectId: r.subjectId,
          ...(r.subjectType === 'department' ? { includeSubDepartments: r.includeSubDepartments } : {}),
          ...(r.scopeDepartmentId
            ? { scopeDepartmentId: r.scopeDepartmentId, scopeIncludeChildren: r.scopeIncludeChildren ?? false }
            : {}),
        }
        await client.call(`${app}.role.bind`, { ...input }, { ...idem(), env: 'prod' })
        n++
      }
      void message.success(t('builder.members.copied', { count: n }))
      setOpen(false)
      setPicked(undefined)
      await qc.invalidateQueries({ queryKey: membersKey(app, 'prod') })
    })
  return (
    <>
      <Button onClick={() => setOpen(true)} data-action="copy-members">
        {t('builder.members.copyFromTest')}
      </Button>
      <Modal
        open={open}
        title={t('builder.members.copyFromTest')}
        onCancel={() => setOpen(false)}
        okText={t('builder.members.copySelected', { count: sel.size })}
        cancelText={t('common.cancel')}
        okButtonProps={{ disabled: sel.size === 0, loading: busy }}
        onOk={() => void copy()}
      >
        {split.skipped > 0 && (
          <Alert
            data-zk="copy-skipped-high"
            type="warning"
            showIcon
            style={{ marginBottom: tokens.space[3] }}
            title={t('builder.members.skippedHigh', { count: split.skipped })}
            action={<Link to={`/studio/${encodeURIComponent(app)}/roles`}>{t('builder.members.goRoles')}</Link>}
          />
        )}
        {test.isPending || prod.isPending ? (
          <Skeleton active />
        ) : rows.length === 0 ? (
          <EmptyState size="compact" illustration="inbox" title={t('builder.members.nothingToCopy')} />
        ) : (
          <div style={{ display: 'grid', gap: tokens.space[2] }}>
            {rows.map((r) => (
              <Checkbox
                key={r.key}
                checked={sel.has(r.key)}
                onChange={(e) => {
                  const s = new Set(sel)
                  if (e.target.checked) s.add(r.key)
                  else s.delete(r.key)
                  setPicked(s)
                }}
              >
                {r.displayName || r.subjectId} · <Tag>{r.roleTitle}</Tag>
              </Checkbox>
            ))}
          </div>
        )}
      </Modal>
    </>
  )
}
