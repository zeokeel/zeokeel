import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type AutoRule,
  type AutoRuleHit,
  type AutoRulePolicy,
  listAutoRuleHits,
  listAutoRules,
  revokeAutoRule,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, PageHeader, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Card, Drawer, List, Space, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'

export const AUTO_RULES_KEY = ['assistant.autoRules'] as const
export const autoRuleHitsKey = (ruleId: string) => ['assistant.autoRuleHits', ruleId] as const

/** 规则列表视图（纯视图）：范围、包含的操作、有效期、最近自动执行；撤销与查看记录。 */
export function AutoRulesView({
  items,
  policy,
  busy,
  onRevoke,
  onHits,
}: {
  items: AutoRule[]
  policy: AutoRulePolicy
  busy?: boolean
  onRevoke: (r: AutoRule) => void
  onHits: (r: AutoRule) => void
}) {
  const { t } = useTranslation()
  const fmt = useDateTime()
  return (
    <Space orientation="vertical" size="middle" style={{ width: '100%' }} data-zk="auto-rules">
      {!policy.enabled && (
        <Alert type="warning" showIcon title={t('autoRule.page.paused')} data-zk="auto-rules-paused" />
      )}
      {policy.enabled && policy.maxRisk === 'low' && <Alert type="info" showIcon title={t('autoRule.page.lowOnly')} />}
      {items.length === 0 ? (
        <EmptyState size="inline" title={t('autoRule.page.empty')} />
      ) : (
        <List
          dataSource={items}
          rowKey="id"
          renderItem={(r) => (
            <List.Item
              data-rule={r.id}
              actions={[
                <RowActions
                  key="actions"
                  actions={[
                    { key: 'hits', label: t('autoRule.page.hits'), action: 'auto-rule-hits', onClick: () => onHits(r) },
                    {
                      key: 'revoke',
                      label: r.expired ? t('autoRule.page.remove') : t('autoRule.revoke'),
                      action: 'auto-rule-revoke',
                      danger: true,
                      disabled: !!busy,
                      confirm: { title: t('autoRule.page.revokeConfirm') },
                      onClick: () => onRevoke(r),
                    },
                  ]}
                />,
              ]}
            >
              <List.Item.Meta
                title={
                  <Space wrap>
                    <span>{r.label}</span>
                    <StatusTag tone="neutral">{t(`autoRule.scope.${r.scope}`)}</StatusTag>
                    {r.expired && <StatusTag tone="warning">{t('autoRule.page.expired')}</StatusTag>}
                  </Space>
                }
                description={
                  <span
                    style={{
                      display: 'flex',
                      flexDirection: 'column',
                      gap: tokens.space[1],
                      fontSize: tokens.font.size.xs,
                    }}
                  >
                    {r.scope === 'object' && r.covers.length > 0 && (
                      <span>{t('autoRule.covers', { list: r.covers.join('、') })}</span>
                    )}
                    <span style={{ color: cssVar('color.textSecondary') }}>
                      {[
                        r.createdAt ? t('autoRule.page.created', { time: fmt(r.createdAt) }) : '',
                        r.expiresAt
                          ? r.expired
                            ? t('autoRule.page.expired')
                            : t('autoRule.page.expiresAt', { time: fmt(r.expiresAt) })
                          : t('autoRule.page.noExpiry'),
                        r.lastUsedAt
                          ? t('autoRule.page.lastUsed', { time: fmt(r.lastUsedAt), count: r.useCount ?? 0 })
                          : t('autoRule.page.neverUsed'),
                      ]
                        .filter(Boolean)
                        .join(' · ')}
                    </span>
                  </span>
                }
              />
            </List.Item>
          )}
        />
      )}
    </Space>
  )
}

/** 命中记录（纯视图）。 */
export function AutoRuleHitsView({ items }: { items: AutoRuleHit[] }) {
  const { t } = useTranslation()
  const fmt = useDateTime()
  if (items.length === 0) return <EmptyState size="inline" title={t('autoRule.page.hitsEmpty')} />
  return (
    <List
      size="small"
      dataSource={items}
      renderItem={(h, i) => (
        <List.Item
          key={`${h.at}-${i}`}
          actions={
            h.conversationId
              ? [
                  <Link key="open" to={`/assistant/c/${encodeURIComponent(h.conversationId)}`}>
                    {t('autoRule.page.openConversation')}
                  </Link>,
                ]
              : []
          }
        >
          <Space>
            <Typography.Text type="secondary">{fmt(h.at)}</Typography.Text>
            <span>{h.title}</span>
          </Space>
        </List.Item>
      )}
    />
  )
}

function HitsDrawer({ rule, onClose }: { rule: AutoRule | undefined; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: autoRuleHitsKey(rule?.id ?? ''),
    enabled: rule !== undefined,
    queryFn: ({ signal }) => listAutoRuleHits(client, rule?.id as string, { signal }),
  })
  return (
    <Drawer open={rule !== undefined} onClose={onClose} title={t('autoRule.page.hitsTitle')} size="default">
      {rule && (
        <Typography.Paragraph type="secondary" style={{ marginBottom: tokens.space[2] }}>
          {rule.label}
        </Typography.Paragraph>
      )}
      {q.error ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <AutoRuleHitsView items={q.data?.items ?? []} />
      )}
    </Drawer>
  )
}

/** /me/assistant-rules：助理自动执行规则（ADR-265）。 */
export function AssistantRulesPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [hitsOf, setHitsOf] = useState<AutoRule>()
  const q = useQuery({ queryKey: AUTO_RULES_KEY, queryFn: ({ signal }) => listAutoRules(client, { signal }) })
  return (
    <>
      <PageHeader title={t('autoRule.page.title')} description={t('autoRule.page.subtitle')} />
      <Card>
        {q.error && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : q.data === undefined ? (
          <Card loading variant="borderless" />
        ) : (
          <AutoRulesView
            items={q.data.items}
            policy={q.data.policy}
            busy={busy}
            onHits={setHitsOf}
            onRevoke={(r) =>
              void run(async () => {
                await revokeAutoRule(client, r.id, idem())
                void message.success(t('autoRule.revoked'))
                await qc.invalidateQueries({ queryKey: AUTO_RULES_KEY })
              })
            }
          />
        )}
      </Card>
      <HitsDrawer rule={hitsOf} onClose={() => setHitsOf(undefined)} />
    </>
  )
}
