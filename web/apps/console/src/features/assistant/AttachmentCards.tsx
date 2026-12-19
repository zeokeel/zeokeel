// 附件卡片（第 21.14.7 节，ADR-431）：输入框里待发送的附件与已发送消息里的附件。
// 图片显示缩略图，文件显示类型图标、名称与大小；不显示工作区路径。

import { CloseOutlined, ExclamationCircleOutlined, InfoCircleOutlined, LoadingOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import {
  attachmentHints,
  type ComposerAttachment,
  type MessageAttachment,
  previewAssistantFile,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { tokens } from '@zeokeel/ui'

import { FileTypeIcon } from './FileTypeIcon.tsx'
import './attachments.css'
import { formatBytes } from './workbench.ts'

function Thumb({ name, url }: { name: string; url?: string | undefined }) {
  return (
    <span className="zk-att-thumb" aria-hidden="true">
      {url ? (
        <img src={url} alt="" loading="lazy" />
      ) : (
        <FileTypeIcon name={name} style={{ fontSize: tokens.font.size.lg }} />
      )}
    </span>
  )
}

/** 输入框上方的附件卡片与提示。 */
export function ComposerAttachmentCards({
  items,
  seesImages,
  onRemove,
}: {
  items: readonly ComposerAttachment[]
  /** 当前模型能否直接看图；undefined = 未知（不提示）。 */
  seesImages: boolean | undefined
  onRemove: (id: string) => void
}) {
  const { t } = useTranslation()
  if (items.length === 0) return null
  const hints = attachmentHints(items, seesImages)
  return (
    <div data-zk="assistant-attachments" className="zk-att-area">
      <div className="zk-att-list">
        {items.map((a) => (
          <div
            key={a.id}
            className="zk-att-card"
            data-zk="assistant-attachment"
            data-kind={a.kind}
            data-status={a.status}
            data-name={a.name}
            title={a.name}
          >
            <Thumb name={a.name} url={a.kind === 'image' ? a.previewUrl : undefined} />
            <span className="zk-att-meta">
              <span className="zk-att-name">{a.name}</span>
              <span className="zk-att-sub">
                {a.status === 'uploading' ? (
                  <>
                    <LoadingOutlined aria-hidden="true" /> {t('assistantAttachments.uploading')}
                  </>
                ) : a.status === 'failed' ? (
                  <span className="zk-att-failed">
                    <ExclamationCircleOutlined aria-hidden="true" /> {t('assistantAttachments.failed')}
                  </span>
                ) : (
                  formatBytes(a.size)
                )}
              </span>
            </span>
            <button
              type="button"
              className="zk-att-remove"
              data-action="assistant-attachment-remove"
              aria-label={t('assistantAttachments.remove', { name: a.name })}
              title={t('assistantAttachments.remove', { name: a.name })}
              onClick={() => onRemove(a.id)}
            >
              <CloseOutlined aria-hidden="true" />
            </button>
          </div>
        ))}
      </div>
      {(hints.noVision || hints.tooManyImages) && (
        <div role="status" data-zk="assistant-attachment-hint" className="zk-att-hint">
          <InfoCircleOutlined aria-hidden="true" />
          <span>{hints.noVision ? t('assistantAttachments.noVision') : t('assistantAttachments.tooManyImages')}</span>
        </div>
      )}
    </div>
  )
}

/** 已发送图片的缩略图：经预览接口取短期查看地址（10 分钟有效）。 */
function useThumbUrl(path: string, enabled: boolean): string | undefined {
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.assistant.file.preview', 'thumb', path],
    enabled,
    retry: false,
    staleTime: 5 * 60_000,
    queryFn: ({ signal }) => previewAssistantFile(client, { path }, { signal }),
  })
  return q.data?.kind === 'image' ? q.data.url : undefined
}

function SentCard({ a, onOpen }: { a: MessageAttachment; onOpen: (a: MessageAttachment) => void }) {
  const { t } = useTranslation()
  const image = a.kind === 'image'
  const url = useThumbUrl(a.path, image)
  const sub = [a.width && a.height ? `${a.width}×${a.height}` : '', a.size !== undefined ? formatBytes(a.size) : '']
    .filter(Boolean)
    .join(' · ')
  return (
    <button
      type="button"
      className="zk-att-card zk-att-sent"
      data-zk="assistant-attachment"
      data-kind={a.kind}
      data-action="assistant-attachment-open"
      data-name={a.name}
      title={t('assistantAttachments.open', { name: a.name })}
      onClick={() => onOpen(a)}
    >
      <Thumb name={a.name} url={url} />
      <span className="zk-att-meta">
        <span className="zk-att-name">{a.name}</span>
        {sub && <span className="zk-att-sub">{sub}</span>}
      </span>
    </button>
  )
}

/** 已发送消息里的附件（员工气泡下方，靠右）。 */
export function SentAttachments({
  items,
  onOpen,
}: {
  items: readonly MessageAttachment[]
  onOpen: (a: MessageAttachment) => void
}) {
  if (items.length === 0) return null
  return (
    <div data-zk="chat-user-attachments" className="zk-att-list zk-att-list-end">
      {items.map((a) => (
        <SentCard key={a.path} a={a} onOpen={onOpen} />
      ))}
    </div>
  )
}
