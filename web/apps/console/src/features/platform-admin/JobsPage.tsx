import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import type { JobItem, JobListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { queryEmpty, RowActions, StatusTag, type StatusTone, tokens } from '@zeokeel/ui'
import { Button, Card, Descriptions, Drawer, Progress, Space, Switch, Table, Tooltip } from 'antd'
import { type ReactNode, useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { canCancelJob, canRetryJob, jobOptionalColumns, jobPercent } from './adminLogic.ts'
import { ExportDownload } from './ExportDownload.tsx'

const KEY = 'platform.job.list'

/** 成功的应用导出任务：结果可以下载（ADR-122）。 */
const isExportDone = (j: JobItem) => j.kind === 'app.export' && j.status === 'succeeded'
const TONE: Record<string, StatusTone> = {
  running: 'processing',
  succeeded: 'success',
  failed: 'error',
  cancelled: 'neutral',
}

export function JobStatusTag({ status }: { status: string }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={TONE[status] ?? 'neutral'}>{t(`jobs.statusName.${status}`, { defaultValue: status })}</StatusTag>
  )
}

/** 任务类型的业务名称（jobs.kindName.<类型>）；没有登记的类型显示 "后台任务"，不显示内部类型名（与后端通知一致）。 */
export function JobKind({
  kind,
  raw = false,
}: {
  kind: string /** 详情中附上未登记的类型原值，便于排查。 */
  raw?: boolean
}) {
  const { t } = useTranslation()
  const label = t(`jobs.kindName.${kind}`, { defaultValue: '' })
  if (typeof label === 'string' && label) return <>{label}</>
  return <>{raw ? `${t('jobs.kindUnknown')}（${kind}）` : t('jobs.kindUnknown')}</>
}

/** 任务详情：结果与错误按纯文本显示；导出应用的结果给出下载按钮（download，ADR-122）。 */
export function JobDetail({ job, download }: { job: JobItem; download?: ReactNode }) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  return (
    <Descriptions
      column={1}
      bordered
      size="small"
      items={[
        { key: 'id', label: 'ID', children: job.id },
        { key: 'kind', label: t('jobs.kind'), children: <JobKind kind={job.kind} raw /> },
        { key: 'app', label: t('jobs.app'), children: job.app ?? '—' },
        { key: 'status', label: t('ops.status'), children: <JobStatusTag status={job.status} /> },
        {
          key: 'attempts',
          label: t('jobs.attempts'),
          children: job.maxAttempts ? `${job.attempts ?? 0} / ${job.maxAttempts}` : (job.attempts ?? 0),
        },
        { key: 'created', label: t('ops.createdAt'), children: dt(job.createdAt) },
        { key: 'queue', label: t('jobs.queue'), children: job.queue },
        ...(job.finishedAt ? [{ key: 'finished', label: t('jobs.finishedAt'), children: dt(job.finishedAt) }] : []),
        ...(job.lastError ? [{ key: 'error', label: t('jobs.error'), children: job.lastError }] : []),
        ...(job.progress !== undefined && job.progress !== null
          ? [
              {
                key: 'progress',
                label: t('jobs.progress'),
                children: (
                  <pre style={{ margin: 0, whiteSpace: 'pre-wrap' }}>{JSON.stringify(job.progress, null, 2)}</pre>
                ),
              },
            ]
          : []),
        ...(download ? [{ key: 'download', label: t('appBundle.download'), children: download }] : []),
        ...(job.result !== undefined && job.result !== null && !download
          ? [
              {
                key: 'result',
                label: t('jobs.result'),
                children: (
                  <pre style={{ margin: 0, whiteSpace: 'pre-wrap' }}>{JSON.stringify(job.result, null, 2)}</pre>
                ),
              },
            ]
          : []),
      ]}
    />
  )
}

/**
 * /admin/jobs 与 /me/jobs：平台任务（platform.job.list / get / retry / cancel）。
 * 后端按权限返回：platform_admin 全部，其他用户只有本人创建的任务（第 8.11 节）；/me/jobs 按 createdBy = 本人过滤。
 */
export function JobsPage({ mine = false }: { mine?: boolean }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const me = useMe()
  const myId = mine ? me.data?.id : undefined
  const dt = useDateTime({ seconds: true })
  const [detail, setDetail] = useState<JobItem | null>(null)
  // 系统定时维护任务（system.task 每分钟一条）默认隐藏；/me/jobs 只有本人提交的任务，不需要该开关
  const [showMaintenance, setShowMaintenance] = useState(false)
  const excludeMaintenance = !mine && !showMaintenance
  const q = useInfiniteQuery({
    queryKey: [KEY, mine, myId, excludeMaintenance],
    enabled: !mine || myId !== undefined,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<JobListOutput>(
        'platform.job.list',
        {
          limit: 50,
          ...(myId ? { createdBy: myId } : {}),
          ...(excludeMaintenance ? { excludeMaintenance: true } : {}),
          ...(pageParam ? { cursor: pageParam } : {}),
        },
        { signal },
      ),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const refresh = () => qc.invalidateQueries({ queryKey: [KEY] })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  // 没有任何进度 / 可执行操作时不显示这两列（ADR-140）
  const optional = jobOptionalColumns(items)
  const act = (verb: 'retry' | 'cancel', id: string) =>
    void run(async () => {
      await client.call(`platform.job.${verb}`, { id }, idem())
      await refresh()
    })
  return (
    <AdminPage
      title={t(mine ? 'jobs.mine' : 'jobs.title')}
      actions={
        <Space>
          {!mine && (
            <Tooltip title={t('jobs.showMaintenanceHint')}>
              <Space size="small">
                <Switch
                  size="small"
                  id="jobs-show-maintenance"
                  checked={showMaintenance}
                  onChange={setShowMaintenance}
                />
                <label htmlFor="jobs-show-maintenance">{t('jobs.showMaintenance')}</label>
              </Space>
            </Tooltip>
          )}
          <Button onClick={() => void refresh()}>{t('ops.refresh')}</Button>
        </Space>
      }
    >
      <Card>
        <Table<JobItem>
          rowKey="id"
          size="small"
          loading={q.isPending}
          locale={{ emptyText: queryEmpty(q, undefined) }}
          dataSource={items}
          pagination={false}
          columns={[
            {
              title: t('jobs.kind'),
              dataIndex: 'kind',
              render: (k: string, j) => (
                <Button type="link" size="small" onClick={() => setDetail(j)}>
                  <JobKind kind={k} />
                </Button>
              ),
            },
            { title: t('jobs.app'), dataIndex: 'app' },
            { title: t('ops.status'), dataIndex: 'status', render: (s: string) => <JobStatusTag status={s} /> },
            ...(optional.progress
              ? [
                  {
                    title: t('jobs.progress'),
                    dataIndex: 'progress',
                    width: 160,
                    render: (p: unknown) => {
                      const percent = jobPercent(p)
                      return percent === undefined ? null : <Progress percent={percent} size="small" />
                    },
                  },
                ]
              : []),
            { title: t('ops.createdAt'), dataIndex: 'createdAt', render: (v: string) => dt(v) },
            ...(optional.actions
              ? [
                  {
                    title: t('ops.actions'),
                    key: 'ops',
                    render: (_: unknown, j: JobItem) => (
                      <RowActions
                        actions={[
                          {
                            key: 'download',
                            label: t('appBundle.download'),
                            action: 'open-export',
                            hidden: !isExportDone(j),
                            onClick: () => setDetail(j),
                          },
                          {
                            key: 'retry',
                            label: t('jobs.retry'),
                            action: 'job-retry',
                            hidden: !canRetryJob(j.status),
                            disabled: busy,
                            onClick: () => act('retry', j.id),
                          },
                          {
                            key: 'cancel',
                            label: t('jobs.cancel'),
                            action: 'job-cancel',
                            hidden: !canCancelJob(j.status),
                            danger: true,
                            disabled: busy,
                            confirm: { title: t('jobs.cancelConfirm') },
                            onClick: () => act('cancel', j.id),
                          },
                        ]}
                      />
                    ),
                  },
                ]
              : []),
          ]}
        />
        {q.hasNextPage && (
          <Button
            style={{ marginTop: tokens.space[3] }}
            loading={q.isFetchingNextPage}
            onClick={() => void q.fetchNextPage()}
          >
            {t('common.loadMore')}
          </Button>
        )}
        <Drawer open={detail !== null} title={t('jobs.detail')} size="large" onClose={() => setDetail(null)}>
          {detail && (
            <JobDetail job={detail} {...(isExportDone(detail) ? { download: <ExportDownload job={detail} /> } : {})} />
          )}
        </Drawer>
      </Card>
    </AdminPage>
  )
}

export function MyJobsPage() {
  return <JobsPage mine />
}
