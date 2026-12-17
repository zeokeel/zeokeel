import type { CSSProperties, HTMLAttributes, ReactNode } from 'react'
import {
  px,
  STATUS_COLORS,
  type StatusColor,
  type StatusColorOptions,
  type StatusTone,
  statusColor,
  tokens,
  toneColor,
} from '../theme/index.ts'

export interface StatusTagProps
  extends StatusColorOptions,
    Omit<HTMLAttributes<HTMLSpanElement>, 'color' | 'children'> {
  /** 枚举值（用于按状态机自动配色）；给出 tone 或 color 时可省略。 */
  value?: string
  /** 显示文字（枚举的显示名）；省略时显示 children，再省略显示 value。 */
  label?: ReactNode
  children?: ReactNode
  /** 语义色调：成功 / 进行中 / 警告 / 失败 / 中性 / 强调（平台界面的状态一律用它）。 */
  tone?: StatusTone
  /** 直接指定颜色名（优先于 tone 与自动规则；DSL x-zeokeel-ui.colors 用）。 */
  color?: StatusColor
  /** 前面带一个状态圆点。 */
  dot?: boolean
  /** 允许覆盖 data-zk（测试与端到端定位用）。 */
  'data-zk'?: string
  [data: `data-${string}`]: string | number | boolean | undefined
}

/** 颜色经 CSS 变量取值（暗色主题替换），回退为浅色值。 */
const statusVar = (name: StatusColor, part: 'fg' | 'bg') =>
  `var(--zk-status-${name}-${part}, ${STATUS_COLORS[name][part]})`

/**
 * 克制配色（ADR-352）：平台界面里 "成功 / 进行中 / 中性" 这类不需要员工注意的状态，用中性底 + 语义色圆点，
 * 避免满屏绿色、蓝色色块；需要注意的 "警告 / 失败" 与 "强调" 仍是彩色底。业务数据（value / color）不受影响。
 */
const QUIET_TONES: ReadonlySet<StatusTone> = new Set(['success', 'processing', 'neutral'])

/** 状态标签（第 12.10.1 节状态色映射）：全平台一个状态一种样子。 */
export function StatusTag({
  value,
  label,
  children,
  tone,
  color,
  colors,
  stateMachine,
  dot,
  style,
  ...rest
}: StatusTagProps) {
  const name = color ?? (tone ? toneColor(tone) : statusColor(value ?? '', { colors, stateMachine }))
  const quiet = color === undefined && tone !== undefined && QUIET_TONES.has(tone)
  const fg = statusVar(name, 'fg')
  const f = tokens.font
  const base: CSSProperties = {
    display: 'inline-flex',
    alignItems: 'center',
    gap: tokens.space[1] + 2,
    height: 22,
    paddingInline: tokens.space[2],
    borderRadius: tokens.radius.tag,
    background: quiet ? statusVar('default', 'bg') : statusVar(name, 'bg'),
    color: quiet ? statusVar('default', 'fg') : fg,
    fontSize: f.size.xs,
    lineHeight: px(f.lineHeight.xs),
    fontWeight: f.weight.medium,
    whiteSpace: 'nowrap',
    verticalAlign: 'middle',
  }
  return (
    <span
      data-zk="status"
      data-color={name}
      data-tone={tone}
      data-variant={quiet ? 'quiet' : undefined}
      {...rest}
      style={style ? { ...base, ...style } : base}
    >
      {(dot || quiet) && (
        <span aria-hidden="true" style={{ width: 6, height: 6, borderRadius: '50%', background: fg, flex: 'none' }} />
      )}
      {label ?? children ?? value}
    </span>
  )
}
