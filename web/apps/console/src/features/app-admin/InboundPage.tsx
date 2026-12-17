import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import type {
  InboundItem,
  InboundListOutput,
  InboundLogItem,
  InboundLogsInput,
  InboundLogsOutput,
  InboundOutcome,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  EmptyState,
  ErrorState,
  errorText,
  PageHeader,
  StatusTag,
  type StatusTone,
  TimeText,
  tokens,
} from '@zeokeel/ui'
import { Alert, Button, Card, Select, Space, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { useParams } from 'react-router'

const OUTCOME_TONE: Record<InboundOutcome, StatusTone> = {
  accepted: 'success',
  ignored: 'neutral',
  duplicate: 'neutral',
  rejected: 'error',
  failed: 'error',
}

/**
 * /studio/:app/settings/inbound：入站接口与公开表单（<app>.inbound.list / logs，ADR-081、086）。
 * 地址、测试版地址、需要设置的密钥、最近 24 小时的接收情况与接收记录。
 */
export function InboundPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const list = useQuery({
    queryKey: [app, 'inbound.list'],
    queryFn: () => client.call<InboundListOutput>(`${app}.inbound.list`),
  })
  const [name, setName] = useState<string | undefined>()
  const [outcome, setOutcome] = useState<InboundOutcome | undefined>()
  const logs = useInfiniteQuery({
    queryKey: [app, 'inbound.logs', name, outcome],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => {
      const args: InboundLogsInput = { limit: 50 }
      if (name) args.name = name
      if (outcome) args.outcome = outcome
      if (pageParam) args.before = pageParam
      return client.call<InboundLogsOutput>(`${app}.inbound.logs`, { ...args })
    },
    getNextPageParam: (last) => last.nextBefore,
  })
  const items = list.data?.items ?? []
  const rows = logs.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <div data-page="studio-inbound">
      <PageHeader title={t('inbound.title')} />
      <Space orientation="vertical" size="large" style={{ width: '100%' }}>
        <Card
          title={t('inbound.title')}
          extra={
            <Button
              onClick={() => {
                void list.refetch()
                void logs.refetch()
              }}
            >
              {t('inbound.refresh')}
            </Button>
          }
        >
          <Typography.Paragraph type="secondary">{t('inbound.intro')}</Typography.Paragraph>
          {list.error && <Alert type="error" showIcon title={errorText(t, list.error)} />}
          {!list.isPending && !list.error && items.length === 0 ? (
            <EmptyState size="compact" title={t('inbound.empty')} description={t('inbound.emptyHint')} />
          ) : (
            <InboundCards items={items} />
          )}
        </Card>
        {items.length > 0 && (
          <Card
            title={t('inbound.logs')}
            extra={
              <Space wrap>
                <Select
                  allowClear
                  placeholder={t('inbound.name')}
                  style={{ minWidth: 160 }}
                  value={name}
                  onChange={(v) => setName(v)}
                  options={items.map((i) => ({ value: i.name, label: i.title || i.name }))}
                />
                <Select
                  allowClear
                  placeholder={t('inbound.outcome')}
                  style={{ minWidth: 120 }}
                  value={outcome}
                  onChange={(v) => setOutcome(v)}
                  options={(Object.keys(OUTCOME_TONE) as InboundOutcome[]).map((o) => ({
                    value: o,
                    label: t(`inbound.outcomes.${o}`),
                  }))}
                />
              </Space>
            }
          >
            <Typography.Paragraph type="secondary">{t('inbound.logsHint')}</Typography.Paragraph>
            {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
            {logs.error && logs.data === undefined ? (
              <ErrorState error={logs.error} onRetry={() => void logs.refetch()} />
            ) : (
              <InboundLogTable items={rows} loading={logs.isPending} />
            )}
            {logs.hasNextPage && (
              <div style={{ textAlign: 'center', marginTop: tokens.space[3] }}>
                <Button loading={logs.isFetchingNextPage} onClick={() => void logs.fetchNextPage()}>
                  {t('inbound.loadMore')}
                </Button>
              </div>
            )}
          </Card>
        )}
      </Space>
    </div>
  )
}

/** 入站接口与公开表单的卡片列表。 */
export function InboundCards({ items }: { items: InboundItem[] }) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" size="middle" style={{ width: '100%' }} data-testid="inbound-cards">
      {items.map((it) => (
        <Card
          key={`${it.kind}/${it.name}`}
          size="small"
          type="inner"
          data-inbound={it.name}
          title={
            <Space wrap>
              <StatusTag tone={it.kind === 'inbound' ? 'processing' : 'accent'}>
                {t(`inbound.kinds.${it.kind}`)}
              </StatusTag>
              <span>{it.title || it.name}</span>
              <Typography.Text type="secondary" code>
                {it.name}
              </Typography.Text>
              {!it.enabled && <Tag>{t('inbound.disabled')}</Tag>}
            </Space>
          }
          extra={
            it.kind === 'public_form' && it.enabled ? (
              <a href={it.url} target="_blank" rel="noreferrer">
                {t('inbound.open')}
              </a>
            ) : null
          }
        >
          <dl
            className="zk-inbound-dl"
            style={{
              display: 'grid',
              gridTemplateColumns: 'max-content 1fr',
              gap: `${tokens.space[1]}px ${tokens.space[3]}px`,
              margin: 0,
            }}
          >
            <dt>{t('inbound.url')}</dt>
            <dd style={{ margin: 0 }}>
              <Typography.Text copyable={{ text: it.url }} code>
                {it.url}
              </Typography.Text>
            </dd>
            {it.testUrl && (
              <>
                <dt>{t('inbound.testUrl')}</dt>
                <dd style={{ margin: 0 }}>
                  <Typography.Text copyable={{ text: it.testUrl }} code>
                    {it.testUrl}
                  </Typography.Text>
                </dd>
              </>
            )}
            <dt>{t('inbound.mode')}</dt>
            <dd style={{ margin: 0 }}>
              {t(`inbound.modes.${it.mode}`)}
              {it.capability ? ` · ${it.capability}` : ''}
            </dd>
            {it.auth && (
              <>
                <dt>{t('inbound.auth')}</dt>
                <dd style={{ margin: 0 }}>
                  {t(`inbound.auths.${it.auth}`)}
                  {it.accept ? ` · ${t('inbound.accept')} ${it.accept}` : ''}
                </dd>
              </>
            )}
            {it.secretRef && (
              <>
                <dt>{t('inbound.secret')}</dt>
                <dd style={{ margin: 0 }}>
                  <Typography.Text type="secondary">{t('inbound.secretHint', { name: it.secretRef })}</Typography.Text>
                </dd>
              </>
            )}
            <dt>{t('inbound.recent')}</dt>
            <dd style={{ margin: 0 }}>
              <Space wrap size="small">
                <StatusTag tone="success">{t('inbound.okCount', { n: it.ok24h })}</StatusTag>
                {it.failed24h > 0 && (
                  <StatusTag tone="error">{t('inbound.failedCount', { n: it.failed24h })}</StatusTag>
                )}
                <Typography.Text type="secondary">
                  {t('inbound.lastAt')}：{it.lastAt ? <TimeText value={it.lastAt} seconds /> : t('inbound.never')}
                </Typography.Text>
              </Space>
            </dd>
          </dl>
        </Card>
      ))}
    </Space>
  )
}

/** 接收记录表。 */
export function InboundLogTable({ items, loading }: { items: InboundLogItem[]; loading: boolean }) {
  const { t } = useTranslation()
  return (
    <Table
      rowKey="id"
      size="small"
      loading={loading}
      dataSource={items}
      pagination={false}
      scroll={{ x: true }}
      columns={[
        { title: t('inbound.at'), dataIndex: 'at', render: (v: string) => <TimeText value={v} seconds />, width: 180 },
        { title: t('inbound.name'), dataIndex: 'name' },
        {
          title: t('inbound.outcome'),
          dataIndex: 'outcome',
          render: (o: InboundOutcome) => <StatusTag tone={OUTCOME_TONE[o]}>{t(`inbound.outcomes.${o}`)}</StatusTag>,
        },
        { title: t('inbound.status'), dataIndex: 'status' },
        { title: t('inbound.ip'), dataIndex: 'remoteIp', render: (v: string | null) => v ?? '' },
        { title: t('inbound.error'), dataIndex: 'error', render: (v: string | null) => v ?? '' },
        { title: t('inbound.duration'), dataIndex: 'durationMs', render: (n: number) => t('inbound.ms', { n }) },
      ]}
    />
  )
}
