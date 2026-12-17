import type { ReactNode } from 'react'
import { cssVar } from '../theme/cssVars.ts'
import { px } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'

export interface FormFieldProps {
  label?: ReactNode
  required?: boolean
  error?: ReactNode
  hint?: ReactNode
  htmlFor?: string
  children: ReactNode
}

/** 表单字段行：标签在上、行内错误（role=alert）或说明在下；统一用设计 token（平台管理各表单共用）。 */
export function FormField({ label, required, error, hint, htmlFor, children }: FormFieldProps) {
  const labelStyle = {
    fontSize: tokens.font.size.base,
    lineHeight: px(tokens.font.lineHeight.base),
    color: cssVar('color.text'),
    fontWeight: tokens.font.weight.medium,
  } as const
  const mark = required ? (
    <span aria-hidden="true" style={{ color: cssVar('color.error'), marginInlineStart: tokens.space[1] }}>
      *
    </span>
  ) : null
  return (
    <div data-zk="form-field" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1], width: '100%' }}>
      {label &&
        (htmlFor ? (
          <label htmlFor={htmlFor} style={labelStyle}>
            {label}
            {mark}
          </label>
        ) : (
          <span style={labelStyle}>
            {label}
            {mark}
          </span>
        ))}
      {children}
      {error ? (
        <div
          role="alert"
          data-zk="field-error"
          style={{
            color: cssVar('color.error'),
            fontSize: tokens.font.size.xs,
            lineHeight: px(tokens.font.lineHeight.xs),
          }}
        >
          {error}
        </div>
      ) : hint ? (
        <div
          data-zk="field-hint"
          style={{
            color: cssVar('color.textTertiary'),
            fontSize: tokens.font.size.xs,
            lineHeight: px(tokens.font.lineHeight.xs),
          }}
        >
          {hint}
        </div>
      ) : null}
    </div>
  )
}
