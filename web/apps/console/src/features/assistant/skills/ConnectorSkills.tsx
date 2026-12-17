// 随连接器提供的技能（第 23.5.3.2 节，ADR-419）：员工“我的技能”与管理员技能页里的只读分组。
// 技能随连接器包导入、升级，员工和管理员都不能在这里改或删；员工的技能只在连接器开通、打开且已授权时生效。

import { ApiOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import { connectorSkillSummary } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, Markdown, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Card, Drawer, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import {
  CATALOG_KEY,
  type Catalog,
  CONNECTOR_SKILL_GET,
  CONNECTORS_KEY,
  CONNECTORS_PATH,
  type ConnectorMine,
  type ConnectorSkillDetail,
  type ConnectorSkillGroup,
  catalogSkillGroups,
  employeeSkillGroups,
} from '../../../shared/connectors.ts'

/** 纯展示：按连接器分组的技能卡片，点开看全文。 */
export function ConnectorSkillGroupsView({
  groups,
  admin = false,
  onOpen,
}: {
  groups: ConnectorSkillGroup[]
  admin?: boolean
  onOpen: (key: string) => void
}) {
  const { t } = useTranslation()
  if (groups.length === 0) return null
  return (
    <Card data-zk="connector-skills" title={t('connectorSkills.title')}>
      <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
        {admin ? t('connectorSkills.adminIntro') : t('connectorSkills.intro')}
      </Typography.Paragraph>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
        {groups.map((g) => (
          <div key={g.name} data-zk="connector-skill-group" data-connector={g.name}>
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: tokens.space[2],
                flexWrap: 'wrap',
                marginBottom: tokens.space[2],
              }}
            >
              <Typography.Text strong>{t('connectorSkills.from', { title: g.title })}</Typography.Text>
              {!admin && (
                <StatusTag tone={g.active ? 'success' : 'neutral'} data-zk="connector-skill-state">
                  {g.active ? t('connectorSkills.active') : t('connectorSkills.inactive')}
                </StatusTag>
              )}
            </div>
            {!admin && !g.active && (
              <Alert
                type="info"
                showIcon
                style={{ marginBottom: tokens.space[2] }}
                data-zk="connector-skill-hint"
                title={g.hint || t('connectorSkills.inactiveHint', { title: g.title })}
                action={
                  g.needsAction ? (
                    <Link to={CONNECTORS_PATH} data-action="connector-skill-authorize">
                      {t('connectorSkills.authorize')}
                    </Link>
                  ) : undefined
                }
              />
            )}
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
                  <button
                    type="button"
                    key={s.key}
                    data-zk="connector-skill"
                    data-key={s.key}
                    onClick={() => onOpen(s.key)}
                    style={{
                      textAlign: 'left',
                      cursor: 'pointer',
                      padding: tokens.space[3],
                      borderRadius: tokens.radius.control,
                      border: `solid ${cssVar('color.border')}`,
                      borderWidth: 1,
                      background: cssVar('color.bgContainer'),
                      color: cssVar('color.text'),
                      opacity: admin || g.active ? 1 : 0.75,
                      font: 'inherit',
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[1] }}>
                      <ApiOutlined style={{ color: cssVar('color.textSecondary') }} />
                      <span style={{ fontWeight: tokens.font.weight.medium }}>{s.title}</span>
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
                  </button>
                )
              })}
            </div>
          </div>
        ))}
      </div>
    </Card>
  )
}

/** 技能全文（只读）。 */
export function ConnectorSkillDrawer({ skillKey, onClose }: { skillKey: string | undefined; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: [CONNECTOR_SKILL_GET, skillKey],
    enabled: !!skillKey,
    queryFn: ({ signal }) => client.call<ConnectorSkillDetail>(CONNECTOR_SKILL_GET, { key: skillKey }, { signal }),
  })
  return (
    <Drawer
      open={!!skillKey}
      onClose={onClose}
      size="large"
      title={q.data?.title ?? t('connectorSkills.title')}
      data-zk="connector-skill-drawer"
    >
      {q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : !q.data ? (
        <Skeleton active paragraph={{ rows: 8 }} />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          <Alert type="info" showIcon title={t('connectorSkills.readOnly', { title: q.data.connectorTitle })} />
          <Markdown text={q.data.content} />
        </div>
      )}
    </Drawer>
  )
}

/** 员工“我的技能”：开放给本人的连接器的技能。 */
export function ConnectorSkillsSection() {
  const client = useApiClient()
  const q = useQuery({
    queryKey: CONNECTORS_KEY,
    queryFn: ({ signal }) => client.call<ConnectorMine>('platform.connector.mine', {}, { signal }),
  })
  const [open, setOpen] = useState<string | undefined>()
  if (q.isPending) return null
  if (q.isError) return null // 连接器读不到时不影响个人技能
  return (
    <>
      <ConnectorSkillGroupsView groups={employeeSkillGroups(q.data)} onOpen={setOpen} />
      <ConnectorSkillDrawer skillKey={open} onClose={() => setOpen(undefined)} />
    </>
  )
}

/** 管理员技能页：已导入连接器随包提供的技能。 */
export function ConnectorSkillsAdminSection() {
  const client = useApiClient()
  const q = useQuery({
    queryKey: CATALOG_KEY,
    queryFn: ({ signal }) => client.call<Catalog>('platform.connector.catalog', {}, { signal }),
  })
  const [open, setOpen] = useState<string | undefined>()
  if (q.isPending || q.isError) return null
  return (
    <>
      <ConnectorSkillGroupsView groups={catalogSkillGroups(q.data)} admin onOpen={setOpen} />
      <ConnectorSkillDrawer skillKey={open} onClose={() => setOpen(undefined)} />
    </>
  )
}
