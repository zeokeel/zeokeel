import { useQuery } from '@tanstack/react-query'
import {
  ATTACHMENT_PREPARE_MAX_BYTES,
  addAttachment,
  attachmentHints,
  attachmentNeedsChunked,
  attachmentsForSend,
  type ComposerAttachment,
  canSendWith,
  composerAttachmentsReducer,
  getAssistantStatus,
  isImageFile,
  listAssistantFiles,
  localUploadResumeStore,
  MESSAGE_ATTACHMENTS_MAX,
  type MessageAttachment,
  prepareUpload,
  previewAssistantFile,
  thumbnailDataUrl,
  UploadPrepareError,
  uploadComposerAttachment,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, formatFileSize } from '@zeokeel/ui'
import { SpinLoading, Toast } from 'antd-mobile'
import { useReducer, useRef } from 'react'
import { Link } from 'react-router'
import { idem } from '../client.ts'
import { AttachIcon } from '../layout/icons.tsx'
import { bytesToBase64 } from './ask.ts'
import { filePreviewHref } from './MobileFilePreview.tsx'

/** 助理电脑（工作区）是否可用：与桌面 useWorkspaceAvailable 同一探测。 */
function useWorkspaceAvailable(): boolean {
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.assistant.file.list', 'probe'],
    retry: false,
    staleTime: 60_000,
    queryFn: ({ signal }) => listAssistantFiles(client, { limit: 1, signal }),
  })
  return q.data?.workspace.available === true
}

/** 个人助理当前选用的模型能否直接看图（ADR-430）；未知时 undefined。 */
function useSeesImages(): boolean | undefined {
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.assistant.status'],
    retry: false,
    staleTime: 60_000,
    queryFn: ({ signal }) => getAssistantStatus(client, { signal }),
  })
  return q.data?.personal?.seesImages
}

let seq = 0

/**
 * 对话输入区的附件（第 21.3.7、21.14.7 节，ADR-431）：选择文件或拍照 → 图片超限先压缩 → 上传到工作区 uploads/ →
 * 输入框上方显示附件卡片；发送时作为消息的附件。
 */
export function useMobileAttachments() {
  const { t } = useTranslation()
  const client = useApiClient()
  const available = useWorkspaceAvailable()
  const seesImages = useSeesImages()
  const [items, dispatch] = useReducer(composerAttachmentsReducer, [])
  const ref = useRef(items)
  ref.current = items
  const uploadOne = async (raw: File) => {
    let file: File
    try {
      // 大文件分片上传，单文件上限由服务端 agent.workspace.upload_max 校验（ADR-481）
      file = (await prepareUpload(raw, { maxBytes: ATTACHMENT_PREPARE_MAX_BYTES })).file
    } catch (e) {
      const big = e instanceof UploadPrepareError && e.reason === 'tooLargeAfterCompress'
      Toast.show({ icon: 'fail', content: t(big ? 'mobileAsk.tooBig' : 'mobileAsk.tooLarge') })
      return
    }
    const image = isImageFile(file.name, file.type)
    // 小文件读出 base64（一次性上传与缩略图）；大文件不整读进内存
    let b64: string | undefined
    if (!attachmentNeedsChunked(file.size)) {
      try {
        b64 = bytesToBase64(new Uint8Array(await file.arrayBuffer()))
      } catch {
        return
      }
    }
    seq += 1
    const item: ComposerAttachment = {
      id: `m-att-${seq}`,
      name: file.name,
      size: file.size,
      kind: image ? 'image' : 'file',
      status: 'uploading',
      previewUrl: b64 === undefined ? undefined : thumbnailDataUrl(file.name, file.type, b64),
    }
    const added = addAttachment(ref.current, item)
    if (added.full) {
      Toast.show({ content: t('mobileAsk.full', { max: MESSAGE_ATTACHMENTS_MAX }) })
      return
    }
    ref.current = added.list
    dispatch({ type: 'add', item })
    try {
      const out = await uploadComposerAttachment(client, file, {
        ...idem(),
        contentBase64: b64,
        resume: localUploadResumeStore(),
      })
      dispatch({ type: 'uploaded', id: item.id, path: out.path, name: out.path.split('/').pop() || file.name })
    } catch (e) {
      dispatch({ type: 'failed', id: item.id })
      Toast.show({ icon: 'fail', content: `${t('mobileAsk.uploadFailed')}：${errorText(t, e)}` })
    }
  }
  const remove = (id: string) => {
    dispatch({ type: 'remove', id })
  }
  const clear = () => {
    dispatch({ type: 'clear' })
  }
  return {
    available,
    seesImages,
    items,
    uploading: items.some((a) => a.status === 'uploading'),
    forSend: () => attachmentsForSend(ref.current),
    canSend: (text: string) => canSendWith(text, items),
    upload: (files: readonly File[]) => {
      for (const f of files) void uploadOne(f)
    },
    remove,
    clear,
  }
}

/** 附件按钮（回形针）：助理电脑未开启时不显示。 */
export function MobileUpload({
  available,
  busy,
  onFiles,
}: {
  available: boolean
  busy: boolean
  onFiles: (files: File[]) => void
}) {
  const { t } = useTranslation()
  const input = useRef<HTMLInputElement>(null)
  if (!available) return null
  return (
    <>
      <button
        type="button"
        className="m-attach"
        data-action="m-assistant-upload"
        aria-label={t('mobileAsk.attach')}
        title={t('mobileAsk.attach')}
        onClick={() => input.current?.click()}
      >
        {busy ? <SpinLoading style={{ '--size': '20px' }} aria-label={t('mobileAsk.uploading')} /> : <AttachIcon />}
      </button>
      <input
        ref={input}
        type="file"
        hidden
        multiple
        data-zk="m-assistant-upload-input"
        onChange={(e) => {
          const files = Array.from(e.target.files ?? [])
          e.target.value = ''
          if (files.length > 0) onFiles(files)
        }}
      />
    </>
  )
}

function Thumb({ a }: { a: { kind?: string | undefined; previewUrl?: string | undefined; name: string } }) {
  return (
    <span className="m-att-thumb" aria-hidden="true">
      {a.kind === 'image' && a.previewUrl ? <img src={a.previewUrl} alt="" /> : <AttachIcon />}
    </span>
  )
}

/** 输入框上方的附件卡片（横排，可删除）与提示。 */
export function MobileAttachmentCards({
  items,
  seesImages,
  onRemove,
}: {
  items: readonly ComposerAttachment[]
  seesImages: boolean | undefined
  onRemove: (id: string) => void
}) {
  const { t } = useTranslation()
  if (items.length === 0) return null
  const hints = attachmentHints(items, seesImages)
  return (
    <div data-zk="m-assistant-attachments" className="m-att-area">
      <div className="m-att-list">
        {items.map((a) => (
          <div key={a.id} className="m-att-card" data-kind={a.kind} data-status={a.status} data-name={a.name}>
            <Thumb a={a} />
            <span className="m-att-meta">
              <span className="m-att-name">{a.name}</span>
              <span className="m-att-sub">
                {a.status === 'uploading'
                  ? t('mobileAsk.uploading')
                  : a.status === 'failed'
                    ? t('mobileAsk.uploadFailed')
                    : formatFileSize(a.size, { style: 'fixed' })}
              </span>
            </span>
            <button
              type="button"
              data-action="m-attachment-remove"
              aria-label={t('mobileAsk.remove', { name: a.name })}
              onClick={() => onRemove(a.id)}
            >
              ×
            </button>
          </div>
        ))}
      </div>
      {(hints.noVision || hints.tooManyImages) && (
        <div role="status" className="m-att-hint" data-zk="m-attachment-hint">
          {hints.noVision ? t('mobileAsk.noVision') : t('mobileAsk.manyImages')}
        </div>
      )}
    </div>
  )
}

function SentCard({ a }: { a: MessageAttachment }) {
  const client = useApiClient()
  const image = a.kind === 'image'
  // 图片缩略图：预览接口给出 10 分钟有效的查看地址
  const q = useQuery({
    queryKey: ['platform.assistant.file.preview', 'thumb', a.path],
    enabled: image,
    retry: false,
    staleTime: 5 * 60_000,
    queryFn: ({ signal }) => previewAssistantFile(client, { path: a.path }, { signal }),
  })
  const url = q.data?.kind === 'image' ? q.data.url : undefined
  return (
    <Link to={filePreviewHref(a.path)} className="m-att-card m-att-sent" data-kind={a.kind}>
      <Thumb a={{ ...a, previewUrl: url }} />
      <span className="m-att-meta">
        <span className="m-att-name">{a.name}</span>
        <span className="m-att-sub">
          {[
            a.width && a.height ? `${a.width}×${a.height}` : '',
            a.size !== undefined ? formatFileSize(a.size, { style: 'fixed' }) : '',
          ]
            .filter(Boolean)
            .join(' · ')}
        </span>
      </span>
    </Link>
  )
}

/** 已发送消息里的附件：点开进入文件预览页。 */
export function MobileSentAttachments({ items }: { items: readonly MessageAttachment[] }) {
  if (items.length === 0) return null
  return (
    <div data-zk="m-chat-user-attachments" className="m-att-list m-att-list-end">
      {items.map((a) => (
        <SentCard key={a.path} a={a} />
      ))}
    </div>
  )
}
