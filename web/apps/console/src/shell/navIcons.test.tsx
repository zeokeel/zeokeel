import { isValidElement, type ReactElement } from 'react'
import { describe, expect, it } from 'vitest'
import { features } from '../features/index.ts'
import { ADMIN_SECTION_ICON, ME_NAV_ICON, MY_APPS_ICON, meNavIcon } from './navIcons.tsx'

const typeOf = (n: unknown) => (isValidElement(n) ? (n as ReactElement).type : undefined)

describe('导航图标（ADR-127）', () => {
  it('个人设置每一项都有专属语义图标，彼此不同、不是统一的齿轮', () => {
    const keys = features.nav.filter((i) => i.group === 'me').map((i) => i.key)
    keys.push('notifications')
    expect(keys.length).toBeGreaterThanOrEqual(10)
    for (const k of keys) expect(ME_NAV_ICON[k], k).toBeDefined()
    const types = keys.map((k) => typeOf(meNavIcon(k)))
    expect(new Set(types).size).toBe(keys.length)
  })
  it('"我的应用" 与平台管理 "应用" 用不同图标', () => {
    expect(typeOf(MY_APPS_ICON)).not.toBe(typeOf(ADMIN_SECTION_ICON.apps))
  })
})
