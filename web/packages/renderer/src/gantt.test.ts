import { describe, expect, it } from 'vitest'
import {
  barGeometry,
  dependencyPath,
  dragDays,
  ganttFilter,
  ganttLayout,
  ganttLines,
  ganttTicks,
  ganttWindow,
  normalizeProgress,
  rescheduleArgs,
  shiftGanttAnchor,
} from './gantt.ts'
import type { ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    start_date: { type: 'string', format: 'date', title: '开始' },
    due_date: { type: 'string', format: 'date', title: '结束' },
    progress: { type: 'number', title: '进度', 'x-zeokeel-type': 'percent' },
    parent: { type: 'string', format: 'uuid', title: '上级', 'x-zeokeel-ref': { object: 'task' } },
    preds: {
      type: 'array',
      title: '前置',
      items: { type: 'string', format: 'uuid' },
      'x-zeokeel-type': 'multiref',
      'x-zeokeel-ref': { object: 'task' },
    },
    begin_at: { type: 'string', format: 'date-time', title: '开始时间' },
    end_at: { type: 'string', format: 'date-time', title: '结束时间' },
  },
}
const spec = {
  startField: 'start_date',
  endField: 'due_date',
  titleField: 'name',
  progressField: 'progress',
  parentField: 'parent',
  dependsOnField: 'preds',
}

describe('ganttWindow', () => {
  it('按天：从锚点所在周的前一周周一开始，共 5 周', () => {
    // 2026-12-10 是周四
    expect(ganttWindow('day', '2026-12-10')).toEqual({ start: '2026-11-30', end: '2027-01-03', days: 35 })
  })
  it('按周：前两周的周一开始，共 16 周', () => {
    const w = ganttWindow('week', '2026-12-10')
    expect(w.start).toBe('2026-11-23')
    expect(w.days).toBe(112)
  })
  it('按月：上个月 1 日开始，共 7 个月', () => {
    const w = ganttWindow('month', '2026-12-10')
    expect(w.start).toBe('2026-11-01')
    expect(w.end).toBe('2027-05-31')
  })
  it('翻页：按天两周、按周八周、按月三个月', () => {
    expect(shiftGanttAnchor('day', '2026-12-10', 1)).toBe('2026-12-24')
    expect(shiftGanttAnchor('week', '2026-12-10', -1)).toBe('2026-10-15')
    expect(shiftGanttAnchor('month', '2026-12-31', 1)).toBe('2027-03-31')
    expect(shiftGanttAnchor('month', '2026-11-30', 1)).toBe('2027-02-28')
  })
})

describe('ganttFilter', () => {
  it('日期字段：开始 ≤ 窗口结束 且 结束 ≥ 窗口开始，与视图过滤 and 合并', () => {
    const w = ganttWindow('day', '2026-12-10')
    const base = { field: 'status', op: 'ne', value: 'cancelled' }
    expect(ganttFilter(spec, w, schema, 'Asia/Shanghai', base)).toEqual({
      and: [
        base,
        { field: 'start_date', op: 'lte', value: '2027-01-03' },
        { field: 'due_date', op: 'gte', value: '2026-11-30' },
      ],
    })
  })
  it('日期时间字段按应用时区换算为时刻', () => {
    const w = ganttWindow('day', '2026-12-10')
    const f = ganttFilter({ startField: 'begin_at', endField: 'end_at' }, w, schema, 'Asia/Shanghai') as {
      and: { value: string }[]
    }
    expect(f.and[0]?.value).toBe('2027-01-03T15:59:59.999Z')
    expect(f.and[1]?.value).toBe('2026-11-29T16:00:00.000Z')
  })
})

describe('ganttTicks', () => {
  it('按天每天一格，月初为主刻度，周末标记', () => {
    const t = ganttTicks('day', ganttWindow('day', '2026-12-10'), 'zh-CN')
    expect(t).toHaveLength(35)
    expect(t[0]).toMatchObject({ day: '2026-11-30', x: 0, label: '30' })
    expect(t[1]).toMatchObject({ day: '2026-12-01', major: true })
    expect(t[5]?.weekend).toBe(true)
  })
  it('按周每周一格', () => {
    const t = ganttTicks('week', ganttWindow('week', '2026-12-10'), 'zh-CN')
    expect(t).toHaveLength(16)
    expect(t[1]?.x).toBe(7 * 14)
  })
  it('按月每月一格，跨年为主刻度', () => {
    const t = ganttTicks('month', ganttWindow('month', '2026-12-10'), 'zh-CN')
    expect(t.map((x) => x.day)).toEqual([
      '2026-11-01',
      '2026-12-01',
      '2027-01-01',
      '2027-02-01',
      '2027-03-01',
      '2027-04-01',
      '2027-05-01',
    ])
    expect(t[2]?.major).toBe(true)
    expect(t[1]?.x).toBe(30 * 4)
  })
})

describe('ganttLayout', () => {
  const rows = [
    {
      id: 'c',
      name: '子任务',
      start_date: '2026-12-03',
      due_date: '2026-12-04',
      parent: { id: 'a', title: 'A' },
      preds: ['b'],
    },
    { id: 'a', name: '阶段一', start_date: '2026-12-01', due_date: '2026-12-10', progress: 0.5 },
    { id: 'b', name: '设计', start_date: '2026-12-01', due_date: '2026-12-02', parent: 'a' },
    { id: 'x', name: '无日期' },
  ]
  it('按上级缩进成树，同级按开始日期；没有开始日期的不显示', () => {
    const l = ganttLayout(rows, spec, schema, 'Asia/Shanghai')
    expect(l.map((t) => [t.id, t.depth])).toEqual([
      ['a', 0],
      ['b', 1],
      ['c', 1],
    ])
    expect(l[0]).toMatchObject({
      title: '阶段一',
      start: '2026-12-01',
      end: '2026-12-10',
      progress: 0.5,
      hasChildren: true,
    })
    expect(l[2]?.dependsOn).toEqual(['b'])
  })
  it('上级不在结果中的任务作为根', () => {
    const l = ganttLayout([rows[0] as Record<string, unknown>], spec, schema, 'Asia/Shanghai')
    expect(l[0]?.depth).toBe(0)
  })
  it('结束早于开始时按开始日期显示一天', () => {
    const l = ganttLayout([{ id: 'z', start_date: '2026-12-05', due_date: '2026-12-01' }], spec, schema, 'UTC')
    expect(l[0]?.end).toBe('2026-12-05')
  })
})

describe('normalizeProgress', () => {
  it('百分比字段 0–1；整数字段 0–100；超出范围截断', () => {
    expect(normalizeProgress(0.3, 'percent')).toBe(0.3)
    expect(normalizeProgress(30, 'integer')).toBe(0.3)
    expect(normalizeProgress('1.5', 'percent')).toBe(1)
    expect(normalizeProgress(null, 'percent')).toBeUndefined()
  })
})

describe('barGeometry 与 dependencyPath', () => {
  const w = ganttWindow('day', '2026-12-10')
  it('条形位置与宽度（结束日含当天）', () => {
    expect(barGeometry({ start: '2026-12-01', end: '2026-12-02' }, w, 'day')).toEqual({ x: 36, width: 72 })
  })
  it('依赖线从前置任务末端出发，到后继任务开始处，带箭头终点', () => {
    const p = dependencyPath({ x: 36, width: 72, row: 0 }, { x: 144, width: 36, row: 2 }, 32)
    expect(p[0]).toEqual([108, 16])
    expect(p[p.length - 1]).toEqual([144, 80])
  })
  it('后继在前置结束之前开始时绕行', () => {
    const p = dependencyPath({ x: 36, width: 72, row: 0 }, { x: 36, width: 36, row: 1 }, 32)
    expect(p.length).toBeGreaterThan(4)
    expect(p[p.length - 1]).toEqual([36, 48])
  })
})

describe('拖动改期', () => {
  it('像素换算为天数（四舍五入）', () => {
    expect(dragDays(50, 'day')).toBe(1)
    expect(dragDays(-17, 'day')).toBe(0)
    expect(dragDays(-19, 'day')).toBe(-1)
    expect(dragDays(30, 'week')).toBe(2)
  })
  it('平移：开始、结束同时移动；只改结束：结束移动且不早于开始', () => {
    const row = { id: 't1', row_version: 3, start_date: '2026-12-01', due_date: '2026-12-02' }
    expect(rescheduleArgs(row, spec, schema, 'move', 2)).toEqual({
      id: 't1',
      row_version: 3,
      start_date: '2026-12-03',
      due_date: '2026-12-04',
    })
    expect(rescheduleArgs(row, spec, schema, 'end', -5)).toEqual({ id: 't1', row_version: 3, due_date: '2026-12-01' })
  })
  it('日期时间字段按整天平移时刻', () => {
    const row = { id: 't', row_version: 1, begin_at: '2026-12-01T09:00:00Z', end_at: '2026-12-01T10:00:00Z' }
    expect(rescheduleArgs(row, { startField: 'begin_at', endField: 'end_at' }, schema, 'move', 1)).toEqual({
      id: 't',
      row_version: 1,
      begin_at: '2026-12-02T09:00:00.000Z',
      end_at: '2026-12-02T10:00:00.000Z',
    })
  })
  it('没有变化时返回 undefined', () => {
    const row = { id: 't1', row_version: 3, start_date: '2026-12-01', due_date: '2026-12-02' }
    expect(rescheduleArgs(row, spec, schema, 'move', 0)).toBeUndefined()
  })
})

describe('ganttLines（按 groupBy 分组）', () => {
  const gschema: ObjectSchema = {
    type: 'object',
    properties: {
      ...schema.properties,
      project: { type: 'string', format: 'uuid', title: '项目', 'x-zeokeel-ref': { object: 'project' } },
      priority: {
        type: 'string',
        title: '优先级',
        oneOf: [
          { const: 'high', title: '高' },
          { const: 'low', title: '低' },
        ],
      },
    },
  }
  const rows = [
    {
      id: 'a',
      name: 'A',
      start_date: '2026-12-01',
      due_date: '2026-12-02',
      project: { id: 'p2', title: '乙项目' },
      priority: 'low',
    },
    {
      id: 'b',
      name: 'B',
      start_date: '2026-12-03',
      due_date: '2026-12-04',
      project: { id: 'p1', title: '甲项目' },
      priority: 'high',
    },
    { id: 'c', name: 'C', start_date: '2026-12-05', due_date: '2026-12-06', project: { id: 'p2', title: '乙项目' } },
    { id: 'd', name: 'D', start_date: '2026-12-07', due_date: '2026-12-08' },
  ]
  const tasks = ganttLayout(
    rows,
    { startField: 'start_date', endField: 'due_date', titleField: 'name' },
    gschema,
    'UTC',
  )
  it('未分组时每个任务一行', () => {
    expect(ganttLines(tasks, undefined, gschema, new Set(), '（空）').map((l) => l.kind)).toEqual([
      'task',
      'task',
      'task',
      'task',
    ])
  })
  it('按关联标题排序分组，组头带任务数，空值在最后', () => {
    const lines = ganttLines(tasks, 'project', gschema, new Set(), '（空）')
    expect(lines.map((l) => (l.kind === 'group' ? `#${l.label}(${l.count})` : l.task.id))).toEqual([
      '#甲项目(1)',
      'b',
      '#乙项目(2)',
      'a',
      'c',
      '#（空）(1)',
      'd',
    ])
  })
  it('枚举按选项标题；折叠的组只显示组头', () => {
    const lines = ganttLines(tasks, 'priority', gschema, new Set(['low']), '（空）')
    expect(lines.map((l) => (l.kind === 'group' ? `#${l.label}${l.collapsed ? '-' : ''}` : l.task.id))).toEqual([
      '#高',
      'b',
      '#低-',
      '#（空）',
      'c',
      'd',
    ])
  })
})
