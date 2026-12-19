// /admin/integrations/bots：企业机器人列表（第 23 章 5.7.5，ADR-394）。

import { useQuery } from '@tanstack/react-query'
import { BOT_LIST_KEY, type BotListItem, listBots } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, PageHeader, StatusTag, tokens, ZkLink } from '@zeokeel/ui'
import { Button, Card, Skeleton, Space, Table, Typography } from 'antd'
import { useNavigate } from 'react-router'
import { channelSummary } from './botLogic.ts'

const P = 'botsPage'

export function BotsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const q = useQuery({ queryKey: BOT_LIST_KEY, queryFn: ({ signal }) => listBots(client, { signal }) })
  const create = (
    <ZkLink to="/admin/integrations/bots/new">
      <Button type="primary" data-action="bot-create">
        {t(`${P}.create`)}
      </Button>
    </ZkLink>
  )
  const items = q.data?.items ?? []
  return (
    <div data-zk="bots-page">
      <PageHeader
        title={t('bots.title')}
        description={t(`${P}.subtitle`)}
        actions={items.length > 0 ? create : undefined}
      />
      {q.isPending ? (
        <Skeleton active paragraph={{ rows: 5 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState
          illustration="inbox"
          title={t(`${P}.emptyTitle`)}
          description={t(`${P}.emptyDesc`)}
          action={create}
        />
      ) : (
        <Card>
          <Table<BotListItem>
            rowKey="id"
            dataSource={items}
            pagination={false}
            scroll={{ x: 'max-content' }}
            onRow={(r) => ({
              onClick: () => navigate(`/admin/integrations/bots/${r.id}`),
              style: { cursor: 'pointer' },
              'data-bot': r.name,
            })}
            columns={[
              {
                title: t(`${P}.col.name`),
                key: 'name',
                render: (_: unknown, r) => (
                  <div style={{ minWidth: 180, maxWidth: 360 }}>
                    <ZkLink to={`/admin/integrations/bots/${r.id}`} onClick={(e) => e.stopPropagation()}>
                      <Typography.Text strong>{r.name}</Typography.Text>
                    </ZkLink>
                    {r.intro && (
                      <Typography.Text
                        type="secondary"
                        ellipsis
                        style={{ display: 'block', fontSize: tokens.font.size.xs }}
                      >
                        {r.intro}
                      </Typography.Text>
                    )}
                  </div>
                ),
              },
              {
                title: t(`${P}.col.status`),
                key: 'status',
                render: (_: unknown, r) => (
                  <StatusTag
                    tone={r.enabled ? 'success' : 'neutral'}
                    dot
                    label={t(r.enabled ? `${P}.enabled` : `${P}.disabled`)}
                  />
                ),
              },
              {
                title: t(`${P}.col.audience`),
                key: 'aud',
                render: (_: unknown, r) =>
                  r.audience === 'external' ? (
                    <StatusTag tone="accent" label={t(`${P}.audienceShort.external`)} />
                  ) : (
                    t(`${P}.audienceShort.internal`)
                  ),
              },
              {
                title: t(`${P}.col.kbs`),
                key: 'kbs',
                align: 'right',
                render: (_: unknown, r) => t(`${P}.kbCount`, { count: r.kbs }),
              },
              {
                title: t(`${P}.col.channels`),
                key: 'ch',
                render: (_: unknown, r) => {
                  const s = channelSummary(r)
                  if (s.enabled.length === 0)
                    return <Typography.Text type="secondary">{t(`${P}.noChannel`)}</Typography.Text>
                  return (
                    <Space size={tokens.space[1]} wrap>
                      {s.enabled.map((k) => t(`${P}.channelKind.${k}`)).join('、')}
                      {s.errors > 0 && <StatusTag tone="error" label={t(`${P}.channelErrors`, { count: s.errors })} />}
                    </Space>
                  )
                },
              },
              {
                title: t(`${P}.col.week`),
                key: 'week',
                align: 'right',
                render: (_: unknown, r) => (
                  <span className="zk-tabular">
                    {r.questions7d}
                    {r.unanswered7d > 0 && (
                      <Typography.Text type="secondary" style={{ display: 'block', fontSize: tokens.font.size.xs }}>
                        {t(`${P}.unansweredOf`, { count: r.unanswered7d })}
                      </Typography.Text>
                    )}
                  </span>
                ),
              },
              {
                title: t(`${P}.col.gaps`),
                key: 'gaps',
                align: 'right',
                render: (_: unknown, r) =>
                  r.openGaps > 0 ? (
                    <StatusTag tone="warning" label={String(r.openGaps)} />
                  ) : (
                    <Typography.Text type="secondary">0</Typography.Text>
                  ),
              },
            ]}
          />
        </Card>
      )}
    </div>
  )
}
