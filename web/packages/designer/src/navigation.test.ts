import { describe, expect, it } from 'vitest'
import { addNavItem, moveNavItem, navItemAt, newNavigation, removeNavItem, setNavItem } from './navigation.ts'
import { editResource, listResources } from './source.ts'

const NAV = `kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - title: 销售   # 分组
      icon: trophy
      children:
        - {view: pipeline}
        - {object: customer}
    - title: 我的待办
      builtin: my_tasks
`
const items = (src: string) => ((listResources(src)[0]?.value ?? {}) as { spec: { items: never } }).spec.items
const edit = (fn: Parameters<typeof editResource>[2]) => editResource(NAV, 0, fn)

describe('导航（第 5.12 节）', () => {
  it('navItemAt 按下标路径取菜单项', () => {
    expect(navItemAt(items(NAV), [0, 1])).toEqual({ object: 'customer' })
    expect(navItemAt(items(NAV), [3])).toBeUndefined()
  })

  it('addNavItem 加到顶层或分组下；removeNavItem 删除；moveNavItem 移动', () => {
    let out = edit((d) => addNavItem(d, [0], { object: 'contract' }))
    expect(navItemAt(items(out), [0, 2])).toEqual({ object: 'contract' })
    expect(out).toContain('# 分组')
    out = editResource(out, 0, (d) => addNavItem(d, [], { title: '报表', children: [] }))
    expect(navItemAt(items(out), [2])).toEqual({ title: '报表', children: [] })
    out = editResource(out, 0, (d) => moveNavItem(d, [2], -2))
    expect(navItemAt(items(out), [0])).toMatchObject({ title: '报表' })
    out = editResource(out, 0, (d) => removeNavItem(d, [0]))
    expect(navItemAt(items(out), [0])).toMatchObject({ title: '销售' })
  })

  it('不能向非分组项添加子项', () => {
    expect(() => edit((d) => addNavItem(d, [1], { object: 'x' }))).toThrow()
  })

  it('setNavItem 整体替换一个菜单项（保留子项）', () => {
    const out = edit((d) => setNavItem(d, [0, 0], { view: 'board' }))
    expect(navItemAt(items(out), [0, 0])).toEqual({ view: 'board' })
  })

  it('newNavigation', () => {
    expect(newNavigation('paas.example.com/v1', ['a', 'b'])).toEqual({
      apiVersion: 'paas.example.com/v1',
      kind: 'Navigation',
      metadata: { name: 'main', title: '主菜单' },
      spec: { items: [{ object: 'a' }, { object: 'b' }] },
    })
  })
})
