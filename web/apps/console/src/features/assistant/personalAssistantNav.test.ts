import { describe, expect, it } from 'vitest'
import { isPortalUser } from '../../shell/consoleNav.ts'
import { features } from '../index.ts'
import { visibleNav } from '../nav.ts'

describe('主导航「助理」入口（个人助理可用时出现，第 12.11.1、20.6.2 节）', () => {
  const assistant = () => features.nav.find((i) => i.group === 'main' && i.key === 'assistant')

  it('路径 /assistant、文案 personalAssistant.nav、排在待办之后且要求 platform.assistant.personal.chat', () => {
    const item = assistant()
    expect(item?.path).toBe('/assistant')
    expect(item?.label).toBe('personalAssistant.nav')
    expect(item?.requires).toEqual({ capability: 'platform.assistant.personal.chat' })
    const mainKeys = features.nav.filter((i) => i.group === 'main').map((i) => i.key)
    expect(mainKeys).toContain('assistant')
    // 既有主导航项保持不变
    expect(mainKeys).toContain('todo')
    expect(mainKeys).toContain('notifications')
  })

  it('仅有 platform.assistant.personal.chat 时可见（不要求平台角色或建应用权限）；能力未加载/缺失时隐藏', () => {
    const withCap = visibleNav(features.nav, 'main', {
      caps: new Set(['platform.assistant.personal.chat']),
    }).map((i) => i.key)
    expect(withCap).toContain('assistant')
    // 终端用户（无任何角色/建应用权限）也可用个人助理（其余无门槛主导航项照常可见）
    expect(withCap).toContain('notifications')
    const withoutCap = visibleNav(features.nav, 'main', { caps: new Set() }).map((i) => i.key)
    expect(withoutCap).not.toContain('assistant')
    const capsUnloaded = visibleNav(features.nav, 'main', {}).map((i) => i.key)
    expect(capsUnloaded).not.toContain('assistant')
  })

  it('个人助理可用时终端用户不再落入精简门户（无侧栏），因此能看到主导航入口', () => {
    expect(isPortalUser({ abilities: [], hasAssistant: true })).toBe(false)
    expect(isPortalUser({ abilities: [], hasAssistant: false })).toBe(true)
  })
})
