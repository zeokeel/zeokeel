// 随助理电脑提供的技能（第 20.4.4.1 节，ADR-459）：基础镜像里的工具（OfficeCLI）自带的官方技能。
// 员工只能查看全文、逐项开关（只影响本人）；内容随基础镜像更新，不能修改或删除。

import { ToolOutlined } from '@ant-design/icons'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { connectorSkillSummary } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, Markdown, px, tokens } from '@zeokeel/ui'
import { Alert, App, Card, Drawer, Skeleton, Switch, Typography } from 'antd'
import { useState } from 'react'

export const TOOL_SKILLS_KEY = ['platform.toolskill.list'] as const
const TOOL_SKILL_GET = 'platform.toolskill.get'

export interface ToolSkillItem {
  key: string
  name: string
  title: string
  description: string
  enabled: boolean
}
export interface ToolSkillTool {
  name: string
  title: string
  source?: string
  license?: string
  skills: ToolSkillItem[]
}
export interface ToolSkillList {
  available: boolean
  tools: ToolSkillTool[]
}
interface ToolSkillDetail {
  key: string
  title: string
  toolTitle: string
  content: string
  license?: string
}

/** 返回把 key 那一项改为 enabled 后的新列表（不改原对象）。 */
export function toggleToolSkill(data: ToolSkillList, key: string, enabled: boolean): ToolSkillList {
  return {
    ...data,
    tools: data.tools.map((t) => ({ ...t, skills: t.skills.map((s) => (s.key === key ? { ...s, enabled } : s)) })),
  }
}

/** 纯展示：按工具分组的技能卡片，每项带开关，点标题看全文。 */
export function ToolSkillGroupsView({
  data,
  admin = false,
  onOpen,
  onToggle,
}: {
  data: ToolSkillList
  /** 管理员技能页：只读，不显示本人开关。 */
  admin?: boolean
  onOpen: (key: string) => void
  onToggle: (key: string, enabled: boolean) => void
}) {
  const { t } = useTranslation()
  if (data.available && data.tools.length === 0) return null
  return (
    <Card data-zk="tool-skills" title={t('toolSkills.title')}>
      <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
        {admin ? t('toolSkills.adminIntro') : t('toolSkills.intro')}
      </Typography.Paragraph>
      {!data.available && (
        <Alert type="info" showIcon data-zk="tool-skills-unavailable" title={t('toolSkills.unavailable')} />
      )}
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
        {data.tools.map((g) => (
          <div key={g.name} data-zk="tool-skill-group" data-tool={g.name}>
            <Typography.Text strong style={{ display: 'block', marginBottom: tokens.space[2] }}>
              {t('toolSkills.from', { title: g.title })}
            </Typography.Text>
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: `repeat(auto-fill, minmax(${px(240)}, 1fr))`,
                gap: tokens.space[2],
              }}
            >
              {g.skills.map((s) => {
                const summary = connectorSkillSummary(s.description, s.title)
                return (
                  <div
                    key={s.key}
                    data-zk="tool-skill"
                    data-key={s.key}
                    style={{
                      padding: tokens.space[3],
                      borderRadius: tokens.radius.control,
                      border: `solid ${cssVar('color.border')}`,
                      borderWidth: 1,
                      background: cssVar('color.bgContainer'),
                      opacity: admin || s.enabled ? 1 : 0.75,
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[1] }}>
                      <ToolOutlined style={{ color: cssVar('color.textSecondary') }} />
                      <Typography.Link
                        onClick={() => onOpen(s.key)}
                        style={{ flex: 1, fontWeight: tokens.font.weight.medium }}
                        data-action="tool-skill-open"
                      >
                        {s.title}
                      </Typography.Link>
                      {!admin && (
                        <Switch
                          size="small"
                          checked={s.enabled}
                          aria-label={t('toolSkills.toggle', { title: s.title })}
                          data-action="tool-skill-toggle"
                          onChange={(v) => onToggle(s.key, v)}
                        />
                      )}
                    </div>
                    {summary && (
                      <div
                        style={{
                          marginTop: tokens.space[1],
                          fontSize: tokens.font.size.xs,
                          color: cssVar('color.textSecondary'),
                          display: '-webkit-box',
                          WebkitLineClamp: 2,
                          WebkitBoxOrient: 'vertical',
                          overflow: 'hidden',
                        }}
                      >
                        {summary}
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          </div>
        ))}
      </div>
    </Card>
  )
}

function ToolSkillDrawer({ skillKey, onClose }: { skillKey: string | undefined; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: [TOOL_SKILL_GET, skillKey],
    enabled: !!skillKey,
    queryFn: ({ signal }) => client.call<ToolSkillDetail>(TOOL_SKILL_GET, { key: skillKey }, { signal }),
  })
  return (
    <Drawer
      open={!!skillKey}
      onClose={onClose}
      size="large"
      title={q.data?.title ?? t('toolSkills.title')}
      data-zk="tool-skill-drawer"
    >
      {q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : !q.data ? (
        <Skeleton active paragraph={{ rows: 8 }} />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          <Alert type="info" showIcon title={t('toolSkills.readOnly', { title: q.data.toolTitle })} />
          <Markdown text={q.data.content} />
        </div>
      )}
    </Drawer>
  )
}

/** 工具技能列表（员工页与管理员页共用同一缓存键）。 */
function useToolSkillList() {
  const client = useApiClient()
  return useQuery({
    queryKey: TOOL_SKILLS_KEY,
    queryFn: ({ signal }) => client.call<ToolSkillList>('platform.toolskill.list', {}, { signal }),
  })
}

/** 员工"我的技能"：随助理电脑提供的技能，可逐项开关。 */
export function ToolSkillsSection() {
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const { t } = useTranslation()
  const q = useToolSkillList()
  const [open, setOpen] = useState<string | undefined>()
  const toggle = useMutation({
    mutationFn: (v: { key: string; enabled: boolean }) => client.call('platform.toolskill.set', v),
    onMutate: (v) => {
      const prev = qc.getQueryData<ToolSkillList>(TOOL_SKILLS_KEY)
      if (prev) qc.setQueryData(TOOL_SKILLS_KEY, toggleToolSkill(prev, v.key, v.enabled))
      return { prev }
    },
    onError: (_e, _v, ctx) => {
      if (ctx?.prev) qc.setQueryData(TOOL_SKILLS_KEY, ctx.prev)
      void message.error(t('toolSkills.toggleFailed'))
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: TOOL_SKILLS_KEY }),
  })
  if (q.isPending || q.isError) return null // 读不到时不影响个人技能
  return (
    <>
      <ToolSkillGroupsView
        data={q.data}
        onOpen={setOpen}
        onToggle={(key, enabled) => toggle.mutate({ key, enabled })}
      />
      <ToolSkillDrawer skillKey={open} onClose={() => setOpen(undefined)} />
    </>
  )
}

/** 管理员技能页：随助理电脑提供的全部工具技能（只读）。 */
export function ToolSkillsAdminSection() {
  const q = useToolSkillList()
  const [open, setOpen] = useState<string | undefined>()
  if (q.isPending || q.isError) return null
  return (
    <>
      <ToolSkillGroupsView data={q.data} admin onOpen={setOpen} onToggle={() => {}} />
      <ToolSkillDrawer skillKey={open} onClose={() => setOpen(undefined)} />
    </>
  )
}
