import { useQuery } from '@tanstack/react-query'
import { type AssistantFileItem, deleteAssistantFile, listAssistantFiles } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { StatusTag, tokens } from '@zeokeel/ui'
import { Button, Dialog, List, NoticeBar, Toast } from 'antd-mobile'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { idem } from '../client.ts'
import { filePreviewHref } from './MobileFilePreview.tsx'

// 手机端工作区整理（ADR-359～362）："我的文件"默认隐藏助理过程文件；显示全部、一键清理、一次性整理提示；
// 对话里任务的过程文件折叠成一行。

const TIDY_HINT_KEY = 'zeokeel.workspaceTidyHintDismissed'

function hintDismissed(): boolean {
  try {
    return typeof window !== 'undefined' && window.localStorage.getItem(TIDY_HINT_KEY) === '1'
  } catch {
    return false
  }
}

/** 过程文件标签。 */
export function MobileProcessTag() {
  const { t } = useTranslation()
  return (
    <StatusTag data-zk="m-file-role-process" tone="neutral" style={{ marginInlineStart: tokens.space[2] }}>
      {t('workspaceTidy.processTag')}
    </StatusTag>
  )
}

/** 顶部一行：隐藏了几个过程文件 + 显示全部 / 只看常规文件；显示全部时可一键删除过程文件。 */
export function MobileProcessBar({
  hidden,
  showAll,
  onToggle,
  processItems,
  onCleaned,
}: {
  hidden: number
  showAll: boolean
  onToggle: (all: boolean) => void
  processItems: AssistantFileItem[]
  onCleaned: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  if (!showAll && hidden <= 0) return null
  const clean = async () => {
    const ok = await Dialog.confirm({
      title: t('workspaceTidy.cleanConfirmTitle', { count: processItems.length }),
      content: t('workspaceTidy.cleanConfirmDesc'),
    })
    if (!ok) return
    let done = 0
    let failed = 0
    for (const f of processItems) {
      try {
        await deleteAssistantFile(client, f.path, idem())
        done++
      } catch {
        failed++
      }
    }
    Toast.show(
      failed === 0
        ? { icon: 'success', content: t('workspaceTidy.cleaned', { count: done }) }
        : { icon: 'fail', content: t('workspaceTidy.cleanPartial', { ok: done, failed }) },
    )
    onCleaned()
  }
  return (
    <div
      data-zk="m-files-process-bar"
      className="m-pad"
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        color: 'var(--adm-color-weak)',
        fontSize: tokens.font.size.compact,
      }}
    >
      <span>{showAll ? t('workspaceTidy.showingAll') : t('workspaceTidy.hiddenBar', { count: hidden })}</span>
      <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <Button
          size="small"
          data-action={showAll ? 'm-files-hide-process' : 'm-files-show-all'}
          onClick={() => onToggle(!showAll)}
        >
          {showAll ? t('workspaceTidy.hideProcess') : t('workspaceTidy.showAll')}
        </Button>
        {showAll && processItems.length > 0 && (
          <Button
            size="small"
            color="danger"
            fill="outline"
            data-action="m-files-clean-process"
            onClick={() => void clean()}
          >
            {t('workspaceTidy.cleanAll', { count: processItems.length })}
          </Button>
        )}
      </div>
    </div>
  )
}

/** 升级后的一次性整理提示。 */
export function MobileTidyHint({ count, onReview }: { count: number; onReview: () => void }) {
  const { t } = useTranslation()
  const [dismissed, setDismissed] = useState(hintDismissed)
  if (count <= 0 || dismissed) return null
  const dismiss = () => {
    try {
      window.localStorage.setItem(TIDY_HINT_KEY, '1')
    } catch {
      // 记不住时本次隐藏即可
    }
    setDismissed(true)
  }
  return (
    <NoticeBar
      data-zk="m-files-tidy-hint"
      color="info"
      wrap
      closeable
      onClose={dismiss}
      content={
        <span>
          {t('workspaceTidy.tidyDesc', { count })}{' '}
          <Button
            size="mini"
            color="primary"
            fill="none"
            data-action="m-files-tidy-review"
            onClick={() => {
              dismiss()
              onReview()
            }}
          >
            {t('workspaceTidy.tidyReview')}
          </Button>
        </span>
      }
    />
  )
}

/** 对话里任务的过程文件折叠成一行；点开后列出，可点开预览。 */
export function MobileProcessFold({ taskId, count }: { taskId: string; count: number | undefined }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  const q = useQuery({
    queryKey: ['platform.assistant.file.list', 'task', taskId, 'process'],
    enabled: open,
    retry: false,
    queryFn: ({ signal }) => listAssistantFiles(client, { taskId, all: true, signal }),
  })
  if (!count || count <= 0) return null
  const items = (q.data?.items ?? []).filter((f) => f.role === 'process')
  return (
    <div data-zk="m-task-process-files">
      <List.Item
        data-action="m-task-files-process"
        arrow={false}
        onClick={() => setOpen((v) => !v)}
        description={open ? undefined : t('workspaceTidy.foldHint')}
      >
        <span style={{ color: 'var(--adm-color-weak)' }}>
          {open ? t('workspaceTidy.foldCollapse') : t('workspaceTidy.foldMore', { count })}
        </span>
      </List.Item>
      {open &&
        (q.isPending ? (
          <List.Item>{t('workspaceTidy.foldLoading')}</List.Item>
        ) : q.isError ? (
          <List.Item>{t('workspaceTidy.foldFailed')}</List.Item>
        ) : (
          items.map((f) => (
            <List.Item key={f.path} arrow onClick={() => navigate(filePreviewHref(f.path))}>
              <span style={{ overflowWrap: 'anywhere' }}>{f.name}</span>
              <MobileProcessTag />
            </List.Item>
          ))
        ))}
    </div>
  )
}
