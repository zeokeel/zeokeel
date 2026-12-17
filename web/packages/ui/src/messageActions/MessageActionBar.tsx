import {
  ClockCircleOutlined,
  DislikeFilled,
  DislikeOutlined,
  EditOutlined,
  LikeFilled,
  LikeOutlined,
  ReloadOutlined,
  StepForwardOutlined,
} from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { type CSSProperties, type ReactNode, useEffect, useRef, useState } from 'react'
import { CopyButton } from '../components/CopyButton.tsx'
import { cssVar } from '../theme/cssVars.ts'
import { hairline, px } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'
import { formatDuration, formatSpan } from './format.ts'

// 回答操作栏与员工消息操作（第 21.3.4.5 节，ADR-331、332）：纯展示组件，桌面工作台、"问助理" 抽屉与手机端共用。

export type Rating = 'up' | 'down'
export type RatingReason = 'inaccurate' | 'incomplete' | 'verbose' | 'unsafe' | 'other'
const REASONS: readonly RatingReason[] = ['inaccurate', 'incomplete', 'verbose', 'unsafe', 'other']
const COMMENT_MAX = 500

export interface MessageTiming {
  startedAt?: string
  endedAt?: string
  ms?: number
}

const sp = tokens.space

const iconBtn = (active = false): CSSProperties => ({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: sp[1],
  // 点击目标至少 32×32（第八轮审计：28×28）
  minWidth: 32,
  height: 32,
  padding: `0 ${px(sp[1])}`,
  border: 0,
  borderRadius: tokens.radius.control,
  background: 'transparent',
  color: active ? cssVar('color.primary') : cssVar('color.textTertiary'),
  cursor: 'pointer',
  font: 'inherit',
  fontSize: tokens.font.size.base,
})

function IconButton({
  action,
  label,
  onClick,
  pressed,
  children,
  disabled,
}: {
  action: string
  label: string
  onClick: () => void
  pressed?: boolean
  children: ReactNode
  disabled?: boolean
}) {
  return (
    <button
      type="button"
      className="zk-msg-btn"
      data-action={action}
      aria-label={label}
      title={label}
      onClick={onClick}
      disabled={disabled}
      {...(pressed !== undefined ? { 'aria-pressed': pressed } : {})}
      style={iconBtn(pressed)}
    >
      {children}
    </button>
  )
}

export interface MessageActionBarProps {
  /** 复制的内容（回答的 Markdown 原文）。 */
  copyText: string
  /** 当前评价；undefined 为未评价。 */
  rating?: Rating | undefined
  /** 评价：none 为取消。点 "踩" 时先记 down，再在面板中补充原因与说明。 */
  onRate?: ((rating: Rating | 'none', detail?: { reason?: RatingReason; comment?: string }) => unknown) | undefined
  /** 重新生成（只对最后一轮提供）。 */
  onRegenerate?: (() => void) | undefined
  regenerating?: boolean
  timing?: MessageTiming | undefined
  /** 停止后 "继续"：从停下的地方接着做（只对最后一轮提供，ADR-367）。 */
  onContinue?: (() => void) | undefined
}

/** 每个已结束任务最后一段回复下方的一行弱化图标栏：复制 · 重新生成 · 赞 · 踩 · 用时（悬停看完整时间）。 */
export function MessageActionBar({
  copyText,
  rating,
  onRate,
  onRegenerate,
  regenerating,
  timing,
  onContinue,
}: MessageActionBarProps) {
  const { t } = useTranslation()
  const [panel, setPanel] = useState<'closed' | 'open' | 'thanks'>('closed')
  useEffect(() => {
    if (panel !== 'thanks') return
    const timer = setTimeout(() => setPanel('closed'), 2000)
    return () => clearTimeout(timer)
  }, [panel])
  const rate = (r: Rating) => {
    if (!onRate) return
    if (rating === r) {
      setPanel('closed')
      void onRate('none')
      return
    }
    void onRate(r)
    setPanel(r === 'down' ? 'open' : 'thanks')
  }
  const dur = timing?.ms !== undefined ? formatDuration(timing.ms) : undefined
  const span = timing?.startedAt ? formatSpan(timing.startedAt, timing.endedAt) : undefined
  const spanTitle = span?.start
    ? span.end
      ? t('zk.messageActions.span', { start: span.start, end: span.end })
      : t('zk.messageActions.started', { start: span.start })
    : undefined
  return (
    <div data-zk="message-actions" style={{ display: 'flex', flexDirection: 'column', gap: sp[1] }}>
      <div
        role="toolbar"
        aria-label={t('zk.messageActions.toolbar')}
        style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 2, marginInlineStart: -6 }}
      >
        {onContinue && (
          <button
            type="button"
            className="zk-msg-btn"
            data-action="msg-continue"
            title={t('zk.messageActions.continueTitle')}
            onClick={onContinue}
            style={{ ...iconBtn(true), paddingInline: sp[2], marginInlineEnd: sp[1] }}
          >
            <StepForwardOutlined />
            <span style={{ fontSize: tokens.font.size.xs + 1 }}>{t('zk.messageActions.continue')}</span>
          </button>
        )}
        {copyText.trim() !== '' && (
          <CopyButton
            action="msg-copy"
            label={t('zk.messageActions.copy')}
            text={copyText}
            copiedLabel={t('zk.markdown.copied')}
            className="zk-msg-btn"
            style={iconBtn()}
          />
        )}
        {onRegenerate && (
          <IconButton
            action="msg-regenerate"
            label={t('zk.messageActions.regenerate')}
            onClick={onRegenerate}
            {...(regenerating ? { disabled: true } : {})}
          >
            <ReloadOutlined spin={!!regenerating} />
          </IconButton>
        )}
        {onRate && (
          <>
            <IconButton
              action="msg-up"
              label={t('zk.messageActions.up')}
              pressed={rating === 'up'}
              onClick={() => rate('up')}
            >
              {rating === 'up' ? <LikeFilled /> : <LikeOutlined />}
            </IconButton>
            <IconButton
              action="msg-down"
              label={t('zk.messageActions.down')}
              pressed={rating === 'down'}
              onClick={() => rate('down')}
            >
              {rating === 'down' ? <DislikeFilled /> : <DislikeOutlined />}
            </IconButton>
          </>
        )}
        {dur && (
          <span
            data-zk="msg-duration"
            title={spanTitle}
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              gap: sp[1],
              marginInlineStart: sp[1],
              fontSize: tokens.font.size.xs,
              color: cssVar('color.textTertiary'),
              cursor: 'default',
            }}
          >
            <ClockCircleOutlined />
            {t(`zk.messageActions.duration.${dur.key}`, dur)}
          </span>
        )}
        {panel === 'thanks' && (
          <span
            data-zk="msg-feedback-thanks"
            role="status"
            style={{ marginInlineStart: sp[2], fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}
          >
            {t('zk.messageActions.thanks')}
          </span>
        )}
      </div>
      {panel === 'open' && onRate && (
        <DownvotePanel
          onClose={() => setPanel('closed')}
          onSubmit={async (detail) => {
            await onRate('down', detail)
            setPanel('thanks')
          }}
        />
      )}
    </div>
  )
}

function DownvotePanel({
  onClose,
  onSubmit,
}: {
  onClose: () => void
  onSubmit: (d: { reason?: RatingReason; comment?: string }) => Promise<void>
}) {
  const { t } = useTranslation()
  const [reason, setReason] = useState<RatingReason | undefined>()
  const [comment, setComment] = useState('')
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const submit = async () => {
    setBusy(true)
    setFailed(false)
    try {
      await onSubmit({ ...(reason ? { reason } : {}), ...(comment.trim() ? { comment: comment.trim() } : {}) })
    } catch {
      setFailed(true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div
      data-zk="msg-downvote"
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: sp[2],
        maxWidth: 520,
        padding: px(sp[3]),
        border: hairline(),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
      }}
    >
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: sp[2] }}>
        <strong style={{ fontSize: tokens.font.size.base, fontWeight: tokens.font.weight.semibold }}>
          {t('zk.messageActions.downTitle')}
        </strong>
        <button
          type="button"
          data-action="msg-downvote-close"
          aria-label={t('zk.messageActions.close')}
          onClick={onClose}
          style={{ ...iconBtn(), minWidth: 24, height: 24 }}
        >
          ×
        </button>
      </div>
      <div
        role="radiogroup"
        aria-label={t('zk.messageActions.downTitle')}
        style={{ display: 'flex', flexWrap: 'wrap', gap: sp[2] }}
      >
        {REASONS.map((r) => (
          // biome-ignore lint/a11y/useSemanticElements: 胶囊样式的单选，role=radio 足够表达
          <button
            key={r}
            type="button"
            role="radio"
            aria-checked={reason === r}
            data-reason={r}
            onClick={() => setReason(reason === r ? undefined : r)}
            style={{
              padding: `${px(sp[1])} ${px(sp[3])}`,
              borderRadius: 999,
              border: hairline(reason === r ? cssVar('color.primary') : cssVar('color.border')),
              background: reason === r ? cssVar('color.primaryBgSubtle') : 'transparent',
              color: reason === r ? cssVar('color.primary') : cssVar('color.textSecondary'),
              cursor: 'pointer',
              font: 'inherit',
              fontSize: tokens.font.size.xs + 1,
            }}
          >
            {t(`zk.messageActions.reasons.${r}`)}
          </button>
        ))}
      </div>
      <textarea
        data-zk="msg-downvote-comment"
        value={comment}
        maxLength={COMMENT_MAX}
        rows={2}
        placeholder={t('zk.messageActions.commentPlaceholder')}
        aria-label={t('zk.messageActions.commentPlaceholder')}
        onChange={(e) => setComment(e.target.value)}
        style={{
          width: '100%',
          boxSizing: 'border-box',
          resize: 'vertical',
          padding: `${px(sp[1])} ${px(sp[2])}`,
          borderRadius: tokens.radius.control,
          border: hairline(cssVar('color.border')),
          background: cssVar('color.bgContainer'),
          color: cssVar('color.text'),
          font: 'inherit',
          fontSize: tokens.font.size.base,
        }}
      />
      {failed && (
        <span role="alert" style={{ fontSize: tokens.font.size.xs, color: cssVar('color.error') }}>
          {t('zk.messageActions.failed')}
        </span>
      )}
      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: sp[2] }}>
        <button type="button" data-action="msg-downvote-skip" onClick={onClose} style={textBtn(false)}>
          {t('zk.messageActions.skip')}
        </button>
        <button
          type="button"
          data-action="msg-downvote-submit"
          disabled={busy}
          onClick={() => void submit()}
          style={textBtn(true)}
        >
          {t('zk.messageActions.submit')}
        </button>
      </div>
    </div>
  )
}

const textBtn = (primary: boolean): CSSProperties => ({
  height: 28,
  padding: `0 ${px(sp[3])}`,
  borderRadius: tokens.radius.control,
  border: primary ? 0 : hairline(cssVar('color.border')),
  background: primary ? cssVar('color.primary') : 'transparent',
  color: primary ? cssVar('color.textOnPrimary') : cssVar('color.text'),
  cursor: 'pointer',
  font: 'inherit',
  fontSize: tokens.font.size.base,
})

/** 员工消息的操作：复制、编辑（悬停显示；触屏常显，样式见 globalCss 的 .zk-msg-hover）。 */
export function UserMessageActions({ text, onEdit }: { text: string; onEdit?: (() => void) | undefined }) {
  const { t } = useTranslation()
  return (
    <div className="zk-msg-hover" data-zk="user-message-actions" style={{ display: 'flex', gap: 2 }}>
      <CopyButton
        action="msg-user-copy"
        label={t('zk.messageActions.copyMessage')}
        text={text}
        className="zk-msg-btn"
        style={iconBtn()}
      />
      {onEdit && (
        <IconButton action="msg-edit" label={t('zk.messageActions.edit')} onClick={onEdit}>
          <EditOutlined />
        </IconButton>
      )}
    </div>
  )
}

/** 编辑员工消息后重发：原位输入框 + 提示 + 取消 / 发送。onSubmit 返回 false 时保持编辑状态（错误由调用方提示）。 */
export function MessageEditor({
  initial,
  onCancel,
  onSubmit,
  maxLength = 4000,
}: {
  initial: string
  onCancel: () => void
  onSubmit: (text: string) => Promise<boolean>
  maxLength?: number
}) {
  const { t } = useTranslation()
  const [text, setText] = useState(initial)
  const [busy, setBusy] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  // 打开时整块滚入视野（对话区会自动贴底，长消息的编辑框可能落在可视区外）
  // 注意用语句体：新版浏览器的 scrollIntoView 返回 Promise，不能作为 effect 的返回值（会被当成清理函数调用）
  useEffect(() => {
    box.current?.scrollIntoView?.({ block: 'nearest' })
  }, [])
  const trimmed = text.trim()
  const send = async () => {
    if (!trimmed || busy) return
    setBusy(true)
    try {
      await onSubmit(trimmed)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div
      ref={box}
      data-zk="msg-editor"
      style={{
        alignSelf: 'stretch',
        display: 'flex',
        flexDirection: 'column',
        gap: sp[2],
        padding: px(sp[3]),
        borderRadius: tokens.radius.panel,
        border: hairline(cssVar('color.primary')),
        background: cssVar('color.bgContainer'),
      }}
    >
      <textarea
        // biome-ignore lint/a11y/noAutofocus: 点 "编辑" 后直接修改
        autoFocus
        value={text}
        maxLength={maxLength}
        rows={Math.min(8, Math.max(2, text.split('\n').length))}
        aria-label={t('zk.messageActions.edit')}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Escape') onCancel()
          if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault()
            void send()
          }
        }}
        style={{
          width: '100%',
          boxSizing: 'border-box',
          resize: 'vertical',
          border: 0,
          outline: 'none',
          background: 'transparent',
          color: cssVar('color.text'),
          font: 'inherit',
          fontSize: tokens.font.size.md - 1,
          lineHeight: 1.75,
        }}
      />
      <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
        {t('zk.messageActions.editHint')}
      </span>
      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: sp[2] }}>
        <button type="button" data-action="msg-edit-cancel" onClick={onCancel} style={textBtn(false)}>
          {t('zk.messageActions.cancel')}
        </button>
        <button
          type="button"
          data-action="msg-edit-send"
          disabled={!trimmed || busy}
          onClick={() => void send()}
          style={{ ...textBtn(true), opacity: !trimmed || busy ? 0.5 : 1 }}
        >
          {t('zk.messageActions.send')}
        </button>
      </div>
    </div>
  )
}
