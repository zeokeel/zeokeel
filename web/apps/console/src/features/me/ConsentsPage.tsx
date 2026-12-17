import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { ConsentItem, ConsentListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, PageHeader, RowActions } from '@zeokeel/ui'
import { Card, Table, Tag } from 'antd'
import { idem, useAction } from '../../shared/useAction.ts'

/** 授权列表视图：客户端名称等按纯文本显示（第 12.4.1 节：不渲染客户端提供的富文本）。 */
export function ConsentTable({
  items,
  loading,
  busy,
  onRevoke,
}: {
  items: ConsentItem[]
  loading?: boolean
  busy?: boolean
  onRevoke: (c: ConsentItem) => void
}) {
  const { t } = useTranslation()
  return (
    <Table<ConsentItem>
      rowKey={(c) => `${c.clientId} ${c.resource}`}
      loading={loading}
      dataSource={items}
      pagination={false}
      locale={{ emptyText: t('consents.empty') }}
      columns={[
        { title: t('consents.client'), dataIndex: 'clientName' },
        { title: t('consents.app'), dataIndex: 'app', render: (a: string | null | undefined) => a ?? '—' },
        { title: t('consents.resource'), dataIndex: 'resource', ellipsis: true },
        {
          title: t('consents.scopes'),
          dataIndex: 'scopes',
          render: (s: string[]) => s.map((x) => <Tag key={x}>{x}</Tag>),
        },
        { title: t('consents.grantedAt'), dataIndex: 'grantedAt' },
        {
          title: t('ops.actions'),
          key: 'ops',
          render: (_: unknown, c) => (
            <RowActions
              actions={[
                {
                  key: 'revoke',
                  label: t('consents.revoke'),
                  action: 'consent-revoke',
                  danger: true,
                  disabled: !!busy,
                  confirm: { title: t('consents.revokeConfirm') },
                  onClick: () => onRevoke(c),
                },
              ]}
            />
          ),
        },
      ]}
    />
  )
}

const KEY = ['platform.consent.list']

/** /me/consents：我的授权（platform.consent.list / revoke，本人，第 10.13 节）。 */
export function ConsentsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({ queryKey: KEY, queryFn: () => client.call<ConsentListOutput>('platform.consent.list') })
  return (
    <>
      <PageHeader title={t('me.consents')} />
      <Card>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {q.error && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <ConsentTable
            items={q.data?.items ?? []}
            loading={q.isPending}
            busy={busy}
            onRevoke={(c) =>
              void run(async () => {
                await client.call('platform.consent.revoke', { clientId: c.clientId, resource: c.resource }, idem())
                void message.success(t('consents.revoked'))
                await qc.invalidateQueries({ queryKey: KEY })
              })
            }
          />
        )}
      </Card>
    </>
  )
}
