// 定时任务（第 21.13 节，ADR-252～255）页面的纯逻辑：表单 ⇄ 时间规则、间隔选项、校验、状态色调、预设。
import type { Routine, RoutineRunStatus, RoutineSchedule, RoutineScheduleKind } from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

export const ROUTINES_KEY = ['platform.agent.routine.list'] as const
export const routineKey = (id: string) => ['platform.agent.routine.get', id] as const
export const ADMIN_ROUTINES_KEY = ['platform.agent.routine.admin_list'] as const

export interface ScheduleForm {
  kind: RoutineScheduleKind
  time: string
  weekdays: number[]
  monthDay: number
  everyMinutes: number
}

export const SCHEDULE_KINDS: RoutineScheduleKind[] = ['daily', 'workdays', 'weekly', 'monthly', 'interval']

/** 时间规则 → 表单（缺省：每个工作日 09:00）。 */
export function formFromSchedule(s?: RoutineSchedule): ScheduleForm {
  return {
    kind: s?.kind ?? 'workdays',
    time: s?.time ?? '09:00',
    weekdays: s?.weekdays && s.weekdays.length > 0 ? [...s.weekdays] : [1],
    monthDay: s?.monthDay ?? 1,
    everyMinutes: s?.everyMinutes ?? 60,
  }
}

/** 表单 → 时间规则：只带与频率相关的字段。 */
export function scheduleFromForm(f: ScheduleForm): RoutineSchedule {
  switch (f.kind) {
    case 'interval':
      return { kind: 'interval', everyMinutes: f.everyMinutes }
    case 'weekly':
      return { kind: 'weekly', time: f.time, weekdays: [...f.weekdays].sort((a, b) => a - b) }
    case 'monthly':
      return { kind: 'monthly', time: f.time, monthDay: f.monthDay }
    default:
      return { kind: f.kind, time: f.time }
  }
}

const INTERVALS = [1, 5, 10, 15, 20, 30, 60, 120, 180, 240, 360, 480, 720]

/** "每隔一段时间" 的可选值（分钟），不低于最短间隔。 */
export function intervalOptions(minMinutes: number): number[] {
  return INTERVALS.filter((m) => m >= Math.max(1, minMinutes))
}

/** 表单校验，返回出错字段。 */
export function validateRoutineForm(name: string, instruction: string, f: ScheduleForm): string[] {
  const errs: string[] = []
  if (name.trim() === '') errs.push('name')
  if (instruction.trim() === '') errs.push('instruction')
  if (f.kind === 'weekly' && f.weekdays.length === 0) errs.push('weekdays')
  if (f.kind !== 'interval' && !/^\d{1,2}:\d{2}$/.test(f.time)) errs.push('time')
  return errs
}

export type RoutineState = 'active' | 'paused' | 'adminPaused'

export function routineState(r: Pick<Routine, 'enabled' | 'adminPaused'>): RoutineState {
  if (r.adminPaused) return 'adminPaused'
  return r.enabled ? 'active' : 'paused'
}

export function runStatusTone(s: RoutineRunStatus): StatusTone {
  switch (s) {
    case 'done':
      return 'success'
    case 'running':
      return 'processing'
    case 'waiting':
    case 'blocked':
      return 'warning'
    case 'failed':
      return 'error'
    default:
      return 'neutral'
  }
}

export interface RoutinePreset {
  key: 'todo' | 'weekly' | 'monthly'
  schedule: RoutineSchedule
}

/** 空状态的三个预设（文案键 assistantRoutines.presets.<key>.name / instruction）。 */
export const ROUTINE_PRESETS: RoutinePreset[] = [
  { key: 'todo', schedule: { kind: 'workdays', time: '09:00' } },
  { key: 'weekly', schedule: { kind: 'weekly', time: '09:00', weekdays: [1] } },
  { key: 'monthly', schedule: { kind: 'monthly', time: '09:00', monthDay: 1 } },
]
