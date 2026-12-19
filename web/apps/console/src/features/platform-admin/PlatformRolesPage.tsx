import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { PlatformRoleListOutput, PlatformRoleMember } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { shortId, useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, LinkButton, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, List, Modal, Skeleton, Space, Tag, Typography } from 'antd'
import { useState } from 'react'
import { DepartmentSelect, SubjectPicker, type SubjectType, useOrgTree } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { type AdminScope, useAdminScope } from './adminScope.ts'

/** 分级管理员（ADR-096）：绑定时必须选择管理范围，只能绑定给用户。 */
const ORG_ADMIN = 'org_admin'

const KEY = ['platform.role.list']

/** /admin/roles：平台角色成员（platform.role.list / bind / unbind，第 8.3 节）；分级管理员带管理范围（ADR-096）。 */
export function PlatformRolesPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const [binding, setBinding] = useState<string | null>(null)
  const [subject, setSubject] = useState<{ subjectType: SubjectType; subjectId?: string | undefined }>({
    subjectType: 'user',
  })
  const [scopeDept, setScopeDept] = useState<string>()
  const scope = useAdminScope()
  const q = useQuery({ queryKey: KEY, queryFn: () => client.call<PlatformRoleListOutput>('platform.role.list') })
  const refresh = () => qc.invalidateQueries({ queryKey: KEY })
  if (q.error) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  if (!q.data) return <Skeleton active />

  const unbind = (role: string, m: PlatformRoleMember) =>
    void run(async () => {
      await client.call(
        'platform.role.unbind',
        {
          role,
          subjectType: m.subjectType,
          subjectId: m.subjectId,
          ...(m.scopeDepartmentId ? { scopeDepartmentId: m.scopeDepartmentId } : {}),
        },
        idem(),
      )
      await refresh()
    })

  return (
    <AdminPage title={t('platformRoles.title')}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        {q.data.roles.map((r) => (
          <Card
            key={r.role}
            title={r.title}
            extra={
              <Button
                onClick={() => {
                  setSubject({ subjectType: 'user' })
                  setScopeDept(undefined)
                  setBinding(r.role)
                }}
              >
                {t('platformRoles.bind')}
              </Button>
            }
          >
            <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
              {t(`platformRoles.desc.${r.role}`, { defaultValue: '' })}
            </Typography.Paragraph>
            <List
              dataSource={r.members}
              locale={{
                emptyText: (
                  <EmptyState
                    size="compact"
                    illustration="inbox"
                    title={t('platformRoles.noMembers')}
                    description={t('platformRoles.noMembersHint')}
                  />
                ),
              }}
              renderItem={(m) => (
                <List.Item
                  key={`${m.subjectType}/${m.subjectId}/${m.scopeDepartmentId ?? ''}`}
                  actions={[
                    <RowActions
                      key="rm"
                      actions={[
                        {
                          key: 'remove',
                          label: t('ops.remove'),
                          action: 'role-unbind',
                          danger: true,
                          disabled: busy,
                          confirm: { title: t('platformRoles.unbindConfirm') },
                          onClick: () => unbind(r.role, m),
                        },
                      ]}
                    />,
                  ]}
                >
                  <Tag>{t(`subject.${m.subjectType}`)}</Tag>
                  {m.displayName || shortId(m.subjectId)}
                  {m.scopeDepartmentId && (
                    <StatusTag tone="accent" style={{ marginInlineStart: tokens.space[2] }}>
                      {t('orgAdmin.scopeTag', { name: m.scopeDepartmentName || shortId(m.scopeDepartmentId) })}
                    </StatusTag>
                  )}
                </List.Item>
              )}
            />
          </Card>
        ))}
        <Modal
          okText={t('common.save')}
          open={binding !== null}
          title={t('platformRoles.bindTo', { role: q.data.roles.find((r) => r.role === binding)?.title ?? '' })}
          onCancel={() => setBinding(null)}
          okButtonProps={{ disabled: !subject.subjectId || (binding === ORG_ADMIN && !scopeDept) }}
          confirmLoading={busy}
          onOk={() =>
            void run(async () => {
              const extra = binding === ORG_ADMIN && scopeDept ? { scopeDepartmentId: scopeDept } : {}
              await client.call('platform.role.bind', { role: binding, ...subject, ...extra }, idem())
              setBinding(null)
              await refresh()
            })
          }
        >
          {binding !== null && (
            <RoleGrantForm
              roleKey={binding}
              roleTitle={q.data.roles.find((r) => r.role === binding)?.title ?? binding}
              subject={subject}
              onSubject={setSubject}
              scopeDept={scopeDept}
              onScope={setScopeDept}
              scope={scope}
            />
          )}
        </Modal>
      </Space>
    </AdminPage>
  )
}

type Subject = { subjectType: SubjectType; subjectId?: string | undefined }

/**
 * 添加平台角色成员的表单（对话框内容）：分级管理员只能绑定给用户（不显示类型选择），必须选择管理范围；
 * 范围提示按当前用户身份显示（分级管理员向下授权时才提示 "只能选择更下级的部门"）；系统中还没有部门时引导先去新建。
 */
export function RoleGrantForm({
  roleKey,
  roleTitle,
  subject,
  onSubject,
  scopeDept,
  onScope,
  scope,
}: {
  roleKey: string
  roleTitle: string
  subject: Subject
  onSubject: (v: Subject) => void
  scopeDept?: string | undefined
  onScope: (v: string | undefined) => void
  /** 当前用户是分级管理员时的管理范围；平台管理员为 undefined。 */
  scope: AdminScope | undefined
}) {
  const { t } = useTranslation()
  const tree = useOrgTree()
  const orgAdmin = roleKey === ORG_ADMIN
  // 分级管理员只能向下授权：可选部门为范围内、不是范围根的部门
  const below = scope ? new Set([...scope.depts].filter((id) => !scope.roots.has(id))) : undefined
  const noDepts = orgAdmin && tree.data !== undefined && tree.data.departments.length === 0
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-grant-role={roleKey}>
      <Typography.Text type="secondary">{t('platformRoles.bindHint', { role: roleTitle })}</Typography.Text>
      <SubjectPicker types={orgAdmin ? ['user'] : ['user', 'group']} value={subject} onChange={onSubject} />
      {orgAdmin && (
        <>
          <div>{t('orgAdmin.scope')}</div>
          {noDepts ? (
            <Alert
              type="info"
              showIcon
              title={t('orgAdmin.noDepartments')}
              action={
                <LinkButton to="/admin/departments" size="small">
                  {t('orgAdmin.goDepartments')}
                </LinkButton>
              }
            />
          ) : (
            <>
              <DepartmentSelect
                aria-label={t('orgAdmin.scope')}
                placeholder={t('orgAdmin.scopePlaceholder')}
                value={scopeDept ?? null}
                onChange={(v) => onScope(typeof v === 'string' ? v : undefined)}
                {...(below ? { allowed: below } : {})}
              />
              <div style={{ color: 'var(--ant-color-text-secondary)' }}>
                {t(scope ? 'orgAdmin.scopeHint' : 'orgAdmin.scopeHintAdmin')}
              </div>
            </>
          )}
        </>
      )}
    </Space>
  )
}
