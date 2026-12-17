import { useQuery } from '@tanstack/react-query'
import type { DriftCheckOutput, MigrationStarted } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, StatusTag } from '@zeokeel/ui'
import { Alert, Button, Card, Popconfirm, Space, Table, Typography } from 'antd'
import { useNavigate, useParams } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { driftActions } from './adminLogic.ts'
import { migrationPath } from './migration/MigrationPage.tsx'

/** 漂移检测结果视图。 */
export function DriftView({ d }: { d: DriftCheckOutput }) {
  const { t } = useTranslation()
  if (d.differences.length === 0) return <Alert type="success" showIcon title={t('drift.none')} />
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Typography.Text type="secondary">
        {t('drift.snapshot')}: {d.snapshotNo}
      </Typography.Text>
      <Table
        rowKey={(x) => `${x.kind}/${x.object}/${x.name}`}
        size="small"
        pagination={false}
        dataSource={d.differences}
        columns={[
          {
            title: t('drift.kind'),
            dataIndex: 'kind',
            render: (k: string) => t(`drift.kinds.${k}`, { defaultValue: k }),
          },
          { title: t('drift.object'), dataIndex: 'object' },
          { title: t('drift.name'), dataIndex: 'name' },
          { title: t('drift.detail'), dataIndex: 'detail' },
          {
            title: t('drift.blocking'),
            dataIndex: 'blocking',
            render: (b: boolean) => (
              <StatusTag tone={b ? 'error' : 'neutral'}>{b ? t('common.yes') : t('common.no')}</StatusTag>
            ),
          },
        ]}
      />
    </Space>
  )
}

/** /apps/:app/admin/drift：结构漂移（<app>.migration.drift_check / drift_accept / drift_repair）。 */
export function DriftPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: [app, 'migration.drift_check'],
    queryFn: () => client.call<DriftCheckOutput>(`${app}.migration.drift_check`),
  })
  const acts = q.data ? driftActions(q.data) : { accept: false, repair: false }
  return (
    <Card
      title={t('drift.title')}
      extra={
        <Space>
          <Button loading={q.isFetching} onClick={() => void q.refetch()}>
            {t('drift.check')}
          </Button>
          <Popconfirm
            title={t('drift.acceptConfirm')}
            disabled={!acts.accept}
            onConfirm={() =>
              void run(async () => {
                await client.call(`${app}.migration.drift_accept`, {}, idem())
                void message.success(t('drift.accepted'))
                await q.refetch()
              })
            }
          >
            <Button disabled={!acts.accept || busy}>{t('drift.accept')}</Button>
          </Popconfirm>
          <Popconfirm
            title={t('drift.repairConfirm')}
            disabled={!acts.repair}
            onConfirm={() =>
              void run(async () => {
                const r = await client.call<MigrationStarted>(`${app}.migration.drift_repair`, {}, idem())
                if (r.status === 'nothing') await q.refetch()
                else navigate(migrationPath(app, r.migrationId))
              })
            }
          >
            <Button danger disabled={!acts.repair || busy}>
              {t('drift.repair')}
            </Button>
          </Popconfirm>
        </Space>
      }
    >
      {q.error ? (
        <Alert type="error" showIcon title={errorText(t, q.error)} />
      ) : q.data ? (
        <DriftView d={q.data} />
      ) : null}
    </Card>
  )
}
