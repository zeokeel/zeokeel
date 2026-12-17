// 状态机设计（规格第 5.5.7 节）：节点 = 状态字段的枚举选项，边 = 流转。
import type { ObjectResource, ObjectTypes } from '@zeokeel/schema-types'
import { isSeq, type YAMLSeq } from 'yaml'
import { checkName } from './names.ts'
import { type EnumOption, enumOptions, logicalType, setEnumOptions } from './object.ts'
import type { YamlDoc } from './source.ts'
import { appendItem, getAt, nodeAt, type Path, removeItem, setAt, uniqueName } from './yamledit.ts'

export type Transition = ObjectTypes.Transition

const SM: Path = ['spec', 'stateMachine']
const TR: Path = [...SM, 'transitions']

export function smStates(obj: ObjectResource | undefined): EnumOption[] {
  const field = obj?.spec?.stateMachine?.field
  if (!field) return []
  return enumOptions(obj?.spec?.schema?.properties?.[field])
}

/** expandFrom 展开 "*"：除 to 以外的全部状态。 */
export function expandFrom(t: Pick<Transition, 'from' | 'to'>, states: readonly string[]): string[] {
  const out = new Set<string>()
  for (const f of t.from ?? []) {
    if (f !== '*') {
      out.add(f)
      continue
    }
    for (const s of states) if (s !== t.to) out.add(s)
  }
  return [...out]
}

/** unreachableStates 返回从 initial 不可达的状态（第 5.16 节第 7 步：警告）。 */
export function unreachableStates(obj: ObjectResource | undefined): string[] {
  const sm = obj?.spec?.stateMachine
  if (!sm) return []
  const states = smStates(obj).map((s) => s.value)
  const seen = new Set<string>([sm.initial])
  const queue = [sm.initial]
  while (queue.length) {
    const cur = queue.shift() as string
    for (const t of sm.transitions ?? []) {
      if (!expandFrom(t, states).includes(cur) || seen.has(t.to)) continue
      seen.add(t.to)
      queue.push(t.to)
    }
  }
  return states.filter((s) => !seen.has(s))
}

export interface SmNode {
  id: string
  title: string
  initial: boolean
  unreachable: boolean
}

export interface SmEdge {
  id: string
  source: string
  target: string
  /** 流转在 transitions 中的序号。 */
  transition: number
  label: string
  wildcard: boolean
  guarded: boolean
}

export function smGraph(obj: ObjectResource | undefined): { nodes: SmNode[]; edges: SmEdge[] } {
  const sm = obj?.spec?.stateMachine
  if (!sm) return { nodes: [], edges: [] }
  const states = smStates(obj)
  const values = states.map((s) => s.value)
  const unreachable = new Set(unreachableStates(obj))
  const nodes = states.map((s) => ({
    id: s.value,
    title: s.title,
    initial: s.value === sm.initial,
    unreachable: unreachable.has(s.value),
  }))
  const edges: SmEdge[] = []
  ;(sm.transitions ?? []).forEach((t, i) => {
    const wildcard = (t.from ?? []).includes('*')
    for (const f of expandFrom(t, values)) {
      edges.push({
        id: `t${i}:${f}`,
        source: f,
        target: t.to,
        transition: i,
        label: t.title ?? t.name,
        wildcard,
        guarded: Boolean(t.guard || t.approval),
      })
    }
  })
  return { nodes, edges }
}

function transitions(doc: YamlDoc): Transition[] {
  return (getAt(doc, TR) as Transition[] | undefined) ?? []
}

function stateField(doc: YamlDoc): string {
  const f = getAt(doc, [...SM, 'field'])
  if (typeof f !== 'string') throw new Error('对象没有状态机')
  return f
}

function stateOptions(doc: YamlDoc): EnumOption[] {
  return enumOptions(getAt(doc, ['spec', 'schema', 'properties', stateField(doc)]) as ObjectTypes.Schema1)
}

function assertTransitionName(doc: YamlDoc, name: string, self?: number): void {
  const err = checkName('transition', name)
  if (err) throw new Error(err === 'reserved' ? `流转名 ${name} 是保留名` : `流转名 ${name} 不符合 api_name 规则`)
  if (transitions(doc).some((t, i) => i !== self && t.name === name)) throw new Error(`流转 ${name} 已存在`)
}

/** addTransition 连线 from → to 时新建流转，返回新流转的序号。 */
export function addTransition(doc: YamlDoc, from: string, to: string): number {
  const ts = transitions(doc)
  const title = stateOptions(doc).find((s) => s.value === to)?.title ?? to
  const name = uniqueName(
    `to_${to}`.slice(0, 48),
    ts.map((t) => t.name),
  )
  appendItem(doc, TR, { name, title, from: [from], to })
  const seq = nodeAt(doc, TR) as YAMLSeq
  const item = seq.items.at(-1) as { flow?: boolean } | undefined
  if (item) item.flow = false
  return ts.length
}

export type TransitionPatch = Partial<Transition>

/** updateTransition 修改流转；值为 undefined、空字符串或空数组时删除该键。 */
export function updateTransition(doc: YamlDoc, index: number, patch: TransitionPatch): void {
  if (patch.name !== undefined) assertTransitionName(doc, patch.name, index)
  for (const [k, v] of Object.entries(patch)) {
    const empty = v === undefined || v === '' || (Array.isArray(v) && v.length === 0)
    setAt(doc, [...TR, index, k], empty ? undefined : v)
  }
}

export function removeTransition(doc: YamlDoc, index: number): void {
  removeItem(doc, TR, index)
}

/** setInitial 设置初始状态。 */
export function setInitial(doc: YamlDoc, state: string): void {
  setAt(doc, [...SM, 'initial'], state)
}

/** addState 向状态字段追加一个枚举选项。 */
export function addState(doc: YamlDoc, value: string, title: string): void {
  const opts = stateOptions(doc)
  if (opts.some((o) => o.value === value)) throw new Error(`状态 ${value} 已存在`)
  setEnumOptions(doc, ['spec', 'schema', 'properties', stateField(doc)], [...opts, { value, title }])
}

/** removeState 删除状态：初始状态不能删除；指向它的流转删除，from 中移除它（from 变空的流转也删除）。 */
export function removeState(doc: YamlDoc, value: string): void {
  if (getAt(doc, [...SM, 'initial']) === value) throw new Error('不能删除初始状态')
  const opts = stateOptions(doc).filter((o) => o.value !== value)
  setEnumOptions(doc, ['spec', 'schema', 'properties', stateField(doc)], opts)
  const seq = nodeAt(doc, TR)
  if (!isSeq(seq)) return
  const ts = transitions(doc)
  for (let i = ts.length - 1; i >= 0; i--) {
    const t = ts[i] as Transition
    const from = (t.from ?? []).filter((f) => f !== value)
    if (t.to === value || from.length === 0) removeItem(doc, TR, i)
    else if (from.length !== t.from.length) setAt(doc, [...TR, i, 'from'], from)
  }
}

/** enableStateMachine 以 enum 字段启用状态机，初始状态取第一个选项。 */
export function enableStateMachine(doc: YamlDoc, field: string): void {
  const f = getAt(doc, ['spec', 'schema', 'properties', field]) as ObjectTypes.Schema1 | undefined
  if (!f || logicalType(f) !== 'enum') throw new Error('状态字段必须是 enum 类型')
  const first = enumOptions(f)[0]
  if (!first) throw new Error('状态字段没有选项')
  setAt(doc, SM, { field, initial: first.value, transitions: [] })
}

export function disableStateMachine(doc: YamlDoc): void {
  setAt(doc, SM, undefined)
}
