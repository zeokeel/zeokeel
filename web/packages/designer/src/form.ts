// 表单布局编辑（规格第 5.10 节）：JSON Forms UI Schema 的元素树，元素用下标路径定位。
import type { FormResource, FormTypes, ObjectResource } from '@zeokeel/schema-types'
import { type FieldInfo, fieldsOf } from './object.ts'
import type { YamlDoc } from './source.ts'
import { appendItem, getAt, moveItem, type Path, removeItem, setAt } from './yamledit.ts'

export type UIElement = FormTypes.UIElement
export type ElementPath = readonly number[]

export const LAYOUT_TYPES = ['VerticalLayout', 'HorizontalLayout', 'Group', 'Categorization', 'Category'] as const
export const RULE_EFFECTS = ['SHOW', 'HIDE', 'ENABLE', 'DISABLE', 'READONLY', 'WRITABLE'] as const

export const isLayout = (t: string | undefined) => (LAYOUT_TYPES as readonly (string | undefined)[]).includes(t)

const SCOPE = /^#\/properties\/([^/]+)$/

export function scopeOf(field: string): string {
  return `#/properties/${field}`
}

export function fieldOfScope(scope: string | undefined): string | undefined {
  return scope ? SCOPE.exec(scope)?.[1] : undefined
}

/** defaultUischema：没有 Form 时平台的默认布局（第 5.10 节）。 */
export function defaultUischema(obj: ObjectResource | undefined): UIElement {
  return {
    type: 'VerticalLayout',
    elements: fieldsOf(obj)
      .filter((f) => !f.readOnly)
      .map((f) => ({ type: 'Control', scope: scopeOf(f.name) })),
  }
}

function usedFields(el: UIElement | undefined, out = new Set<string>()): Set<string> {
  if (!el) return out
  const f = fieldOfScope(el.scope)
  if (f) out.add(f)
  for (const c of el.elements ?? []) usedFields(c, out)
  return out
}

export function unusedFields(obj: ObjectResource | undefined, ui: UIElement | undefined): FieldInfo[] {
  const used = usedFields(ui)
  return fieldsOf(obj).filter((f) => !used.has(f.name))
}

export function elementAt(ui: UIElement | undefined, path: ElementPath): UIElement | undefined {
  let cur = ui
  for (const i of path) cur = cur?.elements?.[i]
  return cur
}

const UI: Path = ['spec', 'uischema']

function docPath(path: ElementPath): Path {
  return [...UI, ...path.flatMap((i) => ['elements', i])]
}

export function addElement(doc: YamlDoc, parent: ElementPath, el: UIElement, at?: number): void {
  const p = getAt(doc, docPath(parent)) as UIElement | undefined
  if (!p || !isLayout(p.type)) throw new Error('只能把元素加入布局')
  appendItem(doc, [...docPath(parent), 'elements'], el, at)
}

export function removeElement(doc: YamlDoc, path: ElementPath): void {
  if (path.length === 0) return
  removeItem(doc, [...docPath(path.slice(0, -1)), 'elements'], path.at(-1) as number)
}

export function moveElement(doc: YamlDoc, path: ElementPath, delta: number): void {
  if (path.length === 0) return
  const i = path.at(-1) as number
  moveItem(doc, [...docPath(path.slice(0, -1)), 'elements'], i, i + delta)
}

export function setElementProp(doc: YamlDoc, path: ElementPath, key: keyof UIElement, value: unknown): void {
  setAt(doc, [...docPath(path), key], value === '' ? undefined : value)
}

export function newForm(apiVersion: string, name: string, title: string, obj: ObjectResource): FormResource {
  return {
    apiVersion: apiVersion as FormResource['apiVersion'],
    kind: 'Form',
    metadata: { name, title },
    spec: { object: obj.metadata.name, purpose: ['create', 'edit'], uischema: defaultUischema(obj) },
  }
}
