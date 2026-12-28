// /admin/browser 顶部：浏览器连接总开关 + 全员连接概况 + 浏览器操作审计入口（ADR-194）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Card, Popconfirm, Skeleton, Space, Statistic, Switch, Table, Typography } from 'antd'
import { Link } from 'react-router'
import {
  BROWSER_OVERVIEW_QUERY_KEY,
  type BrowserOverview,
  type BrowserOverviewItem,
  browserLabel,
  browserOverviewQuery,
} from '../../shared/browserDevices.ts'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { POLICY_QUERY_KEY } from './browserPolicy.ts'

export const BROWSER_AUDIT_LINK = '/admin/audit?capabilityId=platform.browser.evaluate'

export function BrowserOverviewView({
  data,
  busy,
  onToggle,
}: {
  data: BrowserOverview
  busy: boolean
  onToggle: (enabled: boolean) => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const toggle = data.enabled ? (
    <Popconfirm
      title={t('browserAdmin.disableTitle')}
      description={t('browserAdmin.disableDesc')}
      okText={t('browserAdmin.disableOk')}
      cancelText={t('common.cancel')}
      okButtonProps={{ danger: true }}
      onConfirm={() => onToggle(false)}
    >
      <Switch checked loading={busy} data-action="browser-enabled-switch" aria-label={t('browserAdmin.switch')} />
    </Popconfirm>
  ) : (
    <Switch
      checked={false}
      loading={busy}
      data-action="browser-enabled-switch"
      aria-label={t('browserAdmin.switch')}
      onChange={() => onToggle(true)}
    />
  )
  return (
    <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
      <Space size={tokens.space[3]} align="center" wrap>
        {toggle}
        <Typography.Text strong data-zk="browser-enabled-state" data-enabled={data.enabled ? 'true' : 'false'}>
          {data.enabled ? t('browserAdmin.enabledOn') : t('browserAdmin.enabledOff')}
        </Typography.Text>
        <Typography.Text type="secondary">
          {data.enabled ? t('browserAdmin.enabledOnHint') : t('browserAdmin.enabledOffHint')}
        </Typography.Text>
      </Space>
      {!data.available && (
        <Alert
          type="warning"
          showIcon
          data-zk="browser-unavailable"
          title={
            data.reason ? t('browserAdmin.unavailableReason', { reason: data.reason }) : t('browserAdmin.unavailable')
          }
        />
      )}
      <Space size={tokens.space[6]} wrap data-zk="browser-admin-summary">
        <Statistic title={t('browserAdmin.users')} value={data.summary.users} />
        <Statistic title={t('browserAdmin.devices')} value={data.summary.devices} />
        <Statistic title={t('browserAdmin.online')} value={data.summary.online} />
      </Space>
      <Table<BrowserOverviewItem>
        size="small"
        rowKey="deviceId"
        dataSource={data.items}
        pagination={data.items.length > 20 ? { pageSize: 20 } : false}
        locale={{ emptyText: t('browserAdmin.empty') }}
        columns={[
          { title: t('browserAdmin.colUser'), dataIndex: 'userName' },
          {
            title: t('browserAdmin.colDevice'),
            render: (_: unknown, r) => `${browserLabel(r.browser)} · ${r.name}`,
          },
          {
            title: t('browserAdmin.colStatus'),
            render: (_: unknown, r) =>
              r.online ? (
                <StatusTag tone="success">{t('meBrowserConnect.online')}</StatusTag>
              ) : (
                <Typography.Text type="secondary">
                  {r.lastSeenAt
                    ? t('meBrowserConnect.lastSeen', { time: dt(r.lastSeenAt) })
                    : t('meBrowserConnect.neverSeen')}
                </Typography.Text>
              ),
          },
          { title: t('browserAdmin.colVersion'), dataIndex: 'extVersion', render: (v?: string) => v || '—' },
        ]}
      />
      <Link to={BROWSER_AUDIT_LINK} data-action="browser-audit-link">
        {t('browserAdmin.auditLink')}
      </Link>
    </Space>
  )
}

export function BrowserAdminOverview() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({ ...browserOverviewQuery(client), refetchInterval: 15000 })
  const onToggle = (enabled: boolean) => {
    void run(async () => {
      await client.call('platform.browser.policy.set', { enabled }, idem())
      void message.success(enabled ? t('browserAdmin.turnedOn') : t('browserAdmin.turnedOff'))
      qc.setQueryData<BrowserOverview>(BROWSER_OVERVIEW_QUERY_KEY, (old) => (old ? { ...old, enabled } : old))
      await Promise.all([
        qc.invalidateQueries({ queryKey: BROWSER_OVERVIEW_QUERY_KEY }),
        qc.invalidateQueries({ queryKey: POLICY_QUERY_KEY }),
      ])
    })
  }
  return (
    <Card
      data-zk="browser-admin-overview"
      title={t('browserAdmin.title')}
      style={{ marginBottom: tokens.layout.cardGap }}
    >
      {q.isError && q.data === undefined ? (
        <ErrorState size="inline" error={q.error} onRetry={() => void q.refetch()} />
      ) : q.data === undefined ? (
        <Skeleton active paragraph={{ rows: 3 }} />
      ) : (
        <BrowserOverviewView data={q.data} busy={busy} onToggle={onToggle} />
      )}
    </Card>
  )
}
