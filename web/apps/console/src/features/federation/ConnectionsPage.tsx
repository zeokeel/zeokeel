import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { FederationConnection, FederationConnectionsOutput, FederationConnectOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, PageHeader, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Input, Modal, Space, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { useLocation, useSearchParams } from 'react-router'
import { ForTechnicians, PageGuide } from '../../shared/PageGuide.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { CONNECT_ID_KEY, connectionState, RETURN_KEY } from './logic.ts'

export function ConnectionsTable({
  servers,
  busy,
  highlight,
  onConnect,
  onSetKey,
  onDisconnect,
}: {
  servers: FederationConnection[]
  busy?: boolean
  /** 从助理 "去授权" 链接进入时要授权的服务（?connect=<id>），该行高亮。 */
  highlight?: string | undefined
  onConnect: (s: FederationConnection) => void
  /** authType = apikey：设置本人的 API key（platform.federation.set_api_key）。 */
  onSetKey: (s: FederationConnection) => void
  onDisconnect: (s: FederationConnection) => void
}) {
  const { t } = useTranslation()
  return (
    <Table<FederationConnection>
      rowKey="id"
      pagination={false}
      dataSource={servers}
      onRow={(s) => ({ 'data-highlight': s.id === highlight ? 'true' : undefined }) as object}
      rowClassName={(s) => (s.id === highlight ? 'ant-table-row-selected' : '')}
      locale={{ emptyText: <EmptyState size="compact" title={t('connections.empty')} /> }}
      columns={[
        { title: t('connections.service'), dataIndex: 'title' },
        {
          title: t('ops.status'),
          key: 'status',
          render: (_: unknown, s) => {
            const st = connectionState(s)
            if (st === 'none') return <Tag>{t('connections.noAuth')}</Tag>
            if (st === 'shared') return <Tag>{t('connections.sharedKey')}</Tag>
            if (st === 'expired')
              return (
                <StatusTag tone="warning" title={t('connections.expiredHint')}>
                  {t('connections.expired')}
                </StatusTag>
              )
            if (st === 'connected') return <StatusTag tone="success">{t('connections.connected')}</StatusTag>
            return <StatusTag tone="neutral">{t('connections.notConnected')}</StatusTag>
          },
        },
        { title: t('connections.connectedAt'), dataIndex: 'connectedAt', render: (x?: string | null) => x ?? '—' },
        {
          title: t('ops.actions'),
          key: 'ops',
          render: (_: unknown, s) => {
            const st = connectionState(s)
            if (st === 'none' || st === 'shared') return null
            const disconnect = {
              key: 'disconnect',
              label: t('connections.disconnect'),
              action: 'connection-disconnect',
              danger: true,
              disabled: !!busy,
              confirm: { title: t('connections.disconnectConfirm') },
              onClick: () => onDisconnect(s),
            }
            if (st === 'connected') return <RowActions actions={[disconnect]} />
            const primary =
              s.authType === 'apikey' ? (
                <Button size="small" type="primary" disabled={busy} onClick={() => onSetKey(s)}>
                  {t('connections.setKey')}
                </Button>
              ) : (
                <Button
                  size="small"
                  type="primary"
                  disabled={busy}
                  onClick={() => onConnect(s)}
                  data-action="connection-connect"
                >
                  {st === 'expired' ? t('connections.reconnect') : t('connections.connect')}
                </Button>
              )
            return st === 'expired' ? (
              <Space size={tokens.space[1]}>
                {primary}
                <RowActions inline={0} actions={[disconnect]} />
              </Space>
            ) : (
              primary
            )
          },
        },
      ]}
    />
  )
}

/** 技术细节：工具前缀与授权方式。 */
function TechDetails({ servers }: { servers: FederationConnection[] }) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Typography.Text type="secondary">{t('connections.techHint')}</Typography.Text>
      <Table<FederationConnection>
        rowKey="id"
        size="small"
        pagination={false}
        dataSource={servers}
        columns={[
          { title: t('connections.service'), dataIndex: 'title' },
          { title: t('connections.prefix'), dataIndex: 'prefix', render: (p: string) => <code>{p}</code> },
          {
            title: t('connections.authType'),
            dataIndex: 'authType',
            render: (a: string) => t(`connections.authTypes.${a}`, { defaultValue: a }),
          },
        ]}
      />
    </Space>
  )
}

/**
 * /me/connections：外部服务授权（platform.federation.connections / connect / disconnect，第 10.14.4 节、12.11.5 节）。
 * ?connect=<id>：从助理的 "去授权" 链接进入，顶部提示该服务并给出授权按钮；?connected=<id>：授权完成回到本页。
 */
export function ConnectionsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const location = useLocation()
  const [params] = useSearchParams()
  const { busy, run, message } = useAction()
  const [keyFor, setKeyFor] = useState<FederationConnection | null>(null)
  const [apiKey, setApiKey] = useState('')
  const key = ['platform.federation.connections']
  const q = useQuery({
    queryKey: key,
    queryFn: () => client.call<FederationConnectionsOutput>('platform.federation.connections'),
  })
  const servers = q.data?.servers ?? []
  const wantId = params.get('connect') ?? undefined
  const doneId = params.get('connected') ?? undefined
  const want = wantId ? servers.find((s) => s.id === wantId) : undefined
  const done = doneId ? servers.find((s) => s.id === doneId) : undefined
  const connect = (s: FederationConnection) =>
    void run(async () => {
      const r = await client.call<FederationConnectOutput>('platform.federation.connect', { id: s.id }, idem())
      // 授权完成后回到本页（去掉 connect / connected 参数），并记住服务以便失败时 "重新授权"
      sessionStorage.setItem(RETURN_KEY, location.pathname)
      sessionStorage.setItem(CONNECT_ID_KEY, s.id)
      window.location.assign(r.authorizeUrl)
    })
  const setKey = (s: FederationConnection) => {
    setApiKey('')
    setKeyFor(s)
  }
  const wantState = want ? connectionState(want) : undefined
  return (
    <div data-zk="me-connections" style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      <PageHeader title={t('connections.title')} />
      <PageGuide
        text={{
          whatLabel: t('connections.guide.whatLabel'),
          what: t('connections.guide.what'),
          todoLabel: t('connections.guide.todoLabel'),
          todo: t('connections.guide.todo'),
        }}
      />
      {done && (
        <Alert
          data-zk="connection-done"
          type="success"
          showIcon
          title={t('connections.doneTitle', { title: done.title })}
          description={t('connections.doneDesc')}
        />
      )}
      {wantId && q.data && !done && (
        <Alert
          data-zk="connection-needed"
          type={want ? 'warning' : 'error'}
          showIcon
          title={want ? t('connections.needTitle', { title: want.title }) : t('connections.needUnknown')}
          description={want ? t('connections.needDesc') : undefined}
          action={
            want && (wantState === 'disconnected' || wantState === 'expired') ? (
              want.authType === 'apikey' ? (
                <Button type="primary" onClick={() => setKey(want)}>
                  {t('connections.setKey')}
                </Button>
              ) : (
                <Button
                  type="primary"
                  disabled={busy}
                  onClick={() => connect(want)}
                  data-action="connection-connect-top"
                >
                  {wantState === 'expired' ? t('connections.reconnect') : t('connections.connect')}
                </Button>
              )
            ) : undefined
          }
        />
      )}
      <Card>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {q.error && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <ConnectionsTable
            servers={servers}
            busy={busy}
            highlight={wantId}
            onConnect={connect}
            onSetKey={setKey}
            onDisconnect={(s) =>
              void run(async () => {
                await client.call('platform.federation.disconnect', { id: s.id }, idem())
                await qc.invalidateQueries({ queryKey: key })
              })
            }
          />
        )}
      </Card>
      {servers.length > 0 && (
        <ForTechnicians label={t('connections.forTech')}>
          <TechDetails servers={servers} />
        </ForTechnicians>
      )}
      <Modal
        okText={t('common.save')}
        open={keyFor !== null}
        title={keyFor ? `${t('connections.setKey')} · ${keyFor.title}` : ''}
        onCancel={() => setKeyFor(null)}
        okButtonProps={{ disabled: !apiKey.trim() }}
        confirmLoading={busy}
        onOk={() =>
          void run(async () => {
            if (!keyFor) return
            await client.call('platform.federation.set_api_key', { id: keyFor.id, apiKey: apiKey.trim() }, idem())
            setKeyFor(null)
            setApiKey('')
            void message.success(t('ops.saved'))
            await qc.invalidateQueries({ queryKey: key })
          })
        }
      >
        <Input.Password
          aria-label={t('federation.apiKey')}
          autoComplete="new-password"
          value={apiKey}
          onChange={(e) => setApiKey(e.target.value)}
        />
      </Modal>
    </div>
  )
}
