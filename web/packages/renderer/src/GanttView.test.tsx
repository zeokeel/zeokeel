import { describe, expect, it } from 'vitest'
import { GanttChart } from './GanttView.tsx'
import { ganttLayout, ganttLines } from './gantt.ts'
import type { ObjectSchema } from './schema.ts'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    start_date: { type: 'string', format: 'date' },
    due_date: { type: 'string', format: 'date' },
    project: { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'project' } },
  },
}
const rows = [
  { id: 'a', name: 'A', start_date: '2026-12-01', due_date: '2026-12-02', project: { id: 'p1', title: '甲项目' } },
  { id: 'b', name: 'B', start_date: '2026-12-03', due_date: '2026-12-04', project: { id: 'p2', title: '乙项目' } },
]
const tasks = ganttLayout(rows, { startField: 'start_date', endField: 'due_date', titleField: 'name' }, schema, 'UTC')

describe('GanttChart 分组（groupBy）', () => {
  it('每组一行组头（名称与任务数），折叠的组不显示任务条', async () => {
    const lines = ganttLines(tasks, 'project', schema, new Set(['p2']), '（未填写）')
    const html = await render(
      <GanttChart
        tasks={tasks}
        lines={lines}
        scale="week"
        anchor="2026-12-02"
        today="2026-12-02"
        editable={false}
        titleHeader="任务"
      />,
    )
    expect(html).toContain('data-gantt-group="p1"')
    expect(html).toContain('甲项目')
    expect(html).toContain('data-gantt-group="p2"')
    expect(html).toContain('data-bar="a"')
    expect(html).not.toContain('data-bar="b"')
  })
})
