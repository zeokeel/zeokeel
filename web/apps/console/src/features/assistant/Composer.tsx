import { AppstoreAddOutlined, ArrowUpOutlined, InfoCircleOutlined, PaperClipOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type AppItemV2,
  ATTACHMENT_PREPARE_MAX_BYTES,
  addAttachment,
  attachmentNeedsChunked,
  attachmentsForSend,
  CHAT_REFS_MAX,
  type ChatRef,
  type ChatRefTrigger,
  type ComposerAttachment,
  canSendWith,
  composerAttachmentsReducer,
  getAssistantStatus,
  isImageFile,
  localUploadResumeStore,
  MESSAGE_ATTACHMENTS_MAX,
  prepareUpload,
  refTrigger,
  textAfterSend,
  thumbnailDataUrl,
  UploadPrepareError,
  uploadComposerAttachment,
  withRef,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { AppIcon, cssVar, errorText, tokens, useMediaQuery } from '@zeokeel/ui'
import { Alert, App, Button, Input, Popover, Typography } from 'antd'
import type { TextAreaRef } from 'antd/es/input/TextArea'
import { type ReactNode, useEffect, useLayoutEffect, useReducer, useRef, useState } from 'react'
import { Link } from 'react-router'
import { idem } from '../../shared/useAction.ts'
import { ComposerAttachmentCards } from './AttachmentCards.tsx'
import { needsComputer } from './aiwork.ts'
import { RefChips, RefPicker, type RefPickerHandle } from './ComposerRefs.tsx'

import { applyRefPick, type RefOption } from './composerRefs.ts'
import './aiwork.css'
import { MAX_MESSAGE_LENGTH, pastedFromAfterInput, pastedFromFor } from './personalAssistant.ts'
import './stream.css'
import { FILES_KEY, type SendOptions } from './useAssistantThread.ts'
import type { StopControl } from './useStopGeneration.ts'
import { bytesToBase64, type ComposerState } from './workbench.ts'

export interface ComposerProps {
  composer: ComposerState
  onSend: (text: string, opts: SendOptions) => Promise<boolean>
  onEdit: () => void
  /** 输入框上方的附加内容（应用抽屉的 "正在看" 上下文条）。 */
  header?: ReactNode
  /** 输入区工具栏附加入口（附件按钮之后，例如本次对话的 MCP 连接开关，ADR-341）。 */
  tools?: ReactNode
  /** 输入框初值的外部注入（点示例、"问助理" 托盘按钮）：值变化时替换输入。 */
  preset?: { text: string; nonce: number } | undefined
  /** 本轮附带的页面上下文（发送时并入）。 */
  context?: Record<string, unknown> | undefined
  contextLabel?: string | undefined
  /** 可上传文件（助理电脑可用时）。 */
  canUpload?: boolean
  /** 助理电脑（运行环境）明确未开启：只在相关时刻（点上传、输入涉及文件 / 命令）提示（ADR-223）。 */
  computerOff?: boolean
  /** 输入框 "应用" 选择与 @ 提及可选的应用（ADR-222）；不给则不显示。 */
  apps?: readonly AppItemV2[]
  /** hero：首屏居中的大输入框；dock：对话底部。 */
  variant?: 'hero' | 'dock'
  /** 停止生成（ADR-324）：有进行中的任务时发送键换成 "停止"（有输入时并列），Esc 同效。 */
  stop?: StopControl | undefined
}

/** 应用选择：可搜索的应用列表，选中添加为引用标签（ADR-346）。 */
function AppPicker({ apps, onPick }: { apps: readonly AppItemV2[]; onPick: (app: AppItemV2) => void }) {
  const { t } = useTranslation()
  const [q, setQ] = useState('')
  const kw = q.trim().toLowerCase()
  const list = apps.filter((a) => kw === '' || a.name.toLowerCase().includes(kw) || a.key.toLowerCase().includes(kw))
  return (
    <div
      data-zk="assistant-app-picker"
      style={{ width: 260, display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
    >
      {apps.length > 6 && (
        <Input
          size="small"
          allowClear
          autoFocus
          placeholder={t('assistantWorkbench.aiwork.composer.appsSearch')}
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      )}
      {list.length === 0 ? (
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t('assistantWorkbench.aiwork.composer.appsEmpty')}
        </Typography.Text>
      ) : (
        <div
          role="listbox"
          style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1], maxHeight: 280, overflowY: 'auto' }}
        >
          {list.map((a) => (
            <button
              key={a.key}
              type="button"
              role="option"
              aria-selected={false}
              className="zk-ai-link"
              data-action="assistant-app-pick"
              data-app={a.key}
              onClick={() => onPick(a)}
              style={{ border: 0, background: 'transparent', font: 'inherit', cursor: 'pointer', textAlign: 'start' }}
            >
              <AppIcon
                name={a.name}
                icon={a.branding?.icon}
                logo={a.branding?.logo}
                color={a.branding?.primaryColor}
                size={22}
              />
              <span
                style={{
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  color: cssVar('color.text'),
                }}
              >
                {a.name}
              </span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

/** 发送失败的业务文案（全部可处理：忙 → 查看任务；失效 → 已开新对话；其他 → 原因）。 */
function FailureAlert({ composer }: { composer: ComposerState }) {
  const { t } = useTranslation()
  if (composer.status !== 'failed') return null
  const f = composer.failure
  const title =
    f.kind === 'busy'
      ? t('assistantWorkbench.send.busy')
      : f.kind === 'unavailable'
        ? t('assistantWorkbench.send.unavailable')
        : f.kind === 'stale'
          ? t('assistantWorkbench.send.stale')
          : errorText(t, f.error)
  return (
    <Alert
      type="error"
      showIcon
      data-zk="assistant-send-error"
      data-kind={f.kind}
      title={title}
      description={t('assistantWorkbench.send.kept')}
      {...(f.kind === 'busy'
        ? {
            action: (
              <Link to="/assistant/tasks" data-action="assistant-busy-tasks">
                {t('assistantWorkbench.send.busyLink')}
              </Link>
            ),
          }
        : {})}
    />
  )
}

/** 个人助理当前选用的模型能否直接看图（platform.assistant.status.personal.seesImages，ADR-430）；未知时 undefined。 */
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

let attachmentSeq = 0

/** 底部输入区：桌面 Enter 发送、Shift+Enter 换行；触屏只用按钮发送；上传文件到工作区并在输入框引用。 */
export function Composer({
  composer,
  onSend,
  onEdit,
  header,
  tools,
  preset,
  context,
  contextLabel,
  canUpload,
  computerOff,
  apps,
  variant = 'dock',
  stop,
}: ComposerProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const touch = useMediaQuery('(pointer: coarse)')
  const [text, setText] = useState('')
  const [pastedFrom, setPastedFrom] = useState<string | undefined>()
  // 附件（ADR-431）：上传中 / 已上传 / 失败的卡片；图片的本地缩略图用 data: 地址（站点 CSP 只允许 data: 图片）
  const [attachments, dispatchAtt] = useReducer(composerAttachmentsReducer, [])
  const attRef = useRef(attachments)
  attRef.current = attachments
  const [dragging, setDragging] = useState(false)
  const seesImages = useSeesImages()
  const uploading = attachments.some((a) => a.status === 'uploading')
  const fileRef = useRef<HTMLInputElement>(null)
  const inputRef = useRef<TextAreaRef>(null)
  const [picker, setPicker] = useState<{ open: boolean }>({ open: false })
  // 输入框引用（ADR-346）：已选标签与正在输入的 / @ #
  const [refs, setRefs] = useState<ChatRef[]>([])
  const [trig, setTrig] = useState<ChatRefTrigger | undefined>()
  const pickerHandle = useRef<RefPickerHandle | null>(null)
  const [uploadHint, setUploadHint] = useState(false)
  const [presetSeen, setPresetSeen] = useState<number | undefined>(undefined)
  if (preset && presetSeen !== preset.nonce) {
    setPresetSeen(preset.nonce)
    setText(preset.text)
  }
  // 点示例 / 应用后把光标放到末尾，便于接着补充
  const presetNonce = preset?.nonce
  useEffect(() => {
    if (presetNonce === undefined) return
    const el = inputRef.current?.resizableTextArea?.textArea
    if (!el) return
    el.focus()
    el.setSelectionRange(el.value.length, el.value.length)
  }, [presetNonce])
  const sending = composer.status === 'sending'
  const [focused, setFocused] = useState(false)
  const stopShown = stop?.running === true
  const canSend = canSendWith(text, attachments)
  const removeAttachment = (id: string) => {
    dispatchAtt({ type: 'remove', id })
  }
  const submit = async () => {
    if (sending) return
    if (uploading) {
      void message.info(t('assistantAttachments.uploadingWait'))
      return
    }
    const files = attachmentsForSend(attachments)
    const sent = text
    const ok = await onSend(sent, {
      pastedFrom,
      context,
      contextLabel,
      ...(refs.length > 0 ? { refs } : {}),
      ...(files.length > 0 ? { attachments: files } : {}),
    })
    if (ok) {
      setText((cur) => textAfterSend(cur, sent))
      setPastedFrom(undefined)
      setRefs([])
      setTrig(undefined)
      dispatchAtt({ type: 'clear' })
    }
  }
  /** 上传一个占位卡片对应的文件：图片超限时先在浏览器中压缩（ADR-432）。 */
  const uploadOne = async (raw: File, item: ComposerAttachment) => {
    const drop = () => {
      attRef.current = attRef.current.filter((x) => x.id !== item.id)
      dispatchAtt({ type: 'remove', id: item.id })
    }
    let file: File
    let compressed = false
    try {
      // 不再按 2 MB 拦截：大文件分片上传，单文件上限由服务端 agent.workspace.upload_max 校验（ADR-481）
      const out = await prepareUpload(raw, { maxBytes: ATTACHMENT_PREPARE_MAX_BYTES })
      file = out.file
      compressed = out.compressed
    } catch (e) {
      drop()
      const key =
        e instanceof UploadPrepareError && e.reason === 'tooLargeAfterCompress'
          ? 'assistantAttachments.tooLargeAfterCompress'
          : 'assistantAttachments.tooLarge'
      void message.error(t(key, { name: raw.name }))
      return
    }
    if (compressed) void message.info(t('assistantAttachments.compressed', { name: raw.name }))
    const image = isImageFile(file.name, file.type)
    // 小文件读出 base64（一次性上传与缩略图）；大文件不整读进内存
    let b64: string | undefined
    if (!attachmentNeedsChunked(file.size)) {
      try {
        b64 = bytesToBase64(new Uint8Array(await file.arrayBuffer()))
      } catch {
        drop()
        return
      }
    }
    dispatchAtt({
      type: 'prepared',
      id: item.id,
      name: file.name,
      size: file.size,
      kind: image ? 'image' : 'file',
      previewUrl: b64 === undefined ? undefined : thumbnailDataUrl(file.name, file.type, b64),
    })
    try {
      const out = await uploadComposerAttachment(client, file, {
        ...idem(),
        contentBase64: b64,
        resume: localUploadResumeStore(),
      })
      dispatchAtt({ type: 'uploaded', id: item.id, path: out.path, name: out.path.split('/').pop() || file.name })
      void qc.invalidateQueries({ queryKey: FILES_KEY })
    } catch (e) {
      dispatchAtt({ type: 'failed', id: item.id })
      void message.error(`${t('assistantWorkbench.composer.uploadFailed')}：${errorText(t, e)}`)
    }
  }
  const uploadFiles = (files: readonly File[]) => {
    if (files.length === 0) return
    if (!canUpload) {
      setUploadHint(true)
      return
    }
    // 先按用户选择顺序插入占位卡片，再异步准备 / 上传：卡片顺序不随压缩或上传完成先后变化。
    for (const raw of files) {
      attachmentSeq += 1
      const item: ComposerAttachment = {
        id: `att-${attachmentSeq}`,
        name: raw.name,
        size: raw.size,
        kind: isImageFile(raw.name, raw.type) ? 'image' : 'file',
        status: 'uploading',
      }
      const added = addAttachment(attRef.current, item)
      if (added.full) {
        void message.info(t('assistantAttachments.full', { max: MESSAGE_ATTACHMENTS_MAX }))
        break
      }
      attRef.current = added.list
      dispatchAtt({ type: 'add', item })
      onEdit()
      void uploadOne(raw, item)
    }
  }
  const addRef = (r: ChatRef) => {
    if (refs.length >= CHAT_REFS_MAX) void message.info(t('assistantWorkbench.mention.full', { max: CHAT_REFS_MAX }))
    setRefs((prev) => withRef(prev, r))
    onEdit()
  }
  // 选中引用 / 应用后把光标放回改写后的位置：用 layout effect 在提交后立即设置，不用 rAF
  // （rAF 在机器繁忙时可能晚于用户的下一次按键，把光标拉回旧位置，第八轮审计复走查发现）
  const pendingCaret = useRef<number | undefined>(undefined)
  useLayoutEffect(() => {
    const caret = pendingCaret.current
    if (caret === undefined) return
    pendingCaret.current = undefined
    const el = inputRef.current?.resizableTextArea?.textArea
    el?.focus()
    el?.setSelectionRange(caret, caret)
  })
  const focusAt = (caret: number) => {
    pendingCaret.current = caret
  }
  /** 应用按钮：选中的应用作为标签（ADR-346，取代 ADR-222 的「应用名」文字）。 */
  const pickApp = (a: AppItemV2) => {
    addRef({ type: 'app', app: a.key, label: a.name })
    setPicker({ open: false })
    focusAt(inputRef.current?.resizableTextArea?.textArea?.selectionStart ?? text.length)
  }
  const pickRef = (opt: RefOption) => {
    if (!trig) return
    const out = applyRefPick(text, trig, opt)
    setText(out.text)
    setTrig(undefined)
    if (opt.ref) addRef(opt.ref)
    else onEdit()
    focusAt(out.caret)
  }
  const length = [...text].length
  const hero = variant === 'hero'
  const computerHint = computerOff && (uploadHint || needsComputer(text))
  const showAttach = canUpload || computerOff
  return (
    <div data-zk="assistant-composer" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      <FailureAlert composer={composer} />
      {header}
      {computerHint && (
        <div
          role="status"
          data-zk="assistant-computer-hint"
          style={{
            display: 'flex',
            gap: tokens.space[2],
            alignItems: 'baseline',
            fontSize: tokens.font.size.xs,
            lineHeight: `${tokens.font.lineHeight.xs}px`,
            color: cssVar('color.textSecondary'),
            paddingInline: tokens.space[2],
          }}
        >
          <InfoCircleOutlined aria-hidden="true" style={{ color: cssVar('color.info') }} />
          <span>
            {uploadHint
              ? t('assistantWorkbench.aiwork.computer.offUpload')
              : t('assistantWorkbench.aiwork.computer.off')}
          </span>
        </div>
      )}
      <div className="zk-ref-anchor">
        {trig && (
          <RefPicker
            trigger={trig}
            apps={apps ?? []}
            handle={pickerHandle}
            filesOff={computerOff && !canUpload}
            onPick={pickRef}
            onClose={() => setTrig(undefined)}
          />
        )}
        {/* 拖拽文件到输入区即添加附件（ADR-431） */}
        {/* biome-ignore lint/a11y/noStaticElementInteractions: 拖放只是鼠标的快捷方式，键盘与读屏用户用附件按钮 */}
        <div
          className="zk-ai-composer"
          data-variant={variant}
          data-dragging={dragging}
          onDragOver={(e) => {
            if (!showAttach || !e.dataTransfer.types.includes('Files')) return
            e.preventDefault()
            setDragging(true)
          }}
          onDragLeave={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDragging(false)
          }}
          onDrop={(e) => {
            if (!showAttach || e.dataTransfer.files.length === 0) return
            e.preventDefault()
            setDragging(false)
            uploadFiles(Array.from(e.dataTransfer.files))
          }}
        >
          <ComposerAttachmentCards items={attachments} seesImages={seesImages} onRemove={removeAttachment} />
          <RefChips refs={refs} onRemove={(i) => setRefs((prev) => prev.filter((_, j) => j !== i))} />
          <Input.TextArea
            ref={inputRef}
            data-zk="assistant-input"
            aria-label={t('assistantWorkbench.composer.label')}
            variant="borderless"
            value={text}
            autoSize={hero ? { minRows: 3, maxRows: 10 } : { minRows: 1, maxRows: 8 }}
            placeholder={
              hero && !touch
                ? t('assistantWorkbench.aiwork.composer.heroPlaceholder')
                : touch
                  ? t('assistantStream.placeholderTouch')
                  : t('assistantStream.placeholder')
            }
            onFocus={() => setFocused(true)}
            onPaste={(e) => {
              // 粘贴截图 / 文件：作为附件上传，不进正文（ADR-431）
              const files = Array.from(e.clipboardData.files ?? [])
              if (files.length > 0 && showAttach) {
                e.preventDefault()
                uploadFiles(files)
                return
              }
              setPastedFrom(pastedFromFor(e.clipboardData))
            }}
            onBlur={() => {
              setTrig(undefined)
              setFocused(false)
            }}
            aria-expanded={trig !== undefined}
            aria-controls={trig ? 'assistant-ref-listbox' : undefined}
            onChange={(e) => {
              const next = e.target.value
              setText(next)
              setPastedFrom((prev) => pastedFromAfterInput(prev, next))
              setUploadHint(false)
              onEdit()
              setTrig(refTrigger(next, e.target.selectionStart ?? next.length))
            }}
            onKeyDown={(e) => {
              if (e.key === 'Escape' && picker.open) {
                setPicker({ open: false })
                return
              }
              if (e.nativeEvent.isComposing) return
              if (trig && pickerHandle.current?.handleKey(e.key)) {
                e.preventDefault()
                return
              }
              // 停止生成（ADR-324）：输入框为空、没有弹层时 Esc 停止
              if (e.key === 'Escape' && stop?.running && !stop.waiting && text === '' && !trig) {
                e.preventDefault()
                stop.stop()
                return
              }
              if (e.key === 'Backspace' && text === '' && refs.length > 0) {
                setRefs((prev) => prev.slice(0, -1))
                return
              }
              if (touch) return
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault()
                void submit()
              }
            }}
          />
          <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[1] }}>
            {apps && apps.length > 0 && (
              <Popover
                trigger="click"
                placement="topLeft"
                arrow={false}
                open={picker.open}
                onOpenChange={(o) => setPicker(o ? { open: true } : { open: false })}
                content={<AppPicker apps={apps} onPick={pickApp} />}
              >
                <Button
                  type="text"
                  size="small"
                  icon={<AppstoreAddOutlined />}
                  data-action="assistant-apps"
                  aria-haspopup="listbox"
                  aria-expanded={picker.open}
                  style={{ color: cssVar('color.textSecondary') }}
                >
                  {t('assistantWorkbench.aiwork.composer.apps')}
                </Button>
              </Popover>
            )}
            {showAttach && (
              <>
                <input
                  ref={fileRef}
                  type="file"
                  hidden
                  multiple
                  data-zk="assistant-upload-input"
                  onChange={(e) => {
                    const files = Array.from(e.target.files ?? [])
                    e.target.value = ''
                    uploadFiles(files)
                  }}
                />
                <Button
                  type="text"
                  size="small"
                  icon={<PaperClipOutlined />}
                  data-action="assistant-upload"
                  aria-label={t('assistantWorkbench.aiwork.composer.attach')}
                  title={t('assistantWorkbench.aiwork.composer.attach')}
                  onClick={() => {
                    if (!canUpload) {
                      setUploadHint(true)
                      return
                    }
                    fileRef.current?.click()
                  }}
                  style={{ color: cssVar('color.textSecondary') }}
                />
              </>
            )}
            {tools}
            <span style={{ flex: 1 }} />
            {/* 快捷键提示只在桌面聚焦且未输入时显示（修 P15：不再塞进占位符） */}
            {!touch && !hero && focused && text === '' && (
              <span data-zk="assistant-keyhint" className="zk-stream-keyhint">
                {t('assistantStream.keyHint')}
              </span>
            )}
            {length > MAX_MESSAGE_LENGTH * 0.8 && (
              <span
                data-zk="assistant-count"
                style={{
                  fontSize: tokens.font.size.xs,
                  fontVariantNumeric: 'tabular-nums',
                  color: length > MAX_MESSAGE_LENGTH ? cssVar('color.error') : cssVar('color.textTertiary'),
                }}
              >
                {length}/{MAX_MESSAGE_LENGTH}
              </span>
            )}
            {(!stopShown || canSend) && (
              <Button
                type="primary"
                shape="circle"
                icon={<ArrowUpOutlined />}
                className="zk-stream-send"
                data-action="assistant-send"
                data-empty={!canSend}
                loading={sending}
                disabled={!sending && !canSend && composer.status !== 'invalid'}
                aria-label={sending ? t('assistantWorkbench.composer.sending') : t('assistantWorkbench.composer.send')}
                title={t('assistantWorkbench.composer.send')}
                onClick={() => void submit()}
              />
            )}
            {stopShown && stop && (
              <Button
                type="primary"
                shape="circle"
                icon={<span className="zk-stream-stop-square" aria-hidden="true" />}
                className="zk-stream-stop"
                data-action="assistant-stop"
                loading={stop.stopping}
                aria-label={stop.stopping ? t('assistantStream.stopping') : t('assistantStream.stop')}
                title={stop.waiting ? t('assistantStream.stopWaitingTitle') : t('assistantStream.stopTitle')}
                onClick={stop.stop}
              />
            )}
          </div>
        </div>
      </div>
      {composer.status === 'invalid' && (
        <div
          role="alert"
          data-zk="assistant-input-error"
          style={{ color: cssVar('color.error'), fontSize: tokens.font.size.xs }}
        >
          {composer.reason === 'tooLong'
            ? t('assistantWorkbench.composer.tooLong')
            : t('assistantWorkbench.composer.required')}
        </div>
      )}
    </div>
  )
}
