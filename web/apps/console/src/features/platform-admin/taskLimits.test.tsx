import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { TaskLimitsView } from './TaskLimitsCard.tsx'
import { TASK_LIMIT_DEFAULTS, taskLimitsErrors, taskLimitsFrom } from './taskLimits.ts'

describe('单个任务的上限（ADR-307～310）', () => {
  it('未设置时取默认值：不限花费、120 分钟、20 次、5 次、128000', () => {
    expect(taskLimitsFrom(undefined)).toEqual(TASK_LIMIT_DEFAULTS)
    expect(taskLimitsFrom({ 'agent.task.max_cost': 5, 'agent.task.loop_repeat_limit': 1 })).toEqual({
      ...TASK_LIMIT_DEFAULTS,
      maxCost: 5,
    })
  })

  it('范围与整数校验', () => {
    expect(taskLimitsErrors(TASK_LIMIT_DEFAULTS)).toEqual([])
    expect(taskLimitsErrors({ ...TASK_LIMIT_DEFAULTS, maxMinutes: 3, loopRepeat: 2.5 })).toEqual([
      'maxMinutes',
      'loopRepeat',
    ])
  })

  it('业务化说明，不出现设置键', async () => {
    const html = await renderHtml(
      <TaskLimitsView
        form={TASK_LIMIT_DEFAULTS}
        errors={[]}
        dirty={false}
        busy={false}
        onChange={() => {}}
        onSave={() => {}}
      />,
    )
    expect(html).toContain('单个任务最高花费')
    expect(html).toContain('等员工回答或确认的时间不算在内')
    expect(html).toContain('data-action="task-limits-save"')
    expect(html).not.toMatch(/>[^<]*agent\.task\./)
  })
})
