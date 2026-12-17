import { describe, expect, it } from 'vitest'
import { homeReveal, homeTarget, nextSteps, type StepInput, stepsSettled, todoTiles } from './homeLogic.ts'

describe('取消工作台：/ 进入 AI 首页（ADR-440）', () => {
  it('/ 与旧的 ?view=workbench 都跳到 /assistant，其余查询参数保留', () => {
    expect(homeTarget('')).toBe('/assistant')
    expect(homeTarget('?view=workbench')).toBe('/assistant')
    expect(homeTarget('?ask=%E4%BD%A0%E5%A5%BD&view=workbench')).toBe('/assistant?ask=%E4%BD%A0%E5%A5%BD')
  })
})

describe('待办大数字条（ADR-441）', () => {
  it('四项分别直达：待我审批 / 抄送我的 / 外部系统 → 待办中心按来源筛选；助理等我回复 → 待我处理', () => {
    const tiles = todoTiles(
      { open: 6, bySource: { approval: 3, cc: 2, external: 1 }, byApp: {} },
      { assistant: { count: 1 }, confirmations: { count: 2 } },
    )
    expect(tiles?.map((x) => [x.key, x.count, x.href])).toEqual([
      ['approval', 3, '/todo?source=approval'],
      ['cc', 2, '/todo?source=cc'],
      ['external', 1, '/todo?source=external'],
      ['assistant', 3, '/todo'],
    ])
  })
  it('数据未到时为 undefined（不显示 0，避免先显示 "都处理完了" 再跳成数字）', () => {
    expect(todoTiles(undefined, undefined)).toBeUndefined()
  })
  it('没有待我处理能力（旧后端）时助理一项按 0 计，待办照常显示', () => {
    const tiles = todoTiles({ open: 1, bySource: { approval: 1 }, byApp: {} }, null)
    expect(tiles?.map((x) => x.count)).toEqual([1, 0, 0, 0])
  })
})

const base: StepInput = {
  admin: false,
  canBuild: false,
  assistant: true,
  aiConfigured: true,
  imConfigured: true,
  builtApps: 0,
  conversations: 3,
  connectorsPending: 0,
  browser: 'online',
}

describe('下一步建议（ADR-441）', () => {
  it('新管理员：先配置模型、再接入企业应用；已完成的不再出现', () => {
    const s = { ...base, admin: true, canBuild: true, aiConfigured: false, imConfigured: false }
    expect(nextSteps(s)).toEqual(['configureAi', 'enterpriseApps', 'firstApp'])
    expect(nextSteps({ ...s, aiConfigured: true, builtApps: 2 })).toEqual(['enterpriseApps'])
    expect(nextSteps({ ...s, aiConfigured: true, imConfigured: true, builtApps: 2 })).toEqual([])
  })
  it('员工：授权连接器、试试助理、连接浏览器；没有构建建议', () => {
    const s = { ...base, connectorsPending: 2, conversations: 0, browser: 'offline' as const }
    expect(nextSteps(s)).toEqual(['connectors', 'tryAssistant', 'browser'])
    expect(nextSteps({ ...s, connectorsPending: 0, conversations: 1, browser: 'online' })).toEqual([])
  })
  it('业务管理员（有构建权限）：还没有自己构建的应用时建议构建应用', () => {
    expect(nextSteps({ ...base, canBuild: true })).toEqual(['firstApp'])
    expect(nextSteps({ ...base, canBuild: true, builtApps: 1 })).toEqual([])
  })
  it('状态未知（还在加载、无权限读取）时不给建议，避免闪现后消失', () => {
    const s: StepInput = {
      ...base,
      admin: true,
      canBuild: true,
      aiConfigured: undefined,
      imConfigured: undefined,
      builtApps: undefined,
      conversations: undefined,
      connectorsPending: undefined,
      browser: 'hidden',
    }
    expect(nextSteps(s)).toEqual([])
  })
  it('助理不可用时不建议 "试试助理"、不建议连接浏览器；最多 3 条', () => {
    expect(nextSteps({ ...base, assistant: false, conversations: 0, browser: 'offline' })).toEqual([])
    const all = {
      ...base,
      admin: true,
      canBuild: true,
      aiConfigured: false,
      imConfigured: false,
      connectorsPending: 1,
      conversations: 0,
    }
    expect(nextSteps(all)).toHaveLength(3)
  })
})

describe('首页区块按顺序出现，后到的只在下方展开（ADR-441，首屏布局偏移）', () => {
  it('待办与下一步都定了才放下一步与最近', () => {
    expect(homeReveal({ todo: false, steps: true })).toEqual({ steps: false, recent: false })
    expect(homeReveal({ todo: true, steps: false })).toEqual({ steps: false, recent: false })
    expect(homeReveal({ todo: true, steps: true })).toEqual({ steps: true, recent: true })
  })

  it('下一步的各项状态都读到（或读取失败）才算定，建议一次出齐，不一张张插入', () => {
    expect(stepsSettled({ ready: false, statusPending: false, queriesPending: [] })).toBe(false)
    expect(stepsSettled({ ready: true, statusPending: true, queriesPending: [] })).toBe(false)
    expect(stepsSettled({ ready: true, statusPending: false, queriesPending: [false, true] })).toBe(false)
    expect(stepsSettled({ ready: true, statusPending: false, queriesPending: [false, false] })).toBe(true)
  })
})
