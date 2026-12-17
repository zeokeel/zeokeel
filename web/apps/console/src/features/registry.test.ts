import { describe, expect, it } from 'vitest'
import { collectFeatures, collectMessages, type FeatureModule } from './registry.ts'
import type { NavItem } from './types.ts'

const Page = () => null
const StudioLayout = () => null

describe('collectFeatures（import.meta.glob 收集 features/*/routes.tsx）', () => {
  it('按 handle.frame 把路由分到 无框架 / 平台框架 / 应用框架', () => {
    const mods: Record<string, FeatureModule> = {
      './a/routes.tsx': {
        routes: [
          { id: 'a-bare', path: '/bare', Component: Page, handle: { frame: 'none' } },
          { id: 'a-shell', path: 'admin/a', Component: Page },
          { id: 'a-app', path: 'admin/x', Component: Page, handle: { frame: 'app' } },
        ],
      },
    }
    const f = collectFeatures(mods)
    expect(f.bare.map((r) => r.id)).toEqual(['a-bare'])
    expect(f.shell.map((r) => r.id)).toEqual(['a-shell'])
    expect(f.app.map((r) => r.id)).toEqual(['a-app'])
  })

  it('frame: site 的路由归入应用站点（路径相对 /a/:app 与 /t/:app）', () => {
    const f = collectFeatures({
      './s/routes.tsx': {
        routes: [
          { id: 's1', path: '/a/:app/me', Component: Page, handle: { frame: 'site' } },
          { id: 's2', path: 'notifications', Component: Page, handle: { frame: 'site' } },
        ],
      },
    })
    expect(f.site.map((r) => [r.id, r.path])).toEqual([
      ['s1', 'me'],
      ['s2', 'notifications'],
    ])
    expect(f.app).toEqual([])
  })

  it('未声明 frame 时，以 /apps/:app/ 开头的路径归入应用框架并改为相对路径', () => {
    const f = collectFeatures({
      './b/routes.tsx': {
        routes: [
          { id: 'b1', path: '/apps/:app/admin/roles', Component: Page },
          { id: 'b2', path: 'apps/:app/search', Component: Page },
          { id: 'b3', path: '/admin/b', Component: Page },
        ],
      },
    })
    expect(f.app.map((r) => [r.id, r.path])).toEqual([
      ['b1', 'admin/roles'],
      ['b2', 'search'],
    ])
    expect(f.shell.map((r) => [r.id, r.path])).toEqual([['b3', 'admin/b']])
  })

  it('合并各功能的导航项，按 order 再按 key 排序', () => {
    const n = (key: string, order?: number): NavItem => ({
      key,
      group: 'platform-admin',
      label: key,
      path: `/admin/${key}`,
      ...(order === undefined ? {} : { order }),
    })
    const f = collectFeatures({
      './x/routes.tsx': { routes: [], nav: [n('zz', 1), n('bb')] },
      './y/routes.tsx': { routes: [], nav: [n('aa'), n('cc', 1)] },
    })
    expect(f.nav.map((i) => i.key)).toEqual(['cc', 'zz', 'aa', 'bb'])
  })

  it('路由 ID 重复时报错（指出两个功能目录）', () => {
    expect(() =>
      collectFeatures({
        './x/routes.tsx': { routes: [{ id: 'dup', path: 'a', Component: Page }] },
        './y/routes.tsx': { routes: [{ id: 'dup', path: 'b', Component: Page }] },
      }),
    ).toThrow(/dup.*x.*y|dup.*y.*x/)
  })

  it('没有 id 的路由报错（路由表测试和选中项都依赖 id）', () => {
    expect(() => collectFeatures({ './x/routes.tsx': { routes: [{ path: 'a', Component: Page }] } })).toThrow(/id/)
  })

  it('同一分组内导航 key 重复时报错', () => {
    const item: NavItem = { key: 'k', group: 'me', label: 'l', path: '/me/k' }
    expect(() =>
      collectFeatures({ './x/routes.tsx': { routes: [], nav: [item] }, './y/routes.tsx': { routes: [], nav: [item] } }),
    ).toThrow(/k/)
  })
})

describe('collectMessages（features/*/i18n.ts 的文案）', () => {
  it('按语言深度合并', () => {
    const m = collectMessages({
      './a/i18n.ts': { messages: { 'zh-CN': { a: { x: '甲' } }, 'en-US': { a: { x: 'A' } } } },
      './b/i18n.ts': { messages: { 'zh-CN': { a: { y: '乙' }, b: '丙' }, 'en-US': { a: { y: 'B' }, b: 'C' } } },
    })
    expect(m['zh-CN']).toEqual({ a: { x: '甲', y: '乙' }, b: '丙' })
    expect(m['en-US']).toEqual({ a: { x: 'A', y: 'B' }, b: 'C' })
  })

  it('两个功能定义同一个文案键时报错', () => {
    expect(() =>
      collectMessages({
        './a/i18n.ts': { messages: { 'zh-CN': { k: '甲' }, 'en-US': { k: 'A' } } },
        './b/i18n.ts': { messages: { 'zh-CN': { k: '乙' }, 'en-US': { k: 'B' } } },
      }),
    ).toThrow(/k/)
  })
})

describe('frame: studio（构建工作室，第 12.11.3 节）', () => {
  it('路由归入工作室（路径相对 /studio/:app），并收集 studioLayout', () => {
    const f = collectFeatures({
      './w/routes.tsx': {
        routes: [
          { id: 'w1', path: '/studio/:app/advanced/dsl', Component: Page, handle: { frame: 'studio' } },
          { id: 'w2', path: 'versions/:migration', Component: Page, handle: { frame: 'studio' } },
          { id: 'w3', index: true, Component: Page, handle: { frame: 'studio' } },
        ],
        studioLayout: StudioLayout,
      },
    })
    expect(f.studio.map((r) => r.path)).toEqual(['advanced/dsl', 'versions/:migration', undefined])
    expect(f.studioLayout).toBe(StudioLayout)
  })
  it('两个功能都导出 studioLayout 时报错', () => {
    expect(() =>
      collectFeatures({
        './a/routes.tsx': { routes: [], studioLayout: StudioLayout },
        './b/routes.tsx': { routes: [], studioLayout: StudioLayout },
      }),
    ).toThrow(/studioLayout/)
  })
})
