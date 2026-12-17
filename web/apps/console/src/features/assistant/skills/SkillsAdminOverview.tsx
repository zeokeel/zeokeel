// 管理员：员工的个人技能概况（第 21.3.9 节，ADR-338）——只显示数量与分享申请；不审批个人技能。
// 分享申请可 "设为团队技能"（platform.skill.promote：复制为停用、未分发的组织级技能，再走既有编辑 / 启用 / 分发）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ApiError,
  promoteSkill,
  SKILL_OVERVIEW_KEY,
  type SkillOverview,
  type SkillShareRequest,
  skillOverview,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, px, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Alert, App, Button, Card, Form, Input, Modal, Typography } from 'antd'
import { useState } from 'react'
import { idem } from '../../../shared/useAction.ts'

const NAME_RE = /^[a-z][a-z0-9_-]{0,63}$/ // 与后端 skillNameRe 一致

/** 由标题推一个可用的技能标识（只保留 ASCII；中文标题时给出 team-skill-xxxx）。 */
export function suggestSkillName(title: string, id: string): string {
  const ascii = title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  if (NAME_RE.test(ascii) && !ascii.startsWith('personal-')) return ascii
  return `team-skill-${id.replace(/-/g, '').slice(-6)}`
}

export function PersonalSkillsOverviewView({
  data,
  onPromote,
}: {
  data: SkillOverview
  onPromote: (r: SkillShareRequest) => void
}) {
  const { t } = useTranslation()
  const fmt = useDateTimeFormat()
  return (
    <Card size="small" data-zk="personal-skills-overview" style={{ marginBottom: tokens.space[4] }}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
        <Typography.Text strong>{t('mySkills.admin.title')}</Typography.Text>
        <Typography.Text type="secondary">
          {t('mySkills.admin.summary', { owners: data.owners, total: data.total })}
        </Typography.Text>
        <Typography.Text>{t('mySkills.admin.requests')}</Typography.Text>
        {data.shareRequests.length === 0 ? (
          <Typography.Text type="secondary" data-zk="share-requests-empty">
            {t('mySkills.admin.requestsEmpty')}
          </Typography.Text>
        ) : (
          data.shareRequests.map((r) => (
            <div
              key={r.id}
              data-zk="share-request"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: tokens.space[3],
                flexWrap: 'wrap',
                padding: tokens.space[2],
                border: `solid ${cssVar('color.border')}`,
                borderWidth: 1,
                borderRadius: tokens.radius.control,
              }}
            >
              <div style={{ flex: `1 1 ${px(240)}`, minWidth: 0 }}>
                <div style={{ fontWeight: tokens.font.weight.medium }}>{r.title}</div>
                <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
                  {r.when} · {t('mySkills.admin.requestedBy', { name: r.ownerName, time: fmt.relative(r.requestedAt) })}
                </div>
              </div>
              <Button size="small" type="primary" ghost onClick={() => onPromote(r)} data-action="skill-promote">
                {t('mySkills.admin.promote')}
              </Button>
            </div>
          ))
        )}
      </div>
    </Card>
  )
}

/** 技能管理页顶部的概况卡片；没有权限（非平台管理员）时不显示。 */
export function PersonalSkillsOverview({ onPromoted }: { onPromoted?: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const q = useQuery({
    queryKey: SKILL_OVERVIEW_KEY,
    queryFn: ({ signal }) => skillOverview(client, { signal }),
    retry: false,
  })
  const [target, setTarget] = useState<SkillShareRequest | undefined>()
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | undefined>()
  if (!q.data) return null
  const valid = NAME_RE.test(name) && !name.startsWith('personal-')
  const promote = async () => {
    if (!target) return
    setBusy(true)
    setError(undefined)
    try {
      await promoteSkill(client, target.id, name, idem())
      void message.success(t('mySkills.admin.promoted'))
      setTarget(undefined)
      void qc.invalidateQueries({ queryKey: SKILL_OVERVIEW_KEY })
      onPromoted?.()
    } catch (e) {
      setError(
        e instanceof ApiError && (e.code === 'conflict' || e.code === 'validation_failed')
          ? e.message
          : errorText(t, e),
      )
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <PersonalSkillsOverviewView
        data={q.data}
        onPromote={(r) => {
          setTarget(r)
          setName(suggestSkillName(r.title, r.id))
          setError(undefined)
        }}
      />
      <Modal
        open={!!target}
        title={target ? t('mySkills.admin.promoteTitle', { title: target.title }) : ''}
        onCancel={() => setTarget(undefined)}
        onOk={() => void promote()}
        okText={t('mySkills.admin.promote')}
        okButtonProps={{ disabled: !valid, loading: busy, 'data-action': 'skill-promote-confirm' } as never}
        destroyOnHidden
      >
        <Typography.Paragraph type="secondary">{t('mySkills.admin.promoteDesc')}</Typography.Paragraph>
        {error && <Alert type="error" showIcon title={error} style={{ marginBottom: tokens.space[3] }} />}
        <Form layout="vertical" component="div">
          <Form.Item
            label={t('mySkills.admin.promoteName')}
            extra={t('mySkills.admin.promoteNameHelp')}
            validateStatus={name && !valid ? 'error' : undefined}
          >
            <Input
              value={name}
              onChange={(e) => setName(e.target.value.trim())}
              style={{ fontFamily: tokens.font.familyMono }}
              data-zk="skill-promote-name"
            />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
