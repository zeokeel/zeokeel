import { describe, expect, it } from 'vitest'
import type { createApiClient } from './client.ts'
import {
  adminListRoutines,
  adminPauseRoutine,
  createRoutine,
  deleteRoutine,
  getRoutine,
  listRoutines,
  previewRoutine,
  runRoutineNow,
  setRoutineEnabled,
  updateRoutine,
} from './routines.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient() {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      return {}
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('定时任务（第 21.13 节，ADR-252）', () => {
  it('员工能力与参数', async () => {
    const { client, calls } = fakeClient()
    await listRoutines(client)
    await getRoutine(client, 'r1')
    await previewRoutine(client, { kind: 'workdays', time: '09:00' }, 'Asia/Shanghai')
    await createRoutine(
      client,
      { name: '每日待办', instruction: '汇总待办', schedule: { kind: 'daily', time: '09:00' } },
      { idempotencyKey: 'k1' },
    )
    await updateRoutine(
      client,
      'r1',
      { schedule: { kind: 'weekly', time: '18:00', weekdays: [1, 3] } },
      { idempotencyKey: 'k2' },
    )
    await setRoutineEnabled(client, 'r1', false, { idempotencyKey: 'k3' })
    await setRoutineEnabled(client, 'r1', true, { idempotencyKey: 'k4' })
    await runRoutineNow(client, 'r1', { idempotencyKey: 'k5' })
    await deleteRoutine(client, 'r1', { idempotencyKey: 'k6' })
    expect(calls.map((c) => c.cap)).toEqual([
      'platform.agent.routine.list',
      'platform.agent.routine.get',
      'platform.agent.routine.preview',
      'platform.agent.routine.create',
      'platform.agent.routine.update',
      'platform.agent.routine.pause',
      'platform.agent.routine.resume',
      'platform.agent.routine.run_now',
      'platform.agent.routine.delete',
    ])
    expect(calls[2]?.args).toEqual({ schedule: { kind: 'workdays', time: '09:00' }, timezone: 'Asia/Shanghai' })
    expect(calls[3]?.args).toEqual({
      name: '每日待办',
      instruction: '汇总待办',
      schedule: { kind: 'daily', time: '09:00' },
    })
    expect(calls[3]?.opts).toEqual({ idempotencyKey: 'k1' })
    expect(calls[4]?.args).toEqual({ routineId: 'r1', schedule: { kind: 'weekly', time: '18:00', weekdays: [1, 3] } })
  })

  it('管理员能力与参数', async () => {
    const { client, calls } = fakeClient()
    await adminListRoutines(client, { status: 'admin_paused', userId: 'u1' })
    await adminPauseRoutine(client, 'r1', true, '调用量异常', { idempotencyKey: 'k' })
    expect(calls[0]).toMatchObject({
      cap: 'platform.agent.routine.admin_list',
      args: { status: 'admin_paused', userId: 'u1' },
    })
    expect(calls[1]).toMatchObject({
      cap: 'platform.agent.routine.admin_pause',
      args: { routineId: 'r1', paused: true, reason: '调用量异常' },
    })
  })
})

describe('事件触发的定时任务（第 21.13.2 节，ADR-284）', () => {
  it('create 带 trigger 与 perRecordDaily；记录触发不带 schedule', async () => {
    const { client, calls } = fakeClient()
    await createRoutine(client, {
      name: '签约跟进',
      instruction: '起草感谢邮件',
      trigger: {
        kind: 'record',
        app: 'crm',
        object: 'contract',
        events: ['created'],
        filter: { field: 'stage', op: 'eq', value: 'signed' },
        labels: { object: '合同' },
      },
      perRecordDaily: 2,
    })
    expect(calls[0]?.args).toEqual({
      name: '签约跟进',
      instruction: '起草感谢邮件',
      trigger: {
        kind: 'record',
        app: 'crm',
        object: 'contract',
        events: ['created'],
        filter: { field: 'stage', op: 'eq', value: 'signed' },
        labels: { object: '合同' },
      },
      perRecordDaily: 2,
    })
  })
})
