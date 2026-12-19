// 对话右栏 "产出的文件" 的紧凑卡片（B8，ADR-369）：右栏只有约 300px，正文里的 FileCard 带文字按钮，
// 放进右栏会把文件名挤成逐字竖排。这里文件名最多两行、超出省略（悬停看完整路径），操作只用图标按钮。

import { DownloadOutlined, EyeOutlined, FolderAddOutlined } from '@ant-design/icons'
import type { AssistantFileItem, FileChange } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, px, tokens } from '@zeokeel/ui'
import { Button, Tooltip } from 'antd'
import { ChangeTag } from './FilePreviewDrawer.tsx'
import { FileTypeIcon } from './FileTypeIcon.tsx'
import { formatBytes } from './workbench.ts'

export interface ContextFileActions {
  busy: string | undefined
  open: (f: AssistantFileItem) => void
  download: (f: AssistantFileItem) => unknown
  saveToRecord: (f: AssistantFileItem) => void
}

export function ContextFileCard({
  file,
  actions,
  canRead,
}: {
  file: AssistantFileItem
  actions: ContextFileActions
  canRead: boolean
}) {
  const { t } = useTranslation()
  const readable = canRead || !!file.appFile
  const previewable = canRead && file.source === 'workspace'
  const change =
    file.change === 'created' || file.change === 'modified'
      ? (file.change as FileChange)
      : file.change
        ? 'changed'
        : undefined
  const icon = (label: string, action: string, node: React.ReactNode, onClick: () => void, loading = false) => (
    <Tooltip title={label}>
      <Button
        size="small"
        type="text"
        icon={node}
        data-action={action}
        aria-label={label}
        loading={loading}
        onClick={onClick}
      />
    </Tooltip>
  )
  return (
    <div
      data-zk="assistant-context-file"
      data-path={file.path}
      style={{
        display: 'flex',
        alignItems: 'flex-start',
        gap: tokens.space[2],
        padding: `${px(tokens.space[2])} ${px(tokens.space[2])} ${px(tokens.space[2])} ${px(tokens.space[3])}`,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        borderRadius: tokens.radius.control,
        background: cssVar('color.bgContainer'),
        minWidth: 0,
      }}
    >
      <FileTypeIcon
        name={file.name}
        style={{ fontSize: tokens.font.size.lg, marginTop: tokens.space[1], flexShrink: 0 }}
      />
      <div style={{ display: 'flex', flexDirection: 'column', minWidth: 0, flex: 1 }}>
        <button
          type="button"
          className="zk-text-link"
          data-action={previewable ? 'assistant-file-open' : undefined}
          disabled={!previewable}
          title={file.path}
          onClick={() => previewable && actions.open(file)}
          style={{
            display: '-webkit-box',
            WebkitLineClamp: 2,
            WebkitBoxOrient: 'vertical',
            overflow: 'hidden',
            wordBreak: 'break-word',
            color: cssVar('color.text'),
            background: 'none',
            border: 0,
            padding: 0,
            font: 'inherit',
            cursor: previewable ? 'pointer' : 'default',
            textAlign: 'start',
          }}
        >
          {file.name}
        </button>
        <span
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: tokens.space[1],
            whiteSpace: 'nowrap',
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            fontSize: tokens.font.size.xs,
            color: cssVar('color.textTertiary'),
          }}
        >
          {change && <ChangeTag change={change} />}
          <span style={{ whiteSpace: 'nowrap' }}>{formatBytes(file.bytes)}</span>
          {file.appFile ? <span>· {t('assistantWorkbench.files.fromApp')}</span> : null}
        </span>
        {!readable && (
          <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
            {t('assistantWorkbench.files.notDownloadable')}
          </span>
        )}
      </div>
      {readable && (
        <div style={{ display: 'flex', flexShrink: 0, alignItems: 'center' }}>
          {previewable &&
            icon(t('assistantWorkbench.files.preview'), 'assistant-file-preview', <EyeOutlined />, () =>
              actions.open(file),
            )}
          {previewable &&
            icon(t('assistantFiles.saveTo'), 'assistant-file-save-to', <FolderAddOutlined />, () =>
              actions.saveToRecord(file),
            )}
          {icon(
            t('assistantWorkbench.files.download'),
            'assistant-file-download',
            <DownloadOutlined />,
            () => void actions.download(file),
            actions.busy === file.path,
          )}
        </div>
      )}
    </div>
  )
}
