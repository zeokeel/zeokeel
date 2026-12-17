import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type ApprovalDetail,
  addSignerArgs,
  approvalOps,
  approvalView,
  approverFieldsArgs,
  reassignArgs,
  transferArgs,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { decideArgs, useApiClient, useMe, useUserNames } from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { Dialog, PullToRefresh, Toast } from 'antd-mobile'
import { useState } from 'react'
import { useParams } from 'react-router'
import { ApprovalDetailView } from '../approvals/ApprovalDetailView.tsx'
import { idem } from '../client.ts'
import { useCapabilities } from '../hooks.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'

/** /apps/:app/approvals/:id：审批详情与处理（<app>.approval.get / decide / withdraw，第 11.5 节）。 */
export function ApprovalDetailPage() {
  const { app = '', id = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const me = useMe()
  const caps = useCapabilities(app)
  const [busy, setBusy] = useState(false)
  const key = ['approval.get', app, id]
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => client.call<ApprovalDetail>(`${app}.approval.get`, { id }, { signal }),
  })
  const nameOf = useUserNames(
    q.data
      ? [q.data.instance.initiatorId, ...q.data.tasks.flatMap((x) => [x.assigneeId, x.delegatedFrom, x.substitutedFor])]
      : [],
  )
  // 关联记录链接：后端只给出对象稳定 ID（obj_…），manifest 中没有稳定 ID → api_name 的映射，暂不提供跳转。
  const view = q.data && me.data ? approvalView(q.data, me.data.id) : undefined
  const ops = view ? approvalOps(view, app, caps) : undefined
  const taskId = view?.myTaskId
  const act = async (fn: () => Promise<unknown>, done: string) => {
    setBusy(true)
    try {
      await fn()
      Toast.show({ icon: 'success', content: done })
      await qc.invalidateQueries({ queryKey: key })
      await qc.invalidateQueries({ queryKey: ['approval.list'] })
      void qc.invalidateQueries({ queryKey: ['todo'] })
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <Page title={t('approval.detail')}>
      {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
      {(q.isPending || me.isPending) && <Loading />}
      {view && (
        <PullToRefresh onRefresh={async () => void (await q.refetch())}>
          <ApprovalDetailView
            view={view}
            {...(me.data ? { userId: me.data.id } : {})}
            nameOf={nameOf}
            busy={busy}
            onDecide={(decision, comment, fieldValues) => {
              const taskId = view.myTaskId
              if (!taskId) return
              const args: Record<string, unknown> = { ...decideArgs(taskId, decision, comment) }
              const fv =
                decision === 'approve' && fieldValues ? approverFieldsArgs(view.fieldSchema, fieldValues) : undefined
              if (fv) args.fieldValues = fv
              void act(() => client.call(`${app}.approval.decide`, args, idem()), t('approval.decided'))
            }}
            onReturn={(step, comment) => {
              const taskId = view.myTaskId
              if (!taskId) return
              const args: Record<string, unknown> = { taskId, step }
              if (comment.trim()) args.comment = comment.trim()
              void act(() => client.call(`${app}.approval.return_to`, args, idem()), t('approvalFlow.returnTo.done'))
            }}
            onWithdraw={async () => {
              if (!(await Dialog.confirm({ content: t('approval.withdrawConfirm') }))) return
              void act(() => client.call(`${app}.approval.withdraw`, { id }, idem()), t('approval.withdrawn'))
            }}
            {...(ops?.transfer && taskId
              ? {
                  onTransfer: (to: string, name: string, comment: string) =>
                    void act(
                      () => client.call(`${app}.approval.transfer`, transferArgs(taskId, to, comment), idem()),
                      t('approvalOps.transfer.done', { name }),
                    ),
                }
              : {})}
            {...(ops?.addSigner && taskId
              ? {
                  onAddSigner: (ids: string[], mode: 'all' | 'any', comment: string) =>
                    void act(
                      () =>
                        client.call(`${app}.approval.add_signer`, addSignerArgs(taskId, ids, mode, comment), idem()),
                      t('approvalOps.addSigner.done', { count: new Set(ids).size }),
                    ),
                }
              : {})}
            {...(ops?.reassign
              ? {
                  onReassign: (ids: string[]) =>
                    void act(
                      () => client.call(`${app}.approval.reassign`, reassignArgs(id, ids), idem()),
                      t('approvalOps.reassign.done'),
                    ),
                }
              : {})}
          />
        </PullToRefresh>
      )}
    </Page>
  )
}
