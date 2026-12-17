import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type ApprovalDetail,
  type ApprovalInstanceItem,
  type ApprovalListInstancesOutput,
  type ApprovalListTasksOutput,
  type ApprovalTaskItem,
  addSignerArgs,
  approvalOps,
  approvalView,
  approverFieldsArgs,
  reassignArgs,
  transferArgs,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useManifest, useMe, useUserNames } from '@zeokeel/renderer'
import { EmptyState, errorText, PageHeader, StatusTag, TimeText, tokens } from '@zeokeel/ui'
import { Alert, Card, Drawer, Skeleton, Table, Tabs, Typography } from 'antd'
import { useParams, useSearchParams } from 'react-router'
import { TODO_KEY } from '../../shared/todoQueries.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { useCapabilities } from '../useNav.ts'
import { ApprovalDetailView, ApprovalStatusTag, substitutedForName } from './ApprovalViews.tsx'
import {
  type ApprovalTab,
  approvalEmptyKey,
  approvalListRequest,
  approvalPageTitle,
  approvalTab,
  approvalTabLabel,
  initiatorName,
  isTaskTab,
  visibleApprovalTabs,
} from './tabs.ts'

type Row = { key: string; instanceId: string; item: ApprovalTaskItem | ApprovalInstanceItem; isTask: boolean }

function ApprovalList({ app, tab, onOpen }: { app: string; tab: ApprovalTab; onOpen: (instanceId: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['approval.list', app, tab],
    queryFn: ({ signal }) => {
      const r = approvalListRequest(app, tab)
      return client.call<ApprovalListTasksOutput | ApprovalListInstancesOutput>(r.capability, r.args, { signal })
    },
  })
  const taskTab = isTaskTab(tab)
  const nameOf = useUserNames(
    taskTab
      ? ((q.data?.items ?? []) as ApprovalTaskItem[]).flatMap((x) => [x.substitutedFor, x.delegatedFrom, x.assigneeId])
      : [],
  )
  const rows: Row[] = taskTab
    ? ((q.data?.items ?? []) as ApprovalTaskItem[]).map((item) => ({
        key: item.taskId,
        instanceId: item.instanceId,
        item,
        isTask: true,
      }))
    : ((q.data?.items ?? []) as ApprovalInstanceItem[]).map((item) => ({
        key: item.id,
        instanceId: item.id,
        item,
        isTask: false,
      }))
  if (q.error) return <Alert type="error" showIcon title={errorText(t, q.error)} />
  return (
    <Table<Row>
      size="middle"
      rowKey="key"
      loading={q.isPending}
      dataSource={rows}
      pagination={false}
      locale={{
        emptyText: (
          <EmptyState
            size="compact"
            illustration="inbox"
            title={t(approvalEmptyKey(tab))}
            description={t(`${approvalEmptyKey(tab)}Hint`)}
          />
        ),
      }}
      onRow={(r) => ({ onClick: () => onOpen(r.instanceId), style: { cursor: 'pointer' } })}
      columns={[
        {
          key: 'approval',
          title: t('approval.approval'),
          render: (_, r) => {
            const task = r.isTask ? (r.item as ApprovalTaskItem) : undefined
            const sub = task ? substitutedForName(task, nameOf) : ''
            return (
              <>
                {r.item.title ?? r.item.approval ?? ''}
                {sub && (
                  <Typography.Text type="secondary" data-zk="substituted-for">
                    {' '}
                    （{t('approval.substitutedFor', { name: sub })}）
                  </Typography.Text>
                )}
                {task?.delegatedFrom && tab === 'tasks' && (
                  <StatusTag tone="accent" data-zk="delegated-from" style={{ marginInlineStart: tokens.space[2] }}>
                    {t('approvalFlow.delegatedFrom', { name: nameOf(task.delegatedFrom) })}
                  </StatusTag>
                )}
                {task && tab === 'delegated' && (
                  <Typography.Text type="secondary" data-zk="delegated-to">
                    {' '}
                    （{t('approvalFlow.delegatedTo', { name: nameOf(task.assigneeId) })}）
                  </Typography.Text>
                )}
              </>
            )
          },
        },
        {
          key: 'initiator',
          title: t('approval.initiator'),
          render: (_, r) => initiatorName(r.item.initiatorId, nameOf, t('approval.systemInitiator')),
        },
        {
          key: 'status',
          title: t('migration.status'),
          render: (_, r) =>
            r.isTask ? (
              tab === 'cc' ? (
                t(`approvalFlow.ccPerson.${r.item.status === 'read' ? 'read' : 'pending'}`)
              ) : (
                t(`approval.taskStatus.${r.item.status}`, { defaultValue: r.item.status })
              )
            ) : (
              <ApprovalStatusTag status={r.item.status} />
            ),
        },
        {
          key: 'createdAt',
          title: t('approval.createdAt'),
          render: (_, r) => <TimeText value={r.item.createdAt} relative />,
        },
      ]}
    />
  )
}

function ApprovalDetailPanel({ app, id, onChanged }: { app: string; id: string; onChanged: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const me = useMe()
  const caps = useCapabilities(app)
  const key = ['approval.get', app, id]
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => client.call<ApprovalDetail>(`${app}.approval.get`, { id }, { signal }),
  })
  const nameOf = useUserNames((q.data?.tasks ?? []).flatMap((x) => [x.substitutedFor, x.delegatedFrom, x.assigneeId]))
  // 记录摘要的字段与明细按应用 manifest 中的显示名显示（读不到 manifest 时用字段名）
  const manifest = useManifest(app)
  const objectName = q.data?.instance.objectId ? manifest.data?.objectIds?.[q.data.instance.objectId] : undefined
  const schema = objectName ? manifest.data?.objects[objectName]?.schema : undefined
  const after = async (msg: string) => {
    void message.success(msg)
    await qc.invalidateQueries({ queryKey: key })
    // 待办列表与工作台 "我的待办"（转交、加签、指定审批人都会改变待办）
    void qc.invalidateQueries({ queryKey: [TODO_KEY] })
    onChanged()
  }
  if (q.error) return <Alert type="error" showIcon title={errorText(t, q.error)} />
  if (!q.data || !me.data) return <Skeleton active />
  const d = approvalView(q.data, me.data.id)
  const ops = approvalOps(d, app, caps)
  const taskId = d.myTaskId
  return (
    <ApprovalDetailView
      view={d}
      userId={me.data.id}
      nameOf={nameOf}
      busy={busy}
      {...(schema ? { schema } : {})}
      onDecide={(decision, comment, fieldValues) =>
        void run(async () => {
          if (!d.myTaskId) return
          const args: Record<string, unknown> = { taskId: d.myTaskId, decision }
          if (comment.trim()) args.comment = comment.trim()
          const fv = decision === 'approve' && fieldValues ? approverFieldsArgs(d.fieldSchema, fieldValues) : undefined
          if (fv) args.fieldValues = fv
          await client.call(`${app}.approval.decide`, args, idem())
          await after(t('approval.decided'))
        })
      }
      onReturn={(step, comment) =>
        void run(async () => {
          if (!d.myTaskId) return
          const args: Record<string, unknown> = { taskId: d.myTaskId, step }
          if (comment.trim()) args.comment = comment.trim()
          await client.call(`${app}.approval.return_to`, args, idem())
          await after(t('approvalFlow.returnTo.done'))
        })
      }
      onWithdraw={() =>
        void run(async () => {
          await client.call(`${app}.approval.withdraw`, { id: d.id }, idem())
          await after(t('approval.withdrawn'))
        })
      }
      {...(ops.transfer && taskId
        ? {
            onTransfer: (to: string, name: string, comment: string) =>
              void run(async () => {
                await client.call(`${app}.approval.transfer`, transferArgs(taskId, to, comment), idem())
                await after(t('approvalOps.transfer.done', { name }))
              }),
          }
        : {})}
      {...(ops.addSigner && taskId
        ? {
            onAddSigner: (ids: string[], mode: 'all' | 'any', comment: string) =>
              void run(async () => {
                await client.call(`${app}.approval.add_signer`, addSignerArgs(taskId, ids, mode, comment), idem())
                await after(t('approvalOps.addSigner.done', { count: new Set(ids).size }))
              }),
          }
        : {})}
      {...(ops.reassign
        ? {
            onReassign: (ids: string[]) =>
              void run(async () => {
                await client.call(`${app}.approval.reassign`, reassignArgs(d.id, ids), idem())
                await after(t('approvalOps.reassign.done'))
              }),
          }
        : {})}
    />
  )
}

/** /a/:app/approvals："我的待办"（待我审批、我发起的、我参与的；?tab= 选页签，?instance= 打开详情与决策）。 */
export function ApprovalCenterPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const qc = useQueryClient()
  const caps = useCapabilities(app)
  const [search, setSearch] = useSearchParams()
  const tabs = visibleApprovalTabs(app, caps)
  const asked = approvalTab(search.get('tab'))
  // 没有权限的页签（如非应用管理员打开 ?tab=suspended）回到待我审批
  const tab = caps && !tabs.includes(asked) ? 'tasks' : asked
  const setTab = (k: ApprovalTab) =>
    setSearch(
      (s) => {
        const n = new URLSearchParams(s)
        n.set('tab', k)
        return n
      },
      { replace: true },
    )
  const instance = search.get('instance') ?? undefined
  const open = (id: string | undefined) =>
    setSearch(
      (s) => {
        const n = new URLSearchParams(s)
        if (id) n.set('instance', id)
        else n.delete('instance')
        return n
      },
      { replace: true },
    )
  return (
    <>
      <PageHeader title={t(approvalPageTitle(tab))} />
      <Card>
        <Tabs
          activeKey={tab}
          onChange={(k) => setTab(k as ApprovalTab)}
          items={tabs.map((k) => ({
            key: k,
            label: t(approvalTabLabel(k)),
            children: <ApprovalList app={app} tab={k} onOpen={open} />,
          }))}
        />
        <Drawer
          open={instance !== undefined}
          size={720}
          title={t('approval.detail')}
          onClose={() => open(undefined)}
          destroyOnHidden
        >
          {instance && (
            <ApprovalDetailPanel
              app={app}
              id={instance}
              onChanged={() => void qc.invalidateQueries({ queryKey: ['approval.list', app] })}
            />
          )}
        </Drawer>
      </Card>
    </>
  )
}
