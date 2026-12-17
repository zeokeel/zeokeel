// 角色权限矩阵（第 12.2 节 "角色与权限"、第 14.7 节第 3 步、第 8.4–8.5 节）：角色 × 对象 × 查看 / 新建 / 编辑 / 删除，
// 数据范围：全部 / 本部门 / 下属 / 本人。矩阵由 Role.spec.permissions 推导；编辑经 yaml Document API 写回草稿源文本，
// 只改动涉及的条目（多对象条目先按对象拆分），注释与键顺序保持不变。
// 矩阵表达不了的部分（"*"、自定义行条件、字段限制、动作条件、其他动作）原样保留，在 "高级" 的 DSL 编辑器中修改。
import {
  addResource,
  apiVersionOf,
  appendItem,
  checkName,
  editResource,
  getAt,
  listResources,
  nodeAt,
  type ResourceEntry,
  removeItem,
  setAt,
  type YamlDoc,
} from '@zeokeel/designer'

export const MATRIX_ACTIONS = ['read', 'create', 'update', 'delete'] as const
export type MatrixAction = (typeof MATRIX_ACTIONS)[number]

/** 矩阵中可选的数据范围（第 8.5 节）；条目的 rows 不是其中之一时为 custom。 */
export const MATRIX_SCOPES = ['all', 'department', 'subordinates', 'owner'] as const
export type MatrixScope = (typeof MATRIX_SCOPES)[number]
export type CellScope = MatrixScope | 'custom'

export interface PermCell {
  actions: Record<MatrixAction, boolean>
  scope: CellScope
  /** 有 objects 或 actions 为 "*" 的条目覆盖该对象：只能在高级中编辑。 */
  locked: boolean
  /** 有字段限制、动作条件或矩阵以外的动作（矩阵编辑时保留）。 */
  extra: boolean
}

export interface MatrixRole {
  name: string
  title: string
}
export interface MatrixObject {
  name: string
  title: string
}

export interface PermissionMatrix {
  roles: MatrixRole[]
  objects: MatrixObject[]
  cell: (role: string, object: string) => PermCell
}

interface Entry {
  objects?: unknown
  actions?: unknown
  rows?: unknown
  fields?: unknown
  when?: unknown
}

const titleOf = (r: ResourceEntry) => {
  const t = (r.value.metadata as { title?: unknown } | undefined)?.title
  return typeof t === 'string' && t !== '' ? t : r.name
}

const entriesOf = (r: ResourceEntry | undefined): Entry[] => {
  const p = (r?.value.spec as { permissions?: unknown } | undefined)?.permissions
  return Array.isArray(p) ? (p.filter((e) => e && typeof e === 'object') as Entry[]) : []
}

const strList = (v: unknown): string[] =>
  Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : typeof v === 'string' ? [v] : []

const coversAll = (e: Entry) => strList(e.objects).includes('*')
const covers = (e: Entry, object: string) => coversAll(e) || strList(e.objects).includes(object)

/** 条目 rows 对应的矩阵范围：省略为 all；单个 {scope: all|department|subordinates|owner} 为该范围；其余为 custom。 */
function scopeOfRows(rows: unknown): CellScope {
  if (rows === undefined || rows === null) return 'all'
  if (!Array.isArray(rows) || rows.length !== 1) return 'custom'
  const r = rows[0] as Record<string, unknown> | undefined
  if (!r || typeof r !== 'object' || Object.keys(r).length !== 1) return 'custom'
  return (MATRIX_SCOPES as readonly unknown[]).includes(r.scope) ? (r.scope as MatrixScope) : 'custom'
}

function cellOf(entries: readonly Entry[], object: string): PermCell {
  const actions = { read: false, create: false, update: false, delete: false }
  let locked = false
  let extra = false
  const scopes = new Set<CellScope>()
  for (const e of entries) {
    if (!covers(e, object)) continue
    const acts = strList(e.actions)
    if (coversAll(e) || acts.includes('*')) locked = true
    for (const a of MATRIX_ACTIONS) if (acts.includes('*') || acts.includes(a)) actions[a] = true
    if (e.fields !== undefined || e.when !== undefined) extra = true
    if (acts.some((a) => a !== '*' && !(MATRIX_ACTIONS as readonly string[]).includes(a))) extra = true
    // 数据范围对 create 无意义（第 8.4 节）：只看授予其他动作的条目
    if (acts.some((a) => a !== 'create')) scopes.add(scopeOfRows(e.rows))
  }
  const scope: CellScope = scopes.size === 0 ? 'all' : scopes.size === 1 ? ([...scopes][0] ?? 'all') : 'custom'
  return { actions, scope, locked, extra }
}

/** permissionMatrix 由草稿源文本推导权限矩阵（只含 DSL 中定义的角色；内置 admin 拥有全部权限，不在矩阵中）。 */
export function permissionMatrix(source: string): PermissionMatrix {
  const rs = listResources(source)
  const roles = rs.filter((r) => r.kind === 'Role' && r.name !== '')
  const byName = new Map(roles.map((r) => [r.name, entriesOf(r)]))
  return {
    roles: roles.map((r) => ({ name: r.name, title: titleOf(r) })),
    objects: rs.filter((r) => r.kind === 'Object' && r.name !== '').map((r) => ({ name: r.name, title: titleOf(r) })),
    cell: (role, object) => cellOf(byName.get(role) ?? [], object),
  }
}

const PERMS = ['spec', 'permissions'] as const
const at = (i: number, ...rest: (string | number)[]) => [...PERMS, i, ...rest]

function roleIndex(source: string, role: string): number {
  const r = listResources(source).find((x) => x.kind === 'Role' && x.name === role)
  if (!r) throw new Error(`角色 ${role} 不存在`)
  return r.index
}

const entryCount = (doc: YamlDoc) => {
  const v = getAt(doc, PERMS)
  return Array.isArray(v) ? v.length : 0
}
const entryAt = (doc: YamlDoc, i: number) => (getAt(doc, at(i)) ?? {}) as Entry

/** 新建的短列表用流式写法（[a, b]），与手写 DSL 一致。 */
function flowSeqs(doc: YamlDoc, i: number) {
  for (const k of ['objects', 'actions']) {
    // 序列节点（YAMLSeq）：console 不直接依赖 yaml，按结构判断
    const n = nodeAt(doc, at(i, k)) as { items?: unknown; flow?: boolean } | undefined
    if (n && Array.isArray(n.items)) n.flow = true
  }
}

/** isolate 把覆盖 object 的多对象条目拆分：原条目去掉 object，紧随其后插入只含 object 的副本（含 rows、fields、when）。 */
function isolate(doc: YamlDoc, object: string) {
  for (let i = entryCount(doc) - 1; i >= 0; i--) {
    const e = entryAt(doc, i)
    const objs = strList(e.objects)
    if (coversAll(e) || !objs.includes(object) || objs.length === 1) continue
    const k = objs.indexOf(object)
    removeItem(doc, at(i, 'objects'), k)
    appendItem(doc, PERMS, { ...e, objects: [object] }, i + 1)
    flowSeqs(doc, i + 1)
  }
}

function assertEditable(cell: PermCell) {
  if (cell.locked) throw new Error('该权限由 "*" 条目授予，请在高级的 DSL 编辑器中修改')
}

/** setPermission 授予或撤销角色对对象的一个动作。 */
export function setPermission(
  source: string,
  role: string,
  object: string,
  action: MatrixAction,
  granted: boolean,
): string {
  const cell = permissionMatrix(source).cell(role, object)
  if (cell.actions[action] === granted) return source
  assertEditable(cell)
  return editResource(source, roleIndex(source, role), (doc) => {
    if (!granted) {
      isolate(doc, object)
      for (let i = entryCount(doc) - 1; i >= 0; i--) {
        const e = entryAt(doc, i)
        if (!covers(e, object)) continue
        const acts = strList(e.actions)
        const k = acts.indexOf(action)
        if (k < 0) continue
        if (acts.length === 1) removeItem(doc, PERMS, i)
        else removeItem(doc, at(i, 'actions'), k)
      }
      return
    }
    // 授予：优先追加到只含该对象、没有动作条件与自定义范围的条目
    const n = entryCount(doc)
    for (let i = 0; i < n; i++) {
      const e = entryAt(doc, i)
      const objs = strList(e.objects)
      if (objs.length !== 1 || objs[0] !== object || e.when !== undefined) continue
      if (cell.scope !== 'custom' && scopeOfRows(e.rows) !== cell.scope) continue
      appendItem(doc, at(i, 'actions'), action)
      return
    }
    const entry: Record<string, unknown> = { objects: [object], actions: [action] }
    if (cell.scope !== 'all' && cell.scope !== 'custom') entry.rows = [{ scope: cell.scope }]
    if (!Array.isArray(getAt(doc, PERMS))) setAt(doc, PERMS, [])
    appendItem(doc, PERMS, entry)
    flowSeqs(doc, n)
  })
}

/** setScope 修改角色对对象的数据范围（all 删除 rows）。自定义范围与锁定的单元格不可修改。 */
export function setScope(source: string, role: string, object: string, scope: MatrixScope): string {
  const cell = permissionMatrix(source).cell(role, object)
  assertEditable(cell)
  if (cell.scope === 'custom') throw new Error('该对象使用自定义数据范围，请在高级的 DSL 编辑器中修改')
  if (cell.scope === scope) return source
  return editResource(source, roleIndex(source, role), (doc) => {
    isolate(doc, object)
    for (let i = 0; i < entryCount(doc); i++) {
      const e = entryAt(doc, i)
      if (!covers(e, object) || strList(e.actions).every((a) => a === 'create')) continue
      setAt(doc, at(i, 'rows'), scope === 'all' ? undefined : [{ scope }])
    }
  })
}

/** addRole 新建角色（没有权限条目；在矩阵中勾选授予）。 */
export function addRole(source: string, name: string, title: string): string {
  const err = checkName('role', name)
  if (err) throw new Error(err === 'reserved' ? `${name} 是保留名` : `${name} 不符合命名规则`)
  const rs = listResources(source)
  if (rs.some((r) => r.kind === 'Role' && r.name === name)) throw new Error(`角色 ${name} 已存在`)
  return addResource(source, {
    apiVersion: apiVersionOf(rs),
    kind: 'Role',
    metadata: { name, title },
    spec: { permissions: [] },
  })
}
