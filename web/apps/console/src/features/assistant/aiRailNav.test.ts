import { describe, expect, it } from 'vitest'
import { AI_RAIL_NAV, type AiRailNavItem, PENDING_SHORT, railSection, railSelected } from './aiRailNav.ts'
import { shellZhCN } from './shellMessages.ts'

const Icon = () => null
const item = (key: string, section: AiRailNavItem['section'], to: string, order?: number): AiRailNavItem => ({
  key,
  section,
  to,
  label: key,
  short: key,
  icon: Icon,
  ...(order === undefined ? {} : { order }),
})

describe('AI 工作台侧栏导航扩展点（ADR-351）', () => {
  it('定稿结构：工作分区为任务记录、定时任务、我的文件；个性化分区为技能、连接器（紧挨技能，ADR-386）、知识库、记忆', () => {
    expect(railSection(AI_RAIL_NAV, 'work').map((i) => i.key)).toEqual(['tasks', 'routines', 'files'])
    expect(railSection(AI_RAIL_NAV, 'personal').map((i) => i.key)).toEqual([
      'skills',
      'connections',
      'knowledge',
      'memory',
    ])
    const c = AI_RAIL_NAV.find((i) => i.key === 'connections')
    expect(c?.to).toBe('/me/connectors')
    expect(c?.label).toBe('connectors.title')
  })

  it('r8rail（ADR-424）：图标下的短标签依次为 待办 任务 定时 文件 / 技能 连接器 知识库 记忆；完整名称作无障碍名称', () => {
    const zh = (key: string) =>
      key.split('.').reduce<unknown>((o, k) => (o as Record<string, unknown> | undefined)?.[k], shellZhCN) as string
    expect(zh(PENDING_SHORT)).toBe('待办')
    expect(railSection(AI_RAIL_NAV, 'work').map((i) => zh(i.short))).toEqual(['任务', '定时', '文件'])
    expect(railSection(AI_RAIL_NAV, 'personal').map((i) => zh(i.short))).toEqual(['技能', '连接器', '知识库', '记忆'])
    // 每行 4 个：短标签最多 3 个字，不换行
    for (const i of AI_RAIL_NAV) expect([...zh(i.short)].length).toBeLessThanOrEqual(3)
  })

  it('key 在分区内唯一，路径都是站内绝对路径', () => {
    const keys = AI_RAIL_NAV.map((i) => `${i.section}:${i.key}`)
    expect(new Set(keys).size).toBe(keys.length)
    for (const i of AI_RAIL_NAV) expect(i.to.startsWith('/')).toBe(true)
  })

  it('按 order 升序，缺省 100，同序保持声明顺序；不可见的项过滤掉', () => {
    const items = [
      item('c', 'work', '/c'),
      item('a', 'work', '/a', 5),
      item('b', 'work', '/b'),
      item('p', 'personal', '/p'),
    ]
    expect(railSection(items, 'work').map((i) => i.key)).toEqual(['a', 'c', 'b'])
    expect(railSection(items, 'work', (i) => i.key !== 'c').map((i) => i.key)).toEqual(['a', 'b'])
  })

  it('选中项取最长前缀：任务详情命中任务记录，不误命中相似前缀', () => {
    const items = [item('tasks', 'work', '/assistant/tasks'), item('t2', 'work', '/assistant/tasks-x')]
    expect(railSelected(items, '/assistant/tasks/123')).toBe('tasks')
    expect(railSelected(items, '/assistant/tasks')).toBe('tasks')
    expect(railSelected(items, '/assistant/tasksfoo')).toBeUndefined()
    expect(railSelected(items, '/assistant')).toBeUndefined()
  })
})
