import { ApiError } from '@zeokeel/api-client'
import { ChangeList } from '@zeokeel/assistant'
import { useTranslation } from '@zeokeel/i18n'
import { ErrorState } from '@zeokeel/ui'
import { Button, Popconfirm, Skeleton } from 'antd'
import { useMemo } from 'react'
import { useAction } from '../../shared/useAction.ts'
import { useDraft, usePublished, useSaveDraft } from './api.ts'
import { draftChangeItems, versionChanges } from './logic.ts'

export interface DraftChangesProps {
  app: string
  /** 只读（发布页）：不显示 "撤销"。 */
  readOnly?: boolean
}

/** 草稿相对正式版的变更清单（ChangeList，按资源），逐项 "撤销" = <app>.dsl.draft.revert（第 12.11.3、14.3.4 节）。 */
export function DraftChanges({ app, readOnly }: DraftChangesProps) {
  const { t } = useTranslation()
  const { busy, run, message } = useAction()
  const draft = useDraft(app)
  const published = usePublished(app)
  const hasDraft = !!draft.data?.fromDraft
  const { revert } = useSaveDraft(app)
  const items = useMemo(
    () =>
      hasDraft
        ? draftChangeItems(versionChanges(draft.data?.version, published.data), draft.data?.version, published.data)
        : [],
    [hasDraft, draft.data, published.data],
  )
  const err = draft.error ?? published.error
  if (err) return <ErrorState error={err} onRetry={() => void Promise.all([draft.refetch(), published.refetch()])} />
  if (draft.isPending || published.isPending) return <Skeleton active />

  const undo = (id: string) =>
    run(async () => {
      try {
        await revert([id], draft.data?.version.contentHash)
        void message.success(t('builder.changes.reverted'))
      } catch (e) {
        if (e instanceof ApiError && e.code === 'conflict') throw new Error(t('builder.changes.conflict'))
        throw e
      }
    })

  return (
    <ChangeList
      items={items}
      empty={t('builder.changes.empty')}
      renderActions={
        readOnly
          ? undefined
          : (i) => (
              <Popconfirm
                title={t('builder.changes.revertConfirm', { title: i.title || i.name })}
                okText={t('builder.changes.revert')}
                cancelText={t('common.cancel')}
                onConfirm={() => void undo(i.id)}
              >
                <Button size="small" type="link" disabled={busy} data-action="revert">
                  {t('builder.changes.revert')}
                </Button>
              </Popconfirm>
            )
      }
    />
  )
}
