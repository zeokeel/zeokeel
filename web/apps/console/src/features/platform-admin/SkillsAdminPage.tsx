import { useQuery, useQueryClient } from '@tanstack/react-query'
import { hasAbility } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useDepartmentNames, usePermissionSet } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Modal, Skeleton, Space, Table, Typography } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { ConnectorSkillsAdminSection } from '../assistant/skills/ConnectorSkills.tsx'
import { PersonalSkillsOverview } from '../assistant/skills/SkillsAdminOverview.tsx'
import { ToolSkillsAdminSection } from '../assistant/skills/ToolSkills.tsx'
import { AdminPage } from './AdminPage.tsx'
import { AdminScopeBanner } from './AdminScopeBanner.tsx'
import { type AdminScope, useAdminScope } from './adminScope.ts'
import { scopeText } from './skillsAdmin/parts.tsx'
import { SkillEditorForm } from './skillsAdmin/SkillEditorForm.tsx'
import { SkillGrantsDrawer } from './skillsAdmin/SkillGrantsView.tsx'
import {
  deleteSkill,
  fetchSkillDetail,
  SKILL_GET_KEY,
  SKILL_LIST_KEY,
  type SkillItem,
  type SkillRole,
  setSkillEnabled,
  skillDetailKey,
  skillFormState,
  skillPermissions,
  skillRoleOf,
  skillRowActions,
  skillsQuery,
} from './skillsAdmin.ts'

export { SkillEditorForm } from './skillsAdmin/SkillEditorForm.tsx'
export { SkillGrantsView } from './skillsAdmin/SkillGrantsView.tsx'

/** 创建 / 编辑弹窗：编辑时先读取 Skill 详情（含 YAML 原文）再渲染表单；读取失败可重试。 */
function SkillDialog({
  mode,
  item,
  orgAdmin,
  scope,
  onClose,
  onSaved,
}: {
  mode: 'create' | 'edit'
  item: SkillItem | null
  orgAdmin: boolean
  scope: AdminScope | undefined
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const detailQ = useQuery({
    queryKey: skillDetailKey(item?.id ?? ''),
    enabled: mode === 'edit' && !!item,
    queryFn: ({ signal }) => fetchSkillDetail(client, item?.id ?? '', { signal }),
    retry: false,
  })
  const editorMode: 'create' | 'update' = mode === 'edit' ? 'update' : 'create'
  const initial = skillFormState(mode === 'edit' ? (detailQ.data ?? null) : null, {
    orgAdmin,
    defaultDeptId: orgAdmin && scope ? [...scope.roots][0] : undefined,
  })
  return (
    <Modal
      open
      title={mode === 'create' ? t('skillsAdmin.createTitle') : t('skillsAdmin.editTitle', { name: item?.name ?? '' })}
      width={760}
      onCancel={onClose}
      footer={null}
      destroyOnHidden
      maskClosable={false}
    >
      {mode === 'edit' && !detailQ.data ? (
        detailQ.isError ? (
          <ErrorState error={detailQ.error} onRetry={() => void detailQ.refetch()} />
        ) : (
          <Skeleton active paragraph={{ rows: 8 }} />
        )
      ) : (
        <SkillEditorForm
          key={mode === 'edit' ? `edit:${detailQ.data?.id ?? ''}` : 'create'}
          mode={editorMode}
          initial={initial}
          orgAdmin={orgAdmin}
          scope={scope}
          item={item}
          onClose={onClose}
          onSaved={onSaved}
        />
      )}
    </Modal>
  )
}

/**
 * /admin/skills：Skill 分发（platform.skill.*，第 20.4.4 节）。
 * 列表 + 新建/编辑（YAML 文本域，失败保留输入并行内报错）+ 启停/删除（危险确认）+ 分发管理（SubjectPicker + 包含下级）。
 * 分级管理员只能创建/管理所辖部门范围内的部门级 Skill，并只能分发给范围内主体；其他 Skill 只读。
 */
export function SkillsAdminPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const scope = useAdminScope()
  const perms = usePermissionSet()
  // 管理范围只读权限集（ADR-232）：有 admin.skills 才可管理，有管理范围时只管所辖部门；其他人只读
  const role: SkillRole = skillRoleOf(hasAbility(perms, 'admin.skills'), scope !== undefined)
  const orgAdmin = role === 'dept'
  const deptName = useDepartmentNames()
  const q = useQuery(skillsQuery(client))
  const [dialog, setDialog] = useState<{ mode: 'create' } | { mode: 'edit'; item: SkillItem } | null>(null)
  const [grantsOf, setGrantsOf] = useState<SkillItem | null>(null)
  const items = q.data?.items ?? []

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: SKILL_LIST_KEY })
  }
  const refreshAll = () => {
    void qc.invalidateQueries({ queryKey: SKILL_LIST_KEY })
    void qc.invalidateQueries({ queryKey: SKILL_GET_KEY })
  }
  const openCreate = () => setDialog({ mode: 'create' })
  const openEdit = (item: SkillItem) => setDialog({ mode: 'edit', item })

  const toggle = (item: SkillItem) =>
    void run(async () => {
      const out = await setSkillEnabled(client, item.id, !item.enabled, idem())
      void message.success(item.enabled ? t('skillsAdmin.disabledMsg') : t('skillsAdmin.enabledMsg'))
      qc.setQueryData(skillDetailKey(item.id), out)
      refresh()
    })

  const remove = (item: SkillItem) =>
    void run(async () => {
      await deleteSkill(client, item.id, idem())
      void message.success(t('skillsAdmin.deleted'))
      qc.removeQueries({ queryKey: skillDetailKey(item.id) })
      refresh()
    })

  const rowActions = (item: SkillItem) => {
    const manageable = skillPermissions(role, item, scope?.depts)
    const ops = skillRowActions(item.enabled, manageable)
    if (ops.length === 0) return <Typography.Text type="secondary">{t('skillsAdmin.readOnly')}</Typography.Text>
    const title = item.title || item.name
    return (
      <RowActions
        inline={2}
        actions={ops.map((op) => {
          switch (op) {
            case 'grants':
              return {
                key: 'grants',
                label: t('skillsAdmin.actions.grants'),
                action: 'skill-grants',
                onClick: () => setGrantsOf(item),
              }
            case 'edit':
              return {
                key: 'edit',
                label: t('skillsAdmin.actions.edit'),
                action: 'skill-edit',
                onClick: () => openEdit(item),
              }
            case 'enable':
            case 'disable': {
              const enabling = op === 'enable'
              return {
                key: op,
                label: enabling ? t('skillsAdmin.actions.enable') : t('skillsAdmin.actions.disable'),
                action: enabling ? 'skill-enable' : 'skill-disable',
                disabled: busy,
                onClick: () => toggle(item),
              }
            }
            case 'delete':
              return {
                key: 'delete',
                label: t('skillsAdmin.actions.delete'),
                action: 'skill-delete',
                danger: true,
                disabled: busy,
                confirm: { title: t('skillsAdmin.deleteConfirm', { title, version: item.version }) },
                onClick: () => remove(item),
              }
            default:
              return { key: op, label: '', hidden: true }
          }
        })}
      />
    )
  }

  return (
    <AdminPage
      title={t('skillsAdmin.title')}
      description={t('skillsAdmin.subtitle')}
      actions={
        role === 'none' ? undefined : (
          <Button type="primary" data-action="create-skill" onClick={openCreate}>
            {t('skillsAdmin.create')}
          </Button>
        )
      }
    >
      <AdminScopeBanner />
      {/* 员工的个人技能：只看数量与分享申请（r6skill，ADR-338）；非平台管理员时接口拒绝，卡片不显示 */}
      {role === 'all' && <PersonalSkillsOverview onPromoted={refresh} />}
      {/* 随连接器提供的技能（只读，ADR-419）：平台管理员可见 */}
      {role === 'all' && <ConnectorSkillsAdminSection />}
      {role === 'all' && <ToolSkillsAdminSection />}
      {orgAdmin && (
        <Alert
          type="info"
          showIcon
          data-zk="skills-org-hint"
          style={{ marginBottom: tokens.space[4] }}
          title={t('skillsAdmin.orgHint.title')}
          description={t('skillsAdmin.orgHint.desc')}
        />
      )}
      {role === 'none' && (
        <Alert
          type="info"
          showIcon
          data-zk="skills-no-permission"
          style={{ marginBottom: tokens.space[4] }}
          title={t('skillsAdmin.noPermission')}
        />
      )}
      <Card data-zk="skills-list">
        {q.isError && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending ? (
          <Skeleton active paragraph={{ rows: 5 }} />
        ) : items.length === 0 ? (
          <EmptyState
            illustration="inbox"
            title={t('skillsAdmin.emptyTitle')}
            description={t('skillsAdmin.emptyHint')}
            action={
              role === 'none' ? undefined : (
                <Button type="link" data-action="empty-create-skill" onClick={openCreate}>
                  {t('skillsAdmin.emptyAction')}
                </Button>
              )
            }
          />
        ) : (
          <Table<SkillItem>
            rowKey="id"
            dataSource={items}
            pagination={false}
            scroll={{ x: 820 }}
            columns={[
              {
                title: t('skillsAdmin.col.name'),
                key: 'name',
                render: (_: unknown, item: SkillItem) => (
                  <Space orientation="vertical" size={0}>
                    <span
                      style={{
                        color: cssVar('color.text'),
                        fontWeight: tokens.font.weight.medium,
                      }}
                    >
                      {item.title || item.name}
                    </span>
                    <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                      {item.name}
                    </Typography.Text>
                  </Space>
                ),
              },
              {
                title: t('skillsAdmin.col.version'),
                key: 'version',
                width: 90,
                render: (_: unknown, item: SkillItem) => t('skillsAdmin.version', { version: item.version }),
              },
              {
                title: t('skillsAdmin.col.status'),
                key: 'status',
                width: 100,
                render: (_: unknown, item: SkillItem) => (
                  <StatusTag tone={item.enabled ? 'success' : 'neutral'} data-zk="skill-status">
                    {item.enabled ? t('skillsAdmin.enabled') : t('skillsAdmin.disabled')}
                  </StatusTag>
                ),
              },
              {
                title: t('skillsAdmin.col.scope'),
                key: 'scope',
                render: (_: unknown, item: SkillItem) => scopeText(t, item.scopeLevel, item.ownerDeptId, deptName),
              },
              {
                title: t('skillsAdmin.col.actions'),
                key: 'actions',
                width: 170,
                render: (_: unknown, item: SkillItem) => rowActions(item),
              },
            ]}
          />
        )}
      </Card>
      {dialog && (
        <SkillDialog
          mode={dialog.mode}
          item={dialog.mode === 'edit' ? dialog.item : null}
          orgAdmin={orgAdmin}
          scope={scope}
          onClose={() => setDialog(null)}
          onSaved={refreshAll}
        />
      )}
      {grantsOf && (
        <SkillGrantsDrawer skill={grantsOf} orgAdmin={orgAdmin} onClose={() => setGrantsOf(null)} onChanged={refresh} />
      )}
    </AdminPage>
  )
}
