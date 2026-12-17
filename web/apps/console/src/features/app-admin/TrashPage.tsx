import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { MigrationStarted, TrashItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, PageHeader, queryEmpty, StatusTag } from '@zeokeel/ui'
import { Button, Card, Popconfirm, Segmented, Space, Table } from 'antd'
import { useState } from 'react'
import { useNavigate, useParams } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { useCapabilities } from '../useNav.ts'
import { trashExpired } from './adminLogic.ts'
import { migrationPath } from './migration/MigrationPage.tsx'

type Status = 'trashed' | 'restored' | 'purged'

/** /apps/:app/admin/trash：回收站（<app>.trash.list / purge / restore（P1），第 6.12 节）。清理与恢复都通过迁移执行。 */
export function TrashPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const caps = useCapabilities(app)
  const { busy, run, message } = useAction()
  const [status, setStatus] = useState<Status>('trashed')
  const [selected, setSelected] = useState<string[]>([])
  const q = useQuery({
    queryKey: [app, 'trash.list', status],
    queryFn: () => client.call<{ items: TrashItem[] }>(`${app}.trash.list`, { status }),
  })
  const started = async (r: MigrationStarted) => {
    await qc.invalidateQueries({ queryKey: [app, 'trash.list'] })
    setSelected([])
    if (r.status === 'nothing') void message.info(t('trash.nothing'))
    else {
      void message.success(t('trash.started'))
      navigate(migrationPath(app, r.migrationId))
    }
  }
  const purge = (ids?: string[]) =>
    void run(async () => {
      await started(await client.call<MigrationStarted>(`${app}.trash.purge`, ids ? { ids } : {}, idem()))
    })
  const canRestore = caps?.has(`${app}.trash.restore`) ?? false
  return (
    <div data-page="studio-trash">
      <PageHeader title={t('trash.title')} />
      <Card
        title={t('trash.title')}
        extra={
          <Segmented<Status>
            value={status}
            onChange={setStatus}
            options={(['trashed', 'restored', 'purged'] as const).map((s) => ({
              value: s,
              label: t(`trash.statusName.${s}`),
            }))}
          />
        }
      >
        {status === 'trashed' && (
          <Space style={{ marginBottom: 12 }}>
            <Popconfirm
              title={t('trash.purgeConfirm')}
              onConfirm={() => purge(selected)}
              disabled={selected.length === 0}
            >
              <Button danger disabled={busy || selected.length === 0}>
                {t('trash.purgeSelected')}
              </Button>
            </Popconfirm>
            <Popconfirm title={t('trash.purgeConfirm')} onConfirm={() => purge()}>
              <Button danger disabled={busy}>
                {t('trash.purgeExpired')}
              </Button>
            </Popconfirm>
          </Space>
        )}
        <Table<TrashItem>
          rowKey="id"
          size="small"
          loading={q.isPending}
          dataSource={q.data?.items ?? []}
          pagination={false}
          locale={{
            emptyText: queryEmpty(
              q,
              <EmptyState
                size="compact"
                title={t(`appAdminEmpty.${status}`)}
                {...(status === 'trashed' ? { description: t('appAdminEmpty.trashedHint') } : {})}
              />,
            ),
          }}
          {...(status === 'trashed'
            ? { rowSelection: { selectedRowKeys: selected, onChange: (k) => setSelected(k.map(String)) } }
            : {})}
          columns={[
            {
              title: t('trash.kind'),
              dataIndex: 'kind',
              render: (k: string) => t(`trash.kinds.${k}`, { defaultValue: k }),
            },
            { title: t('trash.originalName'), dataIndex: 'originalName' },
            { title: t('trash.trashName'), dataIndex: 'trashName', ellipsis: true },
            { title: t('trash.deletedAt'), dataIndex: 'deletedAt' },
            {
              title: t('trash.purgeAfter'),
              dataIndex: 'purgeAfter',
              render: (p: string, i) => (
                <Space>
                  {p}
                  {i.status === 'trashed' && trashExpired(p) && (
                    <StatusTag tone="warning">{t('trash.expired')}</StatusTag>
                  )}
                </Space>
              ),
            },
            ...(status === 'trashed' && canRestore
              ? [
                  {
                    title: t('ops.actions'),
                    key: 'ops',
                    render: (_: unknown, i: TrashItem) => (
                      <Popconfirm
                        title={t('trash.restoreConfirm')}
                        onConfirm={() =>
                          void run(async () => {
                            await started(
                              await client.call<MigrationStarted>(`${app}.trash.restore`, { id: i.id }, idem()),
                            )
                          })
                        }
                      >
                        <Button size="small" disabled={busy}>
                          {t('trash.restore')}
                        </Button>
                      </Popconfirm>
                    ),
                  },
                ]
              : []),
          ]}
        />
      </Card>
    </div>
  )
}
