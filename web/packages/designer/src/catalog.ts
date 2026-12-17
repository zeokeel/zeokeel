// 资源目录与新建资源（规格第 5.3 节）。
import type { ObjectResource } from '@zeokeel/schema-types'
import { newApproval } from './approval.ts'
import { newForm } from './form.ts'
import { checkName, type NameKind } from './names.ts'
import { newNavigation } from './navigation.ts'
import { newObject } from './object.ts'
import { addResource, listResources, type ResourceEntry, type YamlDoc } from './source.ts'
import { newView, type ViewType } from './view.ts'
import { newWorkflow } from './workflow.ts'
import { getAt, setAt } from './yamledit.ts'

/** 有可视化设计器的 kind（其余 kind 只能在 YAML 视图中编辑）。 */
export const DESIGNABLE_KINDS = ['Object', 'Workflow', 'Approval', 'Form', 'View', 'Navigation'] as const
export type DesignableKind = (typeof DESIGNABLE_KINDS)[number]

export const isDesignable = (k: string): k is DesignableKind => (DESIGNABLE_KINDS as readonly string[]).includes(k)

export interface CatalogGroup {
  kind: string
  items: ResourceEntry[]
}

export function catalog(resources: readonly ResourceEntry[]): CatalogGroup[] {
  const groups = new Map<string, ResourceEntry[]>()
  for (const r of resources) groups.set(r.kind, [...(groups.get(r.kind) ?? []), r])
  const kinds = [...groups.keys()].sort((a, b) => {
    const ia = DESIGNABLE_KINDS.indexOf(a as DesignableKind)
    const ib = DESIGNABLE_KINDS.indexOf(b as DesignableKind)
    return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib)
  })
  return kinds.map((kind) => ({ kind, items: groups.get(kind) ?? [] }))
}

/** resourceOptions：某个 kind 的资源作为选择框选项，按显示名列出（不向构建者展示程序名）。 */
export function resourceOptions(
  resources: readonly ResourceEntry[],
  kind: string,
): Array<{ value: string; label: string }> {
  return resources
    .filter((r) => r.kind === kind)
    .map((r) => ({ value: r.name, label: (r.value.metadata as { title?: string } | undefined)?.title || r.name }))
}

const DEFAULT_API_VERSION = 'paas.example.com/v1'

/** apiVersionOf 取已有资源的 apiVersion：保存时平台会改写为本部署的组名（第 5.2.4 节），这里沿用即可。 */
export function apiVersionOf(resources: readonly ResourceEntry[]): string {
  for (const r of resources) {
    const v = r.value.apiVersion
    if (typeof v === 'string' && v.includes('/')) return v
  }
  return DEFAULT_API_VERSION
}

function appKey(resources: readonly ResourceEntry[]): string {
  return resources.find((r) => r.kind === 'Application')?.name ?? ''
}

const NAME_KIND: Record<string, NameKind> = { Object: 'object', Approval: 'approval', Role: 'role' }

export interface NewResourceInput {
  name: string
  title: string
  /** Form、View、Approval 所属的对象。 */
  object?: string
  viewType?: ViewType
}

/** createResource 新建一个资源并追加到源文本末尾。 */
export function createResource(
  text: string,
  kind: DesignableKind,
  input: NewResourceInput,
): { text: string; name: string } {
  const rs = listResources(text)
  const err = checkName(NAME_KIND[kind] ?? 'resource', input.name)
  if (err) throw new Error(err === 'reserved' ? `${input.name} 是保留名` : `${input.name} 不符合 api_name 规则`)
  if (rs.some((r) => r.kind === kind && r.name === input.name)) throw new Error(`${kind} ${input.name} 已存在`)
  const av = apiVersionOf(rs)
  const obj = rs.find((r) => r.kind === 'Object' && r.name === input.object)?.value as unknown as
    | ObjectResource
    | undefined
  let res: unknown
  switch (kind) {
    case 'Object':
      res = newObject(av, input.name, input.title)
      break
    case 'Workflow':
      res = newWorkflow(av, appKey(rs), input.name, input.title)
      break
    case 'Approval':
      res = newApproval(av, input.name, input.title, input.object ?? '')
      break
    case 'Form':
      if (!obj) throw new Error('请选择对象')
      res = newForm(av, input.name, input.title, obj)
      break
    case 'View':
      if (!obj) throw new Error('请选择对象')
      res = newView(av, input.name, input.title, obj, input.viewType)
      break
    case 'Navigation': {
      if (rs.some((r) => r.kind === 'Navigation')) throw new Error('每个应用只有一个 Navigation')
      const nav = newNavigation(
        av,
        rs.filter((r) => r.kind === 'Object').map((r) => r.name),
      )
      nav.metadata = { name: input.name, title: input.title }
      res = nav
      break
    }
  }
  return { text: addResource(text, res), name: input.name }
}

/** renameResource 修改 metadata.name（metadata.id 不变，第 5.3.1 节）；Workflow 同步 document.name。 */
export function renameResource(doc: YamlDoc, name: string): void {
  setAt(doc, ['metadata', 'name'], name)
  if (getAt(doc, ['kind']) === 'Workflow' && doc.hasIn(['spec', 'document'])) {
    setAt(doc, ['spec', 'document', 'name'], name.replace(/_/g, '-'))
  }
}

export function setMetadata(doc: YamlDoc, key: 'title' | 'description', value: string): void {
  setAt(doc, ['metadata', key], value === '' ? undefined : value)
}
