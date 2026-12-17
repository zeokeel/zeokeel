import { STATUS_COLORS, type StatusColor } from './tokens.ts'

/** 状态机的最小形状（DSL spec.stateMachine，第 5.5.7 节）。 */
export interface StateMachineShape {
  initial?: string
  transitions?: ReadonlyArray<{ from?: readonly string[]; to: string }>
}

export interface StatusColorOptions {
  /** 字段的 x-zeokeel-ui.colors：枚举值 → 颜色名。 */
  colors?: Readonly<Record<string, StatusColor>>
  stateMachine?: StateMachineShape
}

const GREEN = /won|done|approved|closed|completed/i
const RED = /lost|rejected|cancelled/i

/**
 * 终态：没有以它为显式起点（from 中列出）的流转。from: ["*"] 的通配流转（如 "任何阶段都可输单"）不计入，
 * 否则含通配流转的状态机没有终态。
 */
function isTerminal(sm: StateMachineShape, s: string): boolean {
  return !(sm.transitions ?? []).some((t) => (t.from ?? []).includes(s))
}

/**
 * StatusTag 配色（第 12.10.1 节）：x-zeokeel-ui.colors 指定时优先（只接受六种颜色名）；
 * 否则按状态机位置：initial → default；终态名含 won|done|approved|closed|completed → green、
 * 含 lost|rejected|cancelled → red；其余 → blue。没有状态机时为 default。
 */
export function statusColor(value: string, opts: StatusColorOptions = {}): StatusColor {
  const given = opts.colors?.[value]
  if (given && Object.hasOwn(STATUS_COLORS, given)) return given
  const sm = opts.stateMachine
  if (!sm) return 'default'
  if (sm.initial === value) return 'default'
  if (isTerminal(sm, value)) {
    if (GREEN.test(value)) return 'green'
    if (RED.test(value)) return 'red'
  }
  return 'blue'
}

/**
 * 状态的语义色调（第 12.10.1 节）：平台界面中的状态标签一律按语义选色，不直接用 antd 预设色。
 * success 成功 / 已完成 / 已上线，processing 进行中 / 已启用的一般状态，warning 警告 / 待处理，
 * error 失败 / 驳回 / 已撤销，neutral 中性 / 未开始 / 已停用，accent 强调（委托、关联等标记）。
 */
export const STATUS_TONES = ['success', 'processing', 'warning', 'error', 'neutral', 'accent'] as const
export type StatusTone = (typeof STATUS_TONES)[number]

const TONE_COLOR: Readonly<Record<StatusTone, StatusColor>> = {
  success: 'green',
  processing: 'blue',
  warning: 'orange',
  error: 'red',
  neutral: 'default',
  accent: 'purple',
}

/** 语义色调 → StatusTag 颜色名。 */
export function toneColor(tone: StatusTone): StatusColor {
  return TONE_COLOR[tone]
}

/** 风险等级 → 色调（确认页、迁移计划共用）：低为中性，中为警告，高与严重为失败色。 */
export const RISK_TONE: Readonly<Record<string, StatusTone>> = {
  low: 'neutral',
  medium: 'warning',
  high: 'error',
  critical: 'error',
}

/** 审批实例状态 → 色调（桌面端审批中心与移动端审批详情共用）。 */
export const APPROVAL_STATUS_TONE: Readonly<Record<string, StatusTone>> = {
  running: 'processing',
  approved: 'success',
  approved_failed: 'error',
  rejected: 'error',
  withdrawn: 'neutral',
  suspended: 'warning',
}
