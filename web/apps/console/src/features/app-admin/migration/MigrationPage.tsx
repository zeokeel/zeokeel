import { ArrowLeftOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  DslReleaseOutput,
  DslVersionsOutput,
  Migration,
  MigrationListOutput,
  PublishOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useUserNames } from '@zeokeel/renderer'
import { ErrorState, LinkButton, PageHeader, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Button, Collapse, Modal, Skeleton, Table } from 'antd'
import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { idem, useAction } from '../../../shared/useAction.ts'
import { migrationPath, versionRows } from './history.ts'
import { MigrationView, RiskTag, RollbackPlan, VersionHistory } from './MigrationViews.tsx'
import { pollInterval } from './poll.ts'

export { migrationPath } from './history.ts'

const enc = encodeURIComponent

/** /studio/:app/versions/:id：发布详情与迁移进度，轮询 migration.get（第 12.5 节）。 */
export function MigrationPage() {
  const { app = '', id = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const key = ['migration.get', app, id]
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => client.call<Migration>(`${app}.migration.get`, { id }, { signal }),
    refetchInterval: (query) => pollInterval(query.state.data?.status),
  })
  const userName = useUserNames(q.data?.createdBy ? [q.data.createdBy] : [])
  const act = (verb: 'resume' | 'abort', done: string) =>
    void run(async () => {
      await client.call(`${app}.migration.${verb}`, { id }, idem())
      void message.success(done)
      await qc.invalidateQueries({ queryKey: key })
    })
  const v = q.data?.toVersionNo
  return (
    <div data-page="studio-version">
      <PageHeader
        title={v ? t('migration.versionTitle', { version: v }) : t('migration.detailTitle')}
        actions={
          <LinkButton to={`/studio/${enc(app)}/versions`} icon={<ArrowLeftOutlined aria-hidden="true" />}>
            {t('migration.back')}
          </LinkButton>
        }
      />
      <div className="zk-card">
        {q.error && <ErrorState error={q.error} onRetry={() => void q.refetch()} />}
        {!q.data && !q.error && <Skeleton active />}
        {q.data && (
          <MigrationView
            migration={q.data}
            busy={busy}
            userName={userName}
            onResume={() => act('resume', t('migration.resumed'))}
            onAbort={() => act('abort', t('migration.aborted'))}
          />
        )}
      </div>
    </div>
  )
}

/**
 * "恢复到此版本"（ADR-097、ADR-104）：先以 dsl.rollback 的 dryRun 只读预览计划 → 对话框展示计划（已有未发布的修改时提示
 * 会被覆盖）→ 用户选择 "恢复并发布"（写草稿后 dsl.publish，人工确认）或 "仅保存为待发布的修改"；取消不做任何修改。
 */
function useRollback(app: string) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { busy, run, message } = useAction()
  const [pending, setPending] = useState<number>()
  const [shown, setShown] = useState<{ version: number; result: DslReleaseOutput }>()
  const start = (version: number): void => {
    setPending(version)
    void run(async () => {
      try {
        const result = await client.call<DslReleaseOutput>(`${app}.dsl.rollback`, { toVersion: version, dryRun: true })
        setShown({ version, result })
      } finally {
        setPending(undefined)
      }
    })
  }
  /** 确认后把历史版本写为草稿（预览时已有不同的草稿则覆盖）。 */
  const commit = async (): Promise<DslReleaseOutput | undefined> => {
    if (!shown) return undefined
    const r = await client.call<DslReleaseOutput>(
      `${app}.dsl.rollback`,
      { toVersion: shown.version, replaceDraft: !!shown.result.replacesDraft },
      idem(),
    )
    await qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith('builder.') })
    return r
  }
  const publish = () =>
    void run(async () => {
      const saved = await commit()
      if (!saved?.plan) return
      const r = await client.call<PublishOutput>(`${app}.dsl.publish`, { contentHash: saved.plan.contentHash }, idem())
      setShown(undefined)
      void message.success(t('release.published'))
      await qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith('builder.') })
      void navigate(migrationPath(app, r.migrationId))
    })
  const saveOnly = () =>
    void run(async () => {
      await commit()
      setShown(undefined)
      void message.info(t('release.rollbackSaved'))
    })
  const cancel = () => setShown(undefined)
  const dialog = (
    <Modal
      open={!!shown}
      title={shown ? t('release.rollbackTitle', { version: shown.version }) : ''}
      onCancel={cancel}
      width={720}
      destroyOnHidden
      data-dialog="rollback"
      footer={[
        <Button key="cancel" onClick={cancel} data-action="rollback-cancel">
          {t('release.rollbackCancel')}
        </Button>,
        <Button key="later" loading={busy} onClick={saveOnly} data-action="rollback-later">
          {t('release.rollbackLater')}
        </Button>,
        <Button
          key="publish"
          type="primary"
          loading={busy}
          disabled={!shown?.result.plan?.executable}
          onClick={publish}
          data-action="rollback-publish"
        >
          {t('release.rollbackPublish')}
        </Button>,
      ]}
    >
      {shown && <RollbackPlan version={shown.version} result={shown.result} />}
    </Modal>
  )
  return { start, pending, dialog }
}

/** /studio/:app/versions：版本历史（dsl.versions + migration.list）；全部迁移记录在默认折叠的 "技术详情" 中。 */
export function MigrationListPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const rollback = useRollback(app)
  const migrations = useQuery({
    queryKey: ['migration.list', app],
    queryFn: ({ signal }) => client.call<MigrationListOutput>(`${app}.migration.list`, {}, { signal }),
  })
  const versions = useQuery({
    queryKey: ['dsl.versions', app],
    retry: false,
    queryFn: ({ signal }) => client.call<DslVersionsOutput>(`${app}.dsl.versions`, { limit: 50 }, { signal }),
  })
  const rows = versionRows(versions.data?.items, migrations.data?.items ?? [])
  const userName = useUserNames(rows.map((r) => r.publishedBy))
  const df = useDateTimeFormat()
  const error = migrations.error ?? versions.error
  return (
    <div data-page="studio-versions">
      <PageHeader title={t('migration.history')} description={t('migration.historyHint')} />
      {error ? (
        <ErrorState
          error={error}
          onRetry={() => {
            void migrations.refetch()
            void versions.refetch()
          }}
        />
      ) : (
        <div className="zk-card" style={{ padding: 0, overflow: 'hidden' }}>
          <VersionHistory
            app={app}
            rows={rows}
            loading={migrations.isPending || versions.isPending}
            userName={userName}
            onRollback={rollback.start}
            {...(rollback.pending ? { rollingBack: rollback.pending } : {})}
          />
        </div>
      )}
      {rollback.dialog}
      <Collapse
        size="small"
        ghost
        style={{ marginTop: tokens.space[4] }}
        data-migration-details
        items={[
          {
            key: 'all',
            label: `${t('migration.details')} · ${t('migration.allMigrations')}`,
            children: (
              <Table
                size="small"
                rowKey="id"
                dataSource={migrations.data?.items ?? []}
                pagination={false}
                columns={[
                  {
                    key: 'id',
                    title: t('migration.id'),
                    render: (_, m) => <Link to={migrationPath(app, m.id)}>{m.id}</Link>,
                  },
                  {
                    key: 'kind',
                    title: t('migration.kind'),
                    render: (_, m) => t(`migration.kindName.${m.kind}`, { defaultValue: m.kind }),
                  },
                  {
                    key: 'status',
                    title: t('migration.status'),
                    render: (_, m) => t(`migration.statusName.${m.status}`, { defaultValue: m.status }),
                  },
                  { key: 'risk', title: t('migration.risk'), render: (_, m) => <RiskTag risk={m.risk} /> },
                  {
                    key: 'createdAt',
                    title: t('migration.createdAt'),
                    render: (_, m) => df.dateTime(m.createdAt),
                  },
                ]}
              />
            ),
          },
        ]}
      />
    </div>
  )
}
