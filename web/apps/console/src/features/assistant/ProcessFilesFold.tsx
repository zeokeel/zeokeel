import { DownOutlined, UpOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import { type AssistantFileItem, listAssistantFiles } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, tokens } from '@zeokeel/ui'
import type { ReactNode } from 'react'
import { useState } from 'react'
import { taskFilesKey } from './useAssistantThread.ts'

/**
 * 对话里任务的过程文件折叠成一行（ADR-362）："另有 N 个过程文件"，点开后再读取并逐个列出（可预览、下载、删除）。
 * 交付物与改动过的员工文件由调用方照常展示。
 */
export function ProcessFilesFold({
  taskId,
  count,
  renderFile,
}: {
  taskId: string
  count: number | undefined
  renderFile: (f: AssistantFileItem) => ReactNode
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [open, setOpen] = useState(false)
  const q = useQuery({
    queryKey: [...taskFilesKey(taskId), 'process'],
    enabled: open,
    retry: false,
    staleTime: 30_000,
    queryFn: ({ signal }) => listAssistantFiles(client, { taskId, all: true, signal }),
  })
  if (!count || count <= 0) return null
  const items = (q.data?.items ?? []).filter((f) => f.role === 'process')
  return (
    <div data-zk="task-process-files" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      <button
        type="button"
        className="zk-text-link"
        data-action="task-files-process"
        aria-expanded={open}
        title={t('workspaceTidy.foldHint')}
        onClick={() => setOpen((v) => !v)}
        style={{
          alignSelf: 'flex-start',
          display: 'inline-flex',
          alignItems: 'center',
          gap: tokens.space[1],
          background: 'none',
          border: 0,
          padding: 0,
          font: 'inherit',
          fontSize: tokens.font.size.base,
          color: cssVar('color.textSecondary'),
          cursor: 'pointer',
          minHeight: 32,
        }}
      >
        {open ? <UpOutlined /> : <DownOutlined />}
        {open ? t('workspaceTidy.foldCollapse') : t('workspaceTidy.foldMore', { count })}
      </button>
      {open &&
        (q.isPending ? (
          <span style={{ fontSize: tokens.font.size.base, color: cssVar('color.textTertiary') }}>
            {t('workspaceTidy.foldLoading')}
          </span>
        ) : q.isError ? (
          <span style={{ fontSize: tokens.font.size.base, color: cssVar('color.error') }}>
            {t('workspaceTidy.foldFailed')}
          </span>
        ) : (
          items.map((f) => renderFile(f))
        ))}
    </div>
  )
}
