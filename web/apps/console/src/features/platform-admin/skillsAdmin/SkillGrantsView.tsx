// 技能分发表与分发抽屉：按 Skill 查看/新增/撤回分发。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { GroupListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { shortId, useApiClient, useDepartmentNames, useUserNames } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, FormField, px, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Button, Checkbox, Drawer, Skeleton, Space, Tag, Typography } from 'antd'
import { useState } from 'react'
import { SubjectPicker, type SubjectType } from '../../../shared/pickers.tsx'
import { idem, useAction } from '../../../shared/useAction.ts'
import {
  fetchSkillDetail,
  grantSkill,
  revokeSkill,
  type SkillDetail,
  type SkillGrant,
  type SkillItem,
  skillDetailKey,
  skillGrantInput,
  skillRevokeInput,
} from '../skillsAdmin.ts'
import { subjectTypeLabel } from './parts.tsx'

/** 当前分发表：类型标签 + 显示名 + 含下级部门标记；撤回收进 RowActions 危险菜单并二次确认。 */
export function SkillGrantsView({
  grants,
  subjectName,
  orgAdmin,
  busy,
  onRevoke,
}: {
  grants: readonly SkillGrant[]
  subjectName: (g: SkillGrant) => string
  orgAdmin?: boolean
  busy?: boolean
  onRevoke: (g: SkillGrant) => void
}) {
  const { t } = useTranslation()
  return (
    <div data-zk="skill-grants" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      {orgAdmin && (
        <Typography.Paragraph
          type="secondary"
          data-zk="grants-org-hint"
          style={{ margin: 0, fontSize: tokens.font.size.xs }}
        >
          {t('skillsAdmin.grants.orgHint')}
        </Typography.Paragraph>
      )}
      {grants.length === 0 ? (
        <EmptyState
          size="inline"
          illustration="inbox"
          title={t('skillsAdmin.grants.emptyTitle')}
          description={t('skillsAdmin.grants.emptyHint')}
        />
      ) : (
        <div>
          {grants.map((g) => {
            const name = subjectName(g)
            const key = `${g.subjectType}:${g.subjectId}`
            return (
              <div
                key={key}
                data-zk="skill-grant-row"
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: tokens.space[2],
                  padding: `${px(tokens.space[2])} 0`,
                  borderTop: `solid ${cssVar('color.split')}`,
                  borderTopWidth: 1,
                }}
              >
                <Tag>{subjectTypeLabel(t, g.subjectType)}</Tag>
                <span style={{ color: cssVar('color.text') }}>{name}</span>
                {g.subjectType === 'department' && g.includeSubDepartments && (
                  <StatusTag tone="accent" data-zk="grant-include-sub">
                    {t('skillsAdmin.grants.includeSubTag')}
                  </StatusTag>
                )}
                <span style={{ marginInlineStart: 'auto' }}>
                  <RowActions
                    inline={1}
                    actions={[
                      {
                        key: 'revoke',
                        label: t('skillsAdmin.grants.revoke'),
                        action: 'skill-revoke',
                        danger: true,
                        disabled: !!busy,
                        confirm: { title: t('skillsAdmin.grants.revokeConfirm', { subject: name }) },
                        onClick: () => onRevoke(g),
                      },
                    ]}
                  />
                </span>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

/** 分发表抽屉：读取 Skill 详情与当前 grants，支持新增分发（SubjectPicker + 包含下级）与撤回。 */
function SkillGrantsDrawer({
  skill,
  orgAdmin,
  onClose,
  onChanged,
}: {
  skill: SkillItem
  orgAdmin: boolean
  onClose: () => void
  onChanged: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [subject, setSubject] = useState<{ subjectType: SubjectType; subjectId?: string | undefined }>({
    subjectType: 'user',
  })
  const [includeSub, setIncludeSub] = useState(false)
  const q = useQuery({
    queryKey: skillDetailKey(skill.id),
    queryFn: ({ signal }) => fetchSkillDetail(client, skill.id, { signal }),
  })
  const detail = q.data
  const grants = detail?.grants ?? []
  const userName = useUserNames(grants.filter((g) => g.subjectType === 'user').map((g) => g.subjectId))
  const deptName = useDepartmentNames()
  const groupsQ = useQuery({
    queryKey: ['platform.group.list', 'names'],
    staleTime: 300_000,
    retry: false,
    queryFn: ({ signal }) => client.call<GroupListOutput>('platform.group.list', { limit: 200 }, { signal }),
  })
  const groupMap = new Map((groupsQ.data?.items ?? []).map((g) => [g.id, g.name]))
  const subjectName = (g: SkillGrant) =>
    g.subjectType === 'user'
      ? userName(g.subjectId)
      : g.subjectType === 'department'
        ? deptName(g.subjectId)
        : (groupMap.get(g.subjectId) ?? shortId(g.subjectId))

  const applyDetail = (out: SkillDetail) => {
    qc.setQueryData(skillDetailKey(skill.id), out)
    onChanged()
  }
  const addGrant = () => {
    if (!subject.subjectId) return
    void run(async () => {
      const out = await grantSkill(
        client,
        skillGrantInput(skill.id, subject.subjectType, subject.subjectId as string, includeSub),
        idem(),
      )
      applyDetail(out)
      void message.success(t('skillsAdmin.grants.granted'))
      setSubject({ subjectType: subject.subjectType })
      setIncludeSub(false)
    })
  }
  const revoke = (g: SkillGrant) =>
    void run(async () => {
      const out = await revokeSkill(client, skillRevokeInput(skill.id, g), idem())
      applyDetail(out)
      void message.success(t('skillsAdmin.grants.revoked'))
    })

  return (
    <Drawer
      open
      title={t('skillsAdmin.grants.title', { title: skill.title || skill.name })}
      width={640}
      onClose={onClose}
      destroyOnHidden
      data-zk="skill-grants-drawer"
    >
      <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
        <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
          {t('skillsAdmin.grants.intro')}
        </Typography.Paragraph>
        <Space orientation="vertical" size={tokens.space[3]} style={{ width: '100%' }} data-zk="skill-grant-form">
          <FormField label={t('skillsAdmin.grants.subject')} required>
            <SubjectPicker
              types={['user', 'group', 'department']}
              value={subject}
              onChange={(v) => {
                setSubject(v)
                setIncludeSub(false)
              }}
            />
          </FormField>
          {subject.subjectType === 'department' && (
            <Checkbox checked={includeSub} onChange={(e) => setIncludeSub(e.target.checked)}>
              {t('skillsAdmin.grants.includeSub')}
            </Checkbox>
          )}
          <div>
            <Button
              type="primary"
              data-action="skill-grant"
              loading={busy}
              disabled={!subject.subjectId || busy}
              onClick={addGrant}
            >
              {t('skillsAdmin.grants.add')}
            </Button>
          </div>
        </Space>
        {q.isError && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending || !detail ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : (
          <SkillGrantsView
            grants={grants}
            subjectName={subjectName}
            orgAdmin={orgAdmin}
            busy={busy}
            onRevoke={revoke}
          />
        )}
      </Space>
    </Drawer>
  )
}

export { SkillGrantsDrawer }
