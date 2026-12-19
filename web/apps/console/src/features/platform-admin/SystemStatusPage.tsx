import { useQuery } from '@tanstack/react-query'
import type {
  SystemFailedJob,
  SystemInstance,
  SystemOps,
  SystemQueueStat,
  SystemStatusOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag, type StatusTone } from '@zeokeel/ui'
import { Alert, Card, Col, Descriptions, Row, Skeleton, Space, Table, Typography } from 'antd'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { AdminPage } from './AdminPage.tsx'
import { overallStatus } from './adminLogic.ts'
import { type HealthCard, healthCards, opsView } from './healthLogic.ts'

const TONE: Record<string, StatusTone> = { ok: 'success', degraded: 'warning', down: 'error' }

export function HealthTag({ status }: { status: string }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={TONE[status] ?? 'neutral'}>{t(`system.statusName.${status}`, { defaultValue: status })}</StatusTag>
  )
}

/** 助理 / 模型与计费 / 运行环境三张健康卡（ADR-248）：状态 + 关键数字 + 原因 + 去处理的链接。 */
export function SystemHealthCards({ cards }: { cards: HealthCard[] }) {
  const { t } = useTranslation()
  if (cards.length === 0) return null
  return (
    <Row gutter={[12, 12]} data-testid="system-health">
      {cards.map((c) => (
        <Col key={c.key} xs={24} md={8}>
          <Card
            size="small"
            data-testid={`system-health-${c.key}`}
            title={t(`systemHealth.card.${c.key}`)}
            extra={<StatusTag tone={c.tone}>{t(`systemHealth.status.${c.status}`)}</StatusTag>}
            style={{ height: '100%' }}
          >
            <Space orientation="vertical" size={6} style={{ width: '100%' }}>
              {c.facts.length > 0 && (
                <Descriptions
                  size="small"
                  column={1}
                  items={c.facts.map((f) => ({
                    key: f.key,
                    label: t(`systemHealth.fact.${f.key}`),
                    children:
                      typeof f.value === 'string' ? (
                        t(`systemHealth.mode.${f.value}`)
                      ) : f.tone === 'warning' ? (
                        <StatusTag tone="warning" data-zk="health-fact-warning">
                          {f.value}
                        </StatusTag>
                      ) : (
                        f.value
                      ),
                  }))}
                />
              )}
              {c.reason && <Typography.Text type="secondary">{t(`systemHealth.reason.${c.reason}`)}</Typography.Text>}
              {c.detail && <Typography.Text type="secondary">{c.detail}</Typography.Text>}
              {c.note && <Typography.Text type="secondary">{t(`systemHealth.note.${c.note}`)}</Typography.Text>}
              <Link to={c.link}>{t(`systemHealth.action.${c.link === '/admin/models' ? 'ai' : c.key}`)}</Link>
            </Space>
          </Card>
        </Col>
      ))}
    </Row>
  )
}

/** 运维检查卡（ADR-481）：doctor 的沙箱基础镜像 / 磁盘剩余空间 / 队列健康，与近 24 小时最终失败任务的错误。 */
export function SystemOpsCard({ ops }: { ops: SystemOps | undefined }) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const v = opsView(ops)
  if (!v) return null
  return (
    <Card
      size="small"
      data-testid="system-ops"
      title={t('systemHealth.ops.title')}
      extra={<StatusTag tone={v.tone}>{t(`systemHealth.ops.overall.${v.tone}`)}</StatusTag>}
    >
      <Space orientation="vertical" size={8} style={{ width: '100%' }}>
        {v.checks.length > 0 && (
          <Descriptions
            size="small"
            column={1}
            items={v.checks.map((c) => ({
              key: c.id,
              label: c.name,
              children: (
                <Space orientation="vertical" size={2}>
                  <Space size="small" wrap>
                    <StatusTag tone={c.tone}>
                      {t(`systemHealth.ops.checkStatus.${c.status}`, { defaultValue: c.status })}
                    </StatusTag>
                    {c.message && <Typography.Text type="secondary">{c.message}</Typography.Text>}
                  </Space>
                  {c.details?.map((d) => (
                    <Typography.Text key={d} type="secondary">
                      {d}
                    </Typography.Text>
                  ))}
                </Space>
              ),
            }))}
          />
        )}
        <Table<SystemFailedJob>
          rowKey="id"
          size="small"
          pagination={false}
          title={() => t('systemHealth.ops.failedTitle')}
          dataSource={v.failedJobs}
          locale={{ emptyText: <EmptyState size="compact" title={t('systemHealth.ops.failedEmpty')} /> }}
          scroll={{ x: true }}
          columns={[
            { title: t('systemHealth.ops.kind'), dataIndex: 'kind' },
            { title: t('systemHealth.ops.queue'), dataIndex: 'queue' },
            { title: t('systemHealth.ops.finishedAt'), dataIndex: 'finishedAt', render: (x?: string) => dt(x) },
            {
              title: t('systemHealth.ops.lastError'),
              dataIndex: 'lastError',
              render: (x?: string) => (
                <Typography.Text type="secondary" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                  {x ?? '—'}
                </Typography.Text>
              ),
            },
          ]}
        />
        {v.failedJobs.length > 0 && <Link to="/admin/jobs">{t('systemHealth.ops.jobsLink')}</Link>}
      </Space>
    </Card>
  )
}

export function SystemStatusView({ s }: { s: SystemStatusOutput }) {
  const { t } = useTranslation()
  const dt = useDateTime()
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Descriptions
        bordered
        size="small"
        column={3}
        items={[
          { key: 'v', label: t('system.version'), children: s.version ?? '—' },
          { key: 'o', label: t('ops.status'), children: <HealthTag status={overallStatus(s)} /> },
          { key: 'c', label: t('system.checkedAt'), children: dt(s.checkedAt) },
          { key: 'db', label: t('system.database'), children: `PostgreSQL ${s.database.serverVersion}` },
          { key: 'sv', label: t('system.schemaVersion'), children: s.database.schemaVersion },
          {
            key: 'apps',
            label: t('system.apps'),
            children: Object.entries(s.apps)
              .map(([k, n]) => `${t(`system.appStatus.${k}`, { defaultValue: k })} ${n}`)
              .join(' · '),
          },
          ...(s.assistant
            ? [
                {
                  key: 'ai',
                  label: t('aiModel.title'),
                  span: 3,
                  children: (
                    <Space size="small" wrap>
                      <StatusTag tone={s.assistant.enabled ? 'success' : 'neutral'}>
                        {s.assistant.enabled ? t('aiModel.enabled') : t('aiModel.disabled')}
                      </StatusTag>
                      <StatusTag tone={s.assistant.configured ? 'success' : 'warning'}>
                        {s.assistant.configured ? t('aiModel.configured') : t('aiModel.notConfigured')}
                      </StatusTag>
                      <Link to="/admin/models">{t('aiModel.settingsLinkAction')}</Link>
                    </Space>
                  ),
                },
              ]
            : []),
        ]}
      />
      <SystemHealthCards cards={healthCards(s.health)} />
      <SystemOpsCard ops={s.health?.ops} />
      <Table<SystemInstance>
        rowKey="id"
        size="small"
        pagination={false}
        title={() => t('system.instances')}
        dataSource={s.instances}
        columns={[
          { title: t('system.hostname'), dataIndex: 'hostname' },
          {
            title: t('ops.status'),
            dataIndex: 'alive',
            render: (a: boolean) => <HealthTag status={a ? 'ok' : 'down'} />,
          },
          { title: t('system.version'), dataIndex: 'version' },
          { title: t('system.roles'), dataIndex: 'roles', render: (r: string[] | undefined) => r?.join(', ') ?? '' },
          { title: t('system.startedAt'), dataIndex: 'startedAt', render: (v?: string) => dt(v) },
          { title: t('system.lastSeen'), dataIndex: 'lastSeen', render: (v?: string) => dt(v) },
        ]}
      />
      <Table<SystemQueueStat>
        rowKey="queue"
        size="small"
        pagination={false}
        title={() => t('system.queues')}
        dataSource={s.jobs}
        locale={{
          emptyText: (
            <EmptyState size="compact" title={t('system.queuesEmpty')} description={t('system.queuesEmptyHint')} />
          ),
        }}
        columns={[
          { title: t('system.queue'), dataIndex: 'queue' },
          { title: t('system.queued'), dataIndex: 'queued' },
          { title: t('system.running'), dataIndex: 'running' },
          { title: t('system.failed24h'), dataIndex: 'failed24h' },
        ]}
      />
    </Space>
  )
}

/** /admin/system：系统状态（platform.system.status）；30 秒刷新一次。 */
export function SystemStatusPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.system.status'],
    queryFn: () => client.call<SystemStatusOutput>('platform.system.status'),
    refetchInterval: 30_000,
  })
  return (
    <AdminPage title={t('system.title')}>
      <Card>
        {q.error ? (
          <Alert type="error" showIcon title={errorText(t, q.error)} />
        ) : q.data ? (
          <SystemStatusView s={q.data} />
        ) : (
          <Skeleton active />
        )}
      </Card>
    </AdminPage>
  )
}
