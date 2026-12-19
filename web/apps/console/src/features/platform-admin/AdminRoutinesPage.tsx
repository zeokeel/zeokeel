// /admin/routines「员工定时任务」（第 21.13.4 节，ADR-255）：全员定时任务概况（汇总卡片 + 按状态 / 员工筛选的列表），
// 管理员可暂停某个定时任务（填写原因并通知员工）或恢复；定时任务用量去 "模型与计费" 按用途 "定时任务" 筛选。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  adminListRoutines,
  adminPauseRoutine,
  type Routine,
  type RoutineAdminList,
  type RoutineAdminStatus,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, formatCount, LinkButton, px, RowActions, tokens } from '@zeokeel/ui'
import { App, Button, Card, Input, Modal, Select, Skeleton, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { RoutineRunTag, RoutineStateTag } from '../assistant/RoutinesPage.tsx'
import { AdminPage } from './AdminPage.tsx'

export interface AdminRoutineFilter {
  status?: RoutineAdminStatus
  user?: { id: string; displayName: string }
}

export const adminRoutinesKey = (f: AdminRoutineFilter) =>
  ['platform.agent.routine.admin_list', f.status ?? '', f.user?.id ?? ''] as const

const STATUSES: RoutineAdminStatus[] = ['active', 'paused', 'admin_paused']

/** 一次最多取 100 条（与 admin_list 输入 Schema 的上限一致）；更多时提示按状态或员工筛选。 */
export const ADMIN_ROUTINE_PAGE = 100

/** 页面主体（不含权限判断，便于测试）。 */
export function AdminRoutinesView() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const dt = useDateTime()
  const { message } = App.useApp()
  const { busy, run } = useAction()
  const [filter, setFilter] = useState<AdminRoutineFilter>({})
  const [pausing, setPausing] = useState<Routine | undefined>()
  const [reason, setReason] = useState('')
  const q = useQuery({
    queryKey: adminRoutinesKey(filter),
    queryFn: ({ signal }) =>
      adminListRoutines(
        client,
        { status: filter.status, userId: filter.user?.id, limit: ADMIN_ROUTINE_PAGE },
        { signal },
      ),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: ['platform.agent.routine.admin_list'] })
  const setPaused = async (r: Routine, paused: boolean, why?: string) => {
    const ok = await run(async () => {
      await adminPauseRoutine(client, r.id, paused, why, idem())
    })
    if (ok) {
      void message.success(t(paused ? 'adminRoutines.paused' : 'adminRoutines.resumed'))
      setPausing(undefined)
      setReason('')
      void refresh()
    }
  }
  const s = q.data?.summary
  const cards: Array<[string, number | undefined]> = [
    ['total', s?.total],
    ['active', s?.active],
    ['paused', s?.paused],
    ['adminPaused', s?.adminPaused],
    ['runs7d', s?.runs7d],
    ['failed7d', s?.failed7d],
  ]

  return (
    <AdminPage
      title={t('adminRoutines.title')}
      description={t('adminRoutines.subtitle')}
      actions={
        <LinkButton to="/admin/models/billing?tab=usage&purpose=routine" data-action="admin-routine-usage">
          {t('adminRoutines.usageLink')}
        </LinkButton>
      }
    >
      <div
        data-zk="admin-routine-summary"
        style={{
          display: 'grid',
          gridTemplateColumns: `repeat(auto-fit, minmax(${px(150)}, 1fr))`,
          gap: tokens.space[3],
          marginBottom: tokens.space[4],
        }}
      >
        {cards.map(([k, v]) => (
          <Card key={k} size="small">
            <div style={{ color: cssVar('color.textSecondary') }}>{t(`adminRoutines.summary.${k}`)}</div>
            <div style={{ fontSize: tokens.font.size.xl, fontWeight: tokens.font.weight.semibold }}>
              {v === undefined ? '—' : formatCount(v)}
            </div>
          </Card>
        ))}
      </div>
      <Card>
        <div style={{ display: 'flex', gap: tokens.space[2], marginBottom: tokens.space[3], flexWrap: 'wrap' }}>
          <Select
            style={{ width: tokens.control.width.md }}
            value={filter.status ?? ''}
            onChange={(v) => setFilter((f) => ({ ...f, status: v === '' ? undefined : (v as RoutineAdminStatus) }))}
            options={[
              { value: '', label: t('adminRoutines.filter.all') },
              ...STATUSES.map((v) => ({ value: v, label: t(`adminRoutines.filter.${v}`) })),
            ]}
            aria-label={t('adminRoutines.col.state')}
            data-field="admin-routine-status"
          />
          {filter.user && (
            <Tag
              closable
              onClose={() => setFilter((f) => ({ ...f, user: undefined }))}
              data-zk="admin-routine-user-filter"
            >
              {t('adminRoutines.col.user')}：{filter.user.displayName}
            </Tag>
          )}
        </div>
        {q.data?.nextCursor && (
          <Typography.Paragraph type="secondary" data-zk="admin-routine-truncated">
            {t('adminRoutines.truncated', { count: ADMIN_ROUTINE_PAGE })}
          </Typography.Paragraph>
        )}
        {q.isError && !q.data ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending ? (
          <Skeleton active paragraph={{ rows: 5 }} />
        ) : (
          <Table<Routine>
            rowKey="id"
            dataSource={(q.data as RoutineAdminList).items}
            pagination={{ pageSize: 50, hideOnSinglePage: true }}
            scroll={{ x: 960 }}
            locale={{ emptyText: t('adminRoutines.empty') }}
            data-zk="admin-routine-table"
            columns={[
              {
                title: t('adminRoutines.col.user'),
                key: 'user',
                width: 140,
                render: (_: unknown, r: Routine) =>
                  r.user ? (
                    <Button
                      type="link"
                      size="small"
                      style={{ padding: 0 }}
                      onClick={() => setFilter((f) => ({ ...f, user: r.user }))}
                    >
                      {r.user.displayName}
                    </Button>
                  ) : (
                    '—'
                  ),
              },
              {
                title: t('adminRoutines.col.name'),
                key: 'name',
                render: (_: unknown, r: Routine) => (
                  <div
                    data-zk="admin-routine-row"
                    data-routine={r.name}
                    style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}
                  >
                    <span style={{ fontWeight: tokens.font.weight.medium }}>{r.name}</span>
                    <Typography.Text type="secondary" ellipsis={{ tooltip: r.instruction }} style={{ maxWidth: 320 }}>
                      {r.instruction}
                    </Typography.Text>
                    {r.adminPaused && r.adminPauseReason && (
                      <Typography.Text type="danger" style={{ fontSize: tokens.font.size.xs }}>
                        {r.adminPauseReason}
                      </Typography.Text>
                    )}
                  </div>
                ),
              },
              { title: t('adminRoutines.col.schedule'), dataIndex: 'description', width: 220 },
              {
                title: t('adminRoutines.col.state'),
                key: 'state',
                width: 130,
                render: (_: unknown, r: Routine) => <RoutineStateTag routine={r} />,
              },
              {
                title: t('adminRoutines.col.next'),
                key: 'next',
                width: 160,
                render: (_: unknown, r: Routine) =>
                  r.enabled && !r.adminPaused && r.nextRunAt
                    ? dt(r.nextRunAt)
                    : r.enabled && !r.adminPaused && (r.trigger?.kind === 'record' || r.trigger?.kind === 'todo')
                      ? t('assistantRoutines.trigger.onEvent')
                      : '—',
              },
              {
                title: t('adminRoutines.col.last'),
                key: 'last',
                width: 180,
                render: (_: unknown, r: Routine) =>
                  r.lastRun ? (
                    <div
                      style={{
                        display: 'flex',
                        flexDirection: 'column',
                        alignItems: 'flex-start',
                        gap: tokens.space[1],
                      }}
                    >
                      <RoutineRunTag run={r.lastRun} />
                      <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                        {dt(r.lastRun.at)}
                      </span>
                    </div>
                  ) : (
                    '—'
                  ),
              },
              {
                key: 'actions',
                width: 90,
                render: (_: unknown, r: Routine) => (
                  <RowActions
                    actions={[
                      {
                        key: 'pause',
                        label: t('adminRoutines.pause'),
                        hidden: r.adminPaused,
                        disabled: busy,
                        onClick: () => setPausing(r),
                        action: 'admin-routine-pause',
                      },
                      {
                        key: 'resume',
                        label: t('adminRoutines.resume'),
                        hidden: !r.adminPaused,
                        disabled: busy,
                        onClick: () => void setPaused(r, false),
                        action: 'admin-routine-resume',
                      },
                    ]}
                  />
                ),
              },
            ]}
          />
        )}
      </Card>
      <Modal
        open={!!pausing}
        title={pausing ? t('adminRoutines.pauseTitle', { name: pausing.name }) : ''}
        okText={t('adminRoutines.pause')}
        okButtonProps={{ danger: true, loading: busy, 'data-action': 'admin-routine-pause-confirm' } as never}
        onOk={() => pausing && void setPaused(pausing, true, reason.trim() || undefined)}
        onCancel={() => {
          setPausing(undefined)
          setReason('')
        }}
        destroyOnHidden
      >
        <Typography.Paragraph>{t('adminRoutines.pauseBody')}</Typography.Paragraph>
        <div style={{ marginBottom: tokens.space[1] }}>{t('adminRoutines.reason')}</div>
        <Input.TextArea
          value={reason}
          maxLength={200}
          autoSize={{ minRows: 2, maxRows: 4 }}
          placeholder={t('adminRoutines.reasonPlaceholder')}
          onChange={(e) => setReason(e.target.value)}
          data-field="admin-routine-reason"
        />
      </Modal>
    </AdminPage>
  )
}

/** 访问条件由路由守卫按 admin.assistant 判断（与 "AI 助理启用与概览" 同组）。 */
export function AdminRoutinesPage() {
  return <AdminRoutinesView />
}
