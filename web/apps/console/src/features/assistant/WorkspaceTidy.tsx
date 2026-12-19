import { DeleteOutlined, EyeInvisibleOutlined, EyeOutlined } from '@ant-design/icons'
import { type AssistantFileItem, deleteAssistantFile } from '@zeokeel/api-client'
import { brandIds } from '@zeokeel/brand'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Modal, Tag, Tooltip } from 'antd'
import { useState } from 'react'
import { idem } from '../../shared/useAction.ts'

// 工作区整理（ADR-359～362）："我的文件"默认隐藏助理过程文件；顶部一行说明与开关、一次性整理提示、过程文件标签与一键清理。

const TIDY_HINT_KEY = brandIds.storageKey('workspaceTidyHintDismissed')

function hintDismissed(): boolean {
  try {
    return typeof window !== 'undefined' && window.localStorage.getItem(TIDY_HINT_KEY) === '1'
  } catch {
    return false
  }
}

/** 过程文件的浅色标签（"显示全部"时出现在文件名旁）。 */
export function ProcessFileTag({ block = false }: { block?: boolean }) {
  const { t } = useTranslation()
  const style = block
    ? { alignSelf: 'flex-start' as const, marginInlineEnd: 0, marginBlock: tokens.space[1] }
    : { marginInlineStart: tokens.space[2], marginInlineEnd: 0, flex: 'none' as const }
  return (
    <Tooltip title={t('workspaceTidy.processTagTip')}>
      <Tag data-zk="file-role-process" bordered={false} style={style}>
        {t('workspaceTidy.processTag')}
      </Tag>
    </Tooltip>
  )
}

/**
 * 顶部一行：隐藏了几个助理过程文件 + "显示全部" / "只看常规文件"；显示全部时可一键删除这些过程文件（先确认）。
 * 没有过程文件时不渲染。
 */
export function ProcessFilesBar({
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
  const { message } = App.useApp()
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState(false)
  if (!showAll && hidden <= 0) return null
  const clean = async () => {
    setBusy(true)
    let ok = 0
    let failed = 0
    for (const f of processItems) {
      try {
        await deleteAssistantFile(client, f.path, idem())
        ok++
      } catch {
        failed++
      }
    }
    setBusy(false)
    if (failed === 0) void message.success(t('workspaceTidy.cleaned', { count: ok }))
    else void message.warning(t('workspaceTidy.cleanPartial', { ok, failed }))
    onCleaned()
  }
  return (
    <div
      data-zk="files-process-bar"
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'center',
        gap: tokens.space[2],
        padding: `${tokens.space[2]}px ${tokens.space[3]}px`,
        borderRadius: tokens.radius.control,
        background: cssVar('color.bgLayout'),
        color: cssVar('color.textSecondary'),
        fontSize: tokens.font.size.base,
      }}
    >
      <span style={{ flex: 1, flexBasis: 240, minWidth: 0 }}>
        {showAll ? t('workspaceTidy.showingAll') : t('workspaceTidy.hiddenBar', { count: hidden })}
      </span>
      {showAll && processItems.length > 0 && (
        <Button
          size="small"
          danger
          icon={<DeleteOutlined />}
          loading={busy}
          data-action="files-clean-process"
          onClick={() => setConfirm(true)}
        >
          {t('workspaceTidy.cleanAll', { count: processItems.length })}
        </Button>
      )}
      <Button
        size="small"
        icon={showAll ? <EyeInvisibleOutlined /> : <EyeOutlined />}
        data-action={showAll ? 'files-hide-process' : 'files-show-all'}
        aria-pressed={showAll}
        onClick={() => onToggle(!showAll)}
      >
        {showAll ? t('workspaceTidy.hideProcess') : t('workspaceTidy.showAll')}
      </Button>
      <Modal
        open={confirm}
        title={t('workspaceTidy.cleanConfirmTitle', { count: processItems.length })}
        okText={t('assistantWorkbench.filesPage.delete')}
        okButtonProps={{ danger: true, ...({ 'data-action': 'files-clean-process-confirm' } as object) }}
        onOk={() => {
          setConfirm(false)
          void clean().catch((e: unknown) => void message.error(errorText(t, e)))
        }}
        onCancel={() => setConfirm(false)}
        destroyOnHidden
      >
        {t('workspaceTidy.cleanConfirmDesc')}
      </Modal>
    </div>
  )
}

/** 升级后的一次性整理提示：历史过程文件已收起（没有删除）；"查看并整理"切到全部，"知道了"不再显示。 */
export function TidyHint({ count, onReview }: { count: number; onReview: () => void }) {
  const { t } = useTranslation()
  const [dismissed, setDismissed] = useState(hintDismissed)
  if (count <= 0 || dismissed) return null
  const dismiss = () => {
    try {
      window.localStorage.setItem(TIDY_HINT_KEY, '1')
    } catch {
      // 无法记住时本次会话内隐藏即可
    }
    setDismissed(true)
  }
  return (
    <Alert
      type="info"
      showIcon
      data-zk="files-tidy-hint"
      title={t('workspaceTidy.tidyTitle')}
      // 按钮放在说明文字下方同一行（U13，ADR-370）：Alert 右侧的 action 区在窄宽度下会把两个按钮上下堆叠、位置偏
      description={
        <>
          <div>{t('workspaceTidy.tidyDesc', { count })}</div>
          <div
            data-zk="files-tidy-actions"
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              gap: tokens.space[2],
              marginTop: tokens.space[2],
            }}
          >
            <Button
              size="small"
              type="primary"
              data-action="files-tidy-review"
              onClick={() => {
                dismiss()
                onReview()
              }}
            >
              {t('workspaceTidy.tidyReview')}
            </Button>
            <Button size="small" data-action="files-tidy-dismiss" onClick={dismiss}>
              {t('workspaceTidy.tidyDismiss')}
            </Button>
          </div>
        </>
      }
    />
  )
}

/** 助理内部区域（.zeokeel/work 草稿区、.zeokeel/runs 归档区）的业务说法；普通路径返回 undefined（照常显示路径）。 */
export function workspaceLocation(path: string): { key: string } | undefined {
  if (path.startsWith(`.${brandIds.id}/work/`)) return { key: 'workspaceTidy.locScratch' }
  if (path.startsWith(`.${brandIds.id}/runs/`)) return { key: 'workspaceTidy.locRuns' }
  return undefined
}
