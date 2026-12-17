import { type CSSProperties, type ReactNode, useEffect, useRef, useState } from 'react'
import { copyText } from '../clipboard.ts'
import { cssVar } from '../theme/cssVars.ts'
import { px } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'

// 统一的复制按钮（ADR-334 等）：代码块 / 图表、回答操作栏、崩溃诊断页与各端地址复制共用。
// 轻量内联 SVG 图标：长回答里可能有上百个代码块，避免每块渲染图标组件；成功 / 失败反馈由组件内部状态驱动。

export type CopyButtonVariant = 'icon' | 'text'

export interface CopyButtonProps {
  /** 要复制的文本；传函数时在点击时求值（例如崩溃诊断信息包含点击时刻）。 */
  text: string | (() => string)
  /** 无障碍名称与悬停提示；也是 text 变体未传 children 时的默认文案。 */
  label: string
  /** data-action 属性（测试与埋点用）。 */
  action?: string
  /**
   * 外观：icon（默认）为透明图标按钮，成功后切换为勾选图标并可显示 copiedLabel；
   * text 为链接色文字按钮，成功后显示 copiedLabel（缺省保持 children / label）。
   */
  variant?: CopyButtonVariant
  /** 复制成功后显示的文案；不传则 icon 变体只切换图标、text 变体保持原文案。 */
  copiedLabel?: string
  /** 复制失败时显示的文案；不传则按钮外观不变（onCopied 仍会收到 false）。 */
  failedLabel?: string
  /** 复制结果回调（成功 true / 失败 false）；用于外部状态提示（如 CrashView 的 role="status"）。 */
  onCopied?: (ok: boolean) => void
  /** 复制后恢复空闲的毫秒数，缺省 1500；<=0 表示不自动恢复（由外部控制提示）。 */
  resetMs?: number
  className?: string
  style?: CSSProperties
  disabled?: boolean
  /** 自定义按钮文案（如 text 变体的 "复制诊断信息"）；不传时 text 变体显示 label，icon 变体仅显示图标。 */
  children?: ReactNode
}

type CopyState = 'idle' | 'copied' | 'failed'

// 轻量内联图标：默认 1em，随按钮字号
const COPY_ICON = (
  <svg
    width="1em"
    height="1em"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    strokeWidth={2}
    strokeLinecap="round"
    strokeLinejoin="round"
    aria-hidden="true"
  >
    <rect x="9" y="9" width="12" height="12" rx="2" />
    <path d="M5 15V5a2 2 0 0 1 2-2h10" />
  </svg>
)
const CHECK_ICON = (
  <svg
    width="1em"
    height="1em"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    strokeWidth={2}
    strokeLinecap="round"
    strokeLinejoin="round"
    aria-hidden="true"
  >
    <path d="M5 12l5 5L20 7" />
  </svg>
)

/** CopyButton：复制文本并在按钮上给出短暂反馈（复制 / 已复制 / 复制失败）。 */
export function CopyButton({
  text,
  label,
  action,
  variant = 'icon',
  copiedLabel,
  failedLabel,
  onCopied,
  resetMs = 1500,
  className,
  style,
  disabled,
  children,
}: CopyButtonProps) {
  const [state, setState] = useState<CopyState>('idle')
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(
    () => () => {
      if (timer.current !== undefined) clearTimeout(timer.current)
    },
    [],
  )
  const copied = state === 'copied'
  const failed = state === 'failed'
  const onCopy = () => {
    if (disabled) return
    const value = typeof text === 'function' ? text() : text
    void copyText(value).then((ok) => {
      setState(ok ? 'copied' : 'failed')
      onCopied?.(ok)
      if (timer.current !== undefined) clearTimeout(timer.current)
      if (resetMs > 0) {
        timer.current = setTimeout(() => setState('idle'), resetMs)
      }
    })
  }

  const baseStyle: CSSProperties =
    variant === 'text'
      ? {
          display: 'inline-flex',
          alignItems: 'center',
          justifyContent: 'center',
          gap: tokens.space[1],
          minHeight: 32,
          padding: `0 ${px(tokens.space[1])}`,
          border: 0,
          borderRadius: tokens.radius.control,
          background: 'transparent',
          color: cssVar('color.primary'),
          cursor: disabled ? 'default' : 'pointer',
          font: 'inherit',
          fontSize: tokens.font.size.base,
        }
      : {
          display: 'inline-flex',
          alignItems: 'center',
          justifyContent: 'center',
          gap: tokens.space[1],
          minWidth: 32,
          minHeight: 32,
          padding: `0 ${px(tokens.space[1])}`,
          border: 0,
          borderRadius: tokens.radius.tag,
          background: 'transparent',
          color: cssVar('color.textSecondary'),
          cursor: disabled ? 'default' : 'pointer',
          font: 'inherit',
        }
  const merged: CSSProperties = { ...baseStyle, ...(disabled ? { opacity: 0.5 } : {}), ...style }
  if (variant === 'icon' && copied) merged.color = cssVar('color.success')
  if (variant === 'text') {
    if (copied && copiedLabel) merged.color = cssVar('color.success')
    else if (failed && failedLabel) merged.color = cssVar('color.error')
  }

  const textContent = copied && copiedLabel ? copiedLabel : failed && failedLabel ? failedLabel : (children ?? label)
  const accessibleLabel = copied && copiedLabel ? copiedLabel : failed && failedLabel ? failedLabel : label

  return (
    <button
      type="button"
      {...(action ? { 'data-action': action } : {})}
      aria-label={accessibleLabel}
      title={accessibleLabel}
      onClick={onCopy}
      disabled={disabled}
      className={className}
      style={merged}
    >
      {variant === 'icon' ? (
        <>
          {copied ? CHECK_ICON : COPY_ICON}
          {copied && copiedLabel && (
            <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.success') }}>{copiedLabel}</span>
          )}
          {failed && failedLabel && (
            <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.error') }}>{failedLabel}</span>
          )}
        </>
      ) : (
        textContent
      )}
    </button>
  )
}
