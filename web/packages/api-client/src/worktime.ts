// 工作日历（platform.calendar.*，ADR-090）与服务时限（<app>.sla.get，ADR-091）。

/** 一段工作时间 ["09:00", "12:00"]。 */
export type WorkSpan = [string, string]

export interface CalendarInfo {
  id: string
  name: string
  title: string
  /** IANA 时区；空串表示跟随服务器时区。 */
  timezone: string
  /** 工作日：1 = 周一 … 7 = 周日。 */
  weekdays: number[]
  hours: WorkSpan[]
  builtin: boolean
  dayCount: number
  updatedAt: string
}

export interface CalendarDay {
  date: string
  /** holiday 放假；workday 调休上班。 */
  kind: 'holiday' | 'workday'
  hours?: WorkSpan[]
  note?: string
}

export interface CalendarListOutput {
  items: CalendarInfo[]
}

export interface CalendarGetOutput extends CalendarInfo {
  days: CalendarDay[]
}

export type SLAStatus = 'pending' | 'running' | 'paused' | 'met' | 'breached' | 'canceled'

/** <app>.sla.get 的一项。 */
export interface SLAItem {
  name: string
  title: string
  status: SLAStatus
  startedAt?: string | null
  dueAt?: string | null
  remainingSeconds?: number
  elapsedSeconds?: number
  targetSeconds?: number
  pausedSeconds?: number
  breachedAt?: string | null
  stoppedAt?: string | null
}

export interface SLAGetOutput {
  items: SLAItem[]
}
