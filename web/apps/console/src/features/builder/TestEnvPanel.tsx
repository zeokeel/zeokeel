// 测试版：状态、示例数据、被拦截的外部副作用、重置与清空（第 6.20 节、12.11.3 节）。

import { DatabaseOutlined, ExportOutlined, RobotOutlined, SyncOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { TestEnvInfo } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, EnvBadge, ErrorState, Section, StatusTag, TimeText, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Descriptions, Skeleton, Space, Table, Typography } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import { useAction } from '../../shared/useAction.ts'
import { recentEffects, runTestEnvJob, testEnvEffectsQuery, testEnvExists, useDraft, useTestEnv } from './api.ts'
import { objectTitles } from './logic.ts'

type JobCap = 'sync' | 'seed' | 'reset' | 'clear'

const STATUS_COLOR: Record<string, 'green' | 'blue' | 'orange' | 'red' | 'default'> = {
  ready: 'green',
  provisioning: 'blue',
  syncing: 'blue',
  blocked: 'orange',
  failed: 'red',
  none: 'default',
}

/**
 * "让助手修复" 的预填消息（ADR-468）：把测试版的具体失败原因（最近一次同步错误、受阻原因、能力加载问题）交给应用搭建助手，
 * 请它读原因、修草稿并重试测试版同步。没有任何问题时返回空串。
 */
export function aiFixMessage(t: (key: string, opts: { reasons: string }) => string, te: TestEnvInfo): string {
  const lines: string[] = []
  if (te.lastError) lines.push(`- ${te.lastError}`)
  if (te.loadError && te.loadError !== te.lastError && !te.capabilityErrors?.length) lines.push(`- ${te.loadError}`)
  for (const c of te.capabilityErrors ?? []) lines.push(`- ${c.capability}：${c.reason}`)
  for (const b of te.blockedBy ?? []) {
    const at = [b.object, b.field].filter(Boolean).join('.')
    lines.push(`- ${at ? `${at}：` : ''}${b.reason}`)
  }
  if (lines.length === 0) return ''
  return t('builder.test.aiFixMessage', { reasons: lines.join('\n') })
}

/** 测试版状态说明的文案键（同步中 / 就绪 / 受阻 + 原因）。 */
export function testEnvSummaryKey(te: TestEnvInfo): string {
  return te.status === 'ready' && !te.inSync ? 'builder.test.pendingSync' : `builder.test.statusHint.${te.status}`
}

export interface TestEnvPanelProps {
  app: string
  /** 完整页面（构建工作室 · 测试版）：显示外部副作用、重置与清空。 */
  full?: boolean
  /** "让 AI 生成更真实的数据"（配置 AI 时）。 */
  onAiSeed?: () => void
  /** "让助手修复"（配置 AI 时）：参数为预填消息（aiFixMessage），由调用方发给应用搭建助手（ADR-468）。 */
  onAiFix?: (message: string) => void
  /** 附加区块（向导中的 "邀请同事试用"）。 */
  children?: ReactNode
}

export function TestEnvPanel({ app, full, onAiSeed, onAiFix, children }: TestEnvPanelProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { modal } = App.useApp()
  const { busy, run, message } = useAction()
  const te = useTestEnv(app)
  const draft = useDraft(app)
  const titles = useMemo(() => objectTitles(draft.data?.version.content), [draft.data])
  const effects = useQuery({
    ...testEnvEffectsQuery(client, app),
    enabled: !!full && testEnvExists(te.data),
    select: recentEffects,
  })
  // 正在执行的任务（每个按钮只显示自己的加载状态；任务进行中其他测试版操作不可用）
  const [pending, setPending] = useState<JobCap>()
  const job = (cap: JobCap, input: Record<string, unknown>, done: string) =>
    run(async () => {
      setPending(cap)
      try {
        await runTestEnvJob(client, qc, app, cap, input, {
          onSubmitted: () => void message.success(t(done)),
        })
      } finally {
        setPending(undefined)
      }
    })

  if (te.error) return <ErrorState error={te.error} onRetry={() => void te.refetch()} />
  if (te.isPending) return <Skeleton active />
  const info = te.data
  if (!info)
    return (
      <EmptyState
        illustration="start"
        title={t('builder.test.unavailable')}
        description={t('builder.test.unavailableHint')}
      />
    )
  const enc = encodeURIComponent(app)
  const rows = Object.entries(info.records)
  const total = rows.reduce((a, [, n]) => a + n, 0)
  const ready = info.status === 'ready'
  const fixMessage = onAiFix ? aiFixMessage(t, info) : ''
  const capErrors = info.capabilityErrors ?? []
  const showLoad = capErrors.length > 0 || (!!info.loadError && info.loadError !== info.lastError)
  const confirm = (kind: 'reset' | 'clear') =>
    modal.confirm({
      title: t(`builder.test.${kind}Title`),
      content: t(`builder.test.${kind}Confirm`, { count: total }),
      okText: t(`builder.test.${kind}`),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => void job(kind, kind === 'reset' ? { keepMembers: true } : {}, `builder.test.${kind}Started`),
    })

  return (
    <div data-zk="testenv" data-status={info.status} style={{ display: 'grid', gap: tokens.layout.cardGap }}>
      <Section
        title={
          <Space>
            <EnvBadge size="small" />
            {t('builder.test.status')}
          </Space>
        }
        extra={
          <Space wrap>
            {info.status === 'none' || info.status === 'failed' ? (
              <Button
                icon={<SyncOutlined />}
                loading={pending === 'sync'}
                disabled={busy && pending !== 'sync'}
                onClick={() => void job('sync', {}, 'builder.test.syncStarted')}
                data-action="sync"
              >
                {info.status === 'none' ? t('builder.test.create') : t('builder.test.retry')}
              </Button>
            ) : (
              !info.inSync && (
                <Button
                  icon={<SyncOutlined />}
                  loading={pending === 'sync'}
                  disabled={busy && pending !== 'sync'}
                  onClick={() => void job('sync', {}, 'builder.test.syncStarted')}
                  data-action="sync"
                >
                  {t('builder.test.sync')}
                </Button>
              )
            )}
            {onAiFix && fixMessage && (
              <Button icon={<RobotOutlined />} onClick={() => onAiFix(fixMessage)} data-action="ai-fix">
                {t('builder.test.aiFix')}
              </Button>
            )}
            <a href={`/t/${enc}/`} target="_blank" rel="noreferrer" data-action="open-test">
              <Button type="primary" icon={<ExportOutlined />} iconPlacement="end" disabled={!ready}>
                {t('builder.studio.openTest')}
              </Button>
            </a>
          </Space>
        }
      >
        <Descriptions
          size="small"
          column={{ xs: 1, md: 3 }}
          items={[
            {
              key: 'status',
              label: t('builder.test.status'),
              children: (
                <StatusTag
                  value={info.status}
                  dot
                  color={STATUS_COLOR[info.status] ?? 'default'}
                  label={t(`builder.test.state.${info.status}`, { defaultValue: info.status })}
                />
              ),
            },
            {
              key: 'version',
              label: t('builder.test.version'),
              children: info.inSync ? t('builder.test.inSync') : t('builder.test.notInSync'),
            },
            {
              key: 'sync',
              label: t('builder.test.lastSync'),
              children: <TimeText value={info.lastSyncAt} />,
            },
            { key: 'members', label: t('builder.test.members'), children: info.members },
            { key: 'usage', label: t('builder.test.usage'), children: info.usage.mutations7d },
            { key: 'effects', label: t('builder.test.effects'), children: info.interceptedEffects },
          ]}
        />
        <Typography.Paragraph type="secondary" style={{ margin: 0, marginTop: tokens.space[2] }}>
          {t(testEnvSummaryKey(info), { defaultValue: info.status })}
        </Typography.Paragraph>
        {info.lastError && (
          <Alert
            type="error"
            showIcon
            title={t('builder.test.lastError')}
            description={info.lastError}
            style={{ marginTop: tokens.space[3] }}
          />
        )}
        {showLoad && (
          <Alert
            type="warning"
            showIcon
            title={t('builder.test.loadProblem')}
            style={{ marginTop: tokens.space[3] }}
            data-zk="testenv-load-errors"
            description={
              capErrors.length > 0 ? (
                <ul style={{ margin: 0, paddingLeft: tokens.space[4] }}>
                  {capErrors.map((c) => (
                    <li key={c.capability}>
                      <Typography.Text strong>{c.title || t('builder.test.unnamedCapability')}</Typography.Text>：
                      {c.reason}
                    </li>
                  ))}
                </ul>
              ) : (
                info.loadError
              )
            }
          />
        )}
        {info.blockedBy && info.blockedBy.length > 0 && (
          <Alert
            type="warning"
            showIcon
            title={t('builder.test.blocked')}
            style={{ marginTop: tokens.space[3] }}
            description={
              <ul style={{ margin: 0, paddingLeft: tokens.space[4] }}>
                {info.blockedBy.map((b) => (
                  <li key={`${b.object ?? ''}/${b.field ?? ''}/${b.reason}`}>
                    {[b.object, b.field].filter(Boolean).join('.')}
                    {b.object || b.field ? '：' : ''}
                    {b.reason}
                  </li>
                ))}
              </ul>
            }
          />
        )}
      </Section>

      <Section
        title={t('builder.test.data')}
        extra={
          <Space wrap>
            <Button
              icon={<DatabaseOutlined />}
              disabled={!ready || (busy && pending !== 'seed')}
              loading={pending === 'seed'}
              onClick={() => void job('seed', { perObject: 20 }, 'builder.test.seedStarted')}
              data-action="seed"
            >
              {t('builder.test.seed')}
            </Button>
            {onAiSeed && (
              <Button icon={<RobotOutlined />} disabled={!ready} onClick={onAiSeed} data-action="ai-seed">
                {t('builder.test.aiSeed')}
              </Button>
            )}
          </Space>
        }
      >
        {rows.length === 0 || total === 0 ? (
          <EmptyState size="compact" illustration="inbox" title={t('builder.test.noData')} />
        ) : (
          <Space wrap size={[tokens.space[4], tokens.space[2]]}>
            {rows.map(([o, n]) => (
              <span key={o}>
                <Typography.Text type="secondary">{titles.get(o) ?? o}</Typography.Text>{' '}
                <Typography.Text strong>{n}</Typography.Text>
              </span>
            ))}
          </Space>
        )}
      </Section>

      {children}

      {full && (
        <Section title={t('builder.test.effectsTitle')}>
          <Typography.Paragraph type="secondary">{t('builder.test.effectsHint')}</Typography.Paragraph>
          {effects.error ? (
            <ErrorState error={effects.error} onRetry={() => void effects.refetch()} />
          ) : (
            <Table
              size="small"
              rowKey="id"
              loading={effects.isPending}
              pagination={false}
              dataSource={effects.data?.items ?? []}
              locale={{
                emptyText: (
                  <EmptyState
                    size="compact"
                    illustration="inbox"
                    title={t('builder.test.noEffects')}
                    description={t('builder.test.noEffectsHint')}
                  />
                ),
              }}
              columns={[
                {
                  key: 'at',
                  title: t('builder.test.at'),
                  render: (_, e) => <TimeText value={e.at} seconds />,
                  width: 180,
                },
                {
                  key: 'kind',
                  title: t('builder.test.kind'),
                  render: (_, e) => t(`builder.effect.${e.kind}`, { defaultValue: e.kind }),
                },
                { key: 'source', title: t('builder.test.source'), dataIndex: 'source' },
                { key: 'target', title: t('builder.test.target'), dataIndex: 'target' },
              ]}
            />
          )}
        </Section>
      )}

      {full && (
        <Section title={t('builder.test.danger')}>
          <Space wrap>
            <Button
              danger
              disabled={info.status === 'none' || busy}
              loading={pending === 'clear'}
              onClick={() => confirm('clear')}
              data-action="clear"
            >
              {t('builder.test.clear')}
            </Button>
            <Button
              danger
              disabled={info.status === 'none' || busy}
              loading={pending === 'reset'}
              onClick={() => confirm('reset')}
              data-action="reset"
            >
              {t('builder.test.reset')}
            </Button>
          </Space>
        </Section>
      )}
    </div>
  )
}
