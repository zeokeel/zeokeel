import type { Routine } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  formFromSchedule,
  intervalOptions,
  ROUTINE_PRESETS,
  routineState,
  runStatusTone,
  scheduleFromForm,
  validateRoutineForm,
} from './routines.ts'

const routine = (over: Partial<Routine> = {}): Routine => ({
  id: 'r1',
  name: '每日待办汇总',
  instruction: '汇总我的待办',
  schedule: { kind: 'workdays', time: '09:00' },
  description: '每个工作日 09:00',
  timezone: 'Asia/Shanghai',
  enabled: true,
  adminPaused: false,
  nextRunAt: '2026-12-16T01:00:00Z',
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...over,
})

describe('定时任务表单（第 21.13.4 节）', () => {
  it('表单 ⇄ 时间规则：只提交与频率相关的字段', () => {
    const f = formFromSchedule({ kind: 'weekly', time: '18:30', weekdays: [1, 3] })
    expect(f).toMatchObject({ kind: 'weekly', time: '18:30', weekdays: [1, 3] })
    expect(scheduleFromForm(f)).toEqual({ kind: 'weekly', time: '18:30', weekdays: [1, 3] })
    expect(scheduleFromForm({ ...f, kind: 'monthly', monthDay: 5 })).toEqual({
      kind: 'monthly',
      time: '18:30',
      monthDay: 5,
    })
    expect(scheduleFromForm({ ...f, kind: 'interval', everyMinutes: 30 })).toEqual({
      kind: 'interval',
      everyMinutes: 30,
    })
    expect(scheduleFromForm({ ...f, kind: 'workdays' })).toEqual({ kind: 'workdays', time: '18:30' })
    // 默认：每个工作日 09:00
    expect(scheduleFromForm(formFromSchedule())).toEqual({ kind: 'workdays', time: '09:00' })
  })

  it('间隔选项不低于最短间隔', () => {
    expect(intervalOptions(15)).toEqual([15, 20, 30, 60, 120, 180, 240, 360, 480, 720])
    expect(intervalOptions(60)[0]).toBe(60)
    expect(intervalOptions(1)).toContain(1)
  })

  it('校验：名称、要做的事、每周至少一天', () => {
    expect(validateRoutineForm('', 'x', formFromSchedule())).toContain('name')
    expect(validateRoutineForm('a', ' ', formFromSchedule())).toContain('instruction')
    expect(validateRoutineForm('a', 'b', { ...formFromSchedule(), kind: 'weekly', weekdays: [] })).toContain('weekdays')
    expect(validateRoutineForm('a', 'b', formFromSchedule())).toEqual([])
  })

  it('状态与运行结果色调', () => {
    expect(routineState(routine())).toBe('active')
    expect(routineState(routine({ enabled: false }))).toBe('paused')
    expect(routineState(routine({ adminPaused: true }))).toBe('adminPaused')
    expect(runStatusTone('done')).toBe('success')
    expect(runStatusTone('failed')).toBe('error')
    expect(runStatusTone('waiting')).toBe('warning')
    expect(runStatusTone('skipped')).toBe('neutral')
  })

  it('三个预设', () => {
    expect(ROUTINE_PRESETS.map((p) => p.schedule.kind)).toEqual(['workdays', 'weekly', 'monthly'])
  })
})
