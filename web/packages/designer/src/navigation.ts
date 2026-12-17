// 导航编辑（规格第 5.12 节）：菜单树，菜单项用下标路径定位。
import type { NavigationResource, NavigationTypes } from '@zeokeel/schema-types'
import { isMap, type YAMLMap } from 'yaml'
import type { YamlDoc } from './source.ts'
import { appendItem, getAt, moveItem, nodeAt, type Path, removeItem, setAt } from './yamledit.ts'

export type NavItem = NavigationTypes.NavItem
export type NavPath = readonly number[]
export const BUILTINS = ['my_tasks', 'my_approvals', 'notifications'] as const

export function navItemAt(items: readonly NavItem[] | undefined, path: NavPath): NavItem | undefined {
  let list = items
  let cur: NavItem | undefined
  for (const i of path) {
    cur = list?.[i]
    list = cur?.children
  }
  return path.length ? cur : undefined
}

function listPath(parent: NavPath): Path {
  return ['spec', 'items', ...parent.flatMap((i) => [i, 'children'])]
}

function itemPath(path: NavPath): Path {
  return [...listPath(path.slice(0, -1)), path.at(-1) as number]
}

/** addNavItem 向顶层（parent = []）或分组（带 children 或 title 的项）追加菜单项。 */
export function addNavItem(doc: YamlDoc, parent: NavPath, item: NavItem): void {
  if (parent.length) {
    const p = getAt(doc, itemPath(parent)) as NavItem | undefined
    if (!p || p.view || p.object || p.builtin) throw new Error('只能向分组添加子项')
  }
  appendItem(doc, listPath(parent), item)
}

export function removeNavItem(doc: YamlDoc, path: NavPath): void {
  if (path.length) removeItem(doc, listPath(path.slice(0, -1)), path.at(-1) as number)
}

export function moveNavItem(doc: YamlDoc, path: NavPath, delta: number): void {
  if (!path.length) return
  const i = path.at(-1) as number
  moveItem(doc, listPath(path.slice(0, -1)), i, i + delta)
}

/** setNavItem 替换菜单项的内容（分组的 children 保持不变）。 */
export function setNavItem(doc: YamlDoc, path: NavPath, item: NavItem): void {
  const p = itemPath(path)
  const node = nodeAt(doc, p)
  const children = isMap(node) ? (node as YAMLMap).get('children', true) : undefined
  setAt(doc, p, item)
  if (children !== undefined && !item.view && !item.object && !item.builtin) setAt(doc, [...p, 'children'], children)
}

export function newNavigation(apiVersion: string, objects: readonly string[]): NavigationResource {
  return {
    apiVersion: apiVersion as NavigationResource['apiVersion'],
    kind: 'Navigation',
    metadata: { name: 'main', title: '主菜单' },
    spec: { items: objects.map((o) => ({ object: o })) },
  }
}
