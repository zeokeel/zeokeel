import { describe, expect, it } from 'vitest'
import {
  appAskPrompt,
  filterApps,
  homeAppLimit,
  lastVisits,
  orderApps,
  PINNED_MAX,
  parsePinned,
  togglePinned,
} from './aiRail.ts'

// 侧栏 "我的应用" 与首屏应用卡片（第 21.3.3 节，ADR-288）
const a = (key: string) => ({ key, name: key })

describe('固定的应用（偏好 assistant.pinnedApps）', () => {
  it('只保留字符串、去重、最多 20 个；非数组为空', () => {
    expect(parsePinned(['crm', 'crm', 1, '', 'hr'])).toEqual(['crm', 'hr'])
    expect(parsePinned('crm')).toEqual([])
    expect(parsePinned(undefined)).toEqual([])
    expect(parsePinned(Array.from({ length: 30 }, (_, i) => `a${i}`))).toHaveLength(PINNED_MAX)
  })

  it('切换：未固定的追加到末尾，已固定的移除', () => {
    expect(togglePinned(['crm'], 'hr')).toEqual(['crm', 'hr'])
    expect(togglePinned(['crm', 'hr'], 'crm')).toEqual(['hr'])
  })
})

describe('排序与折叠', () => {
  const recentOrder = [a('crm'), a('hr'), a('fin'), a('ops'), a('pm'), a('qa'), a('inv')]

  it('固定的在前（按固定顺序），其余保持最近使用顺序；已不可用的固定项忽略', () => {
    expect(orderApps(recentOrder, ['pm', 'gone', 'hr']).map((x) => x.key)).toEqual([
      'pm',
      'hr',
      'crm',
      'fin',
      'ops',
      'qa',
      'inv',
    ])
  })

  it('应用弹层搜索（ADR-424）：按名称或 key 包含匹配，不区分大小写；空白不过滤；保持原顺序', () => {
    const apps = [
      { key: 'crm', name: '客户关系管理' },
      { key: 'hr', name: '人事 HR' },
      { key: 'fin', name: '费用报销' },
    ]
    expect(filterApps(apps, '').map((x) => x.key)).toEqual(['crm', 'hr', 'fin'])
    expect(filterApps(apps, '  ').map((x) => x.key)).toEqual(['crm', 'hr', 'fin'])
    expect(filterApps(apps, '客户').map((x) => x.key)).toEqual(['crm'])
    expect(filterApps(apps, 'hr').map((x) => x.key)).toEqual(['hr'])
    expect(filterApps(apps, 'CRM').map((x) => x.key)).toEqual(['crm'])
    expect(filterApps(apps, ' 报销 ').map((x) => x.key)).toEqual(['fin'])
    expect(filterApps(apps, '不存在')).toEqual([])
  })

  it('首屏卡片：宽屏 6 张、窄屏 4 张', () => {
    expect(homeAppLimit(true)).toBe(6)
    expect(homeAppLimit(false)).toBe(4)
  })
})

describe('最近访问', () => {
  it('每个应用取最近一次', () => {
    const m = lastVisits([
      { app: 'crm', at: '2026-12-10T00:00:00Z' },
      { app: 'crm', at: '2026-12-14T00:00:00Z' },
      { app: 'hr', at: '2026-12-01T00:00:00Z' },
      { app: 'crm', at: 'bad' },
    ])
    expect(m.get('crm')).toBe('2026-12-14T00:00:00Z')
    expect(m.get('hr')).toBe('2026-12-01T00:00:00Z')
    expect(m.has('fin')).toBe(false)
  })
})

describe('"让助理帮我…" 预填指令', () => {
  it('有待办时问待办', () => {
    expect(appAskPrompt({ name: '客户关系管理', todo: 2, objects: ['客户'] })).toEqual({
      key: 'todo',
      params: { name: '客户关系管理' },
    })
  })
  it('否则按清单第一个对象；清单未加载时为通用说法', () => {
    expect(appAskPrompt({ name: '客户关系管理', todo: 0, objects: ['商机', '客户'] })).toEqual({
      key: 'object',
      params: { name: '客户关系管理', object: '商机' },
    })
    expect(appAskPrompt({ name: '客户关系管理', todo: 0, objects: [] })).toEqual({
      key: 'generic',
      params: { name: '客户关系管理' },
    })
  })
})
