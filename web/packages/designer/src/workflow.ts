// 流程设计（规格第 5.7 节，Open Workflow 1.1.0 的平台子集，第 5.7.1 节）。
// 任务列表是 [{<任务名>: <任务>}]；图中节点 = 任务，边 = 顺序、then 与 switch 分支。
import type { WorkflowResource } from '@zeokeel/schema-types'
import { isMap, isScalar, isSeq, type YAMLMap, type YAMLSeq } from 'yaml'
import type { YamlDoc } from './source.ts'
import { appendItem, getAt, moveItem, nodeAt, type Path, removeItem, setAt, uniqueName } from './yamledit.ts'

export type TaskType =
  | 'call_zeokeel'
  | 'call_http'
  | 'call_mcp'
  | 'call_other'
  | 'do'
  | 'emit'
  | 'for'
  | 'fork'
  | 'listen'
  | 'raise'
  | 'run_script'
  | 'run_workflow'
  | 'run_other'
  | 'set'
  | 'switch'
  | 'try'
  | 'wait'
  | 'unknown'

/** 平台支持程度（第 5.7.1 节）：mvp、p1、p2；unsupported 校验时报错。 */
export type Support = 'mvp' | 'p1' | 'p2' | 'unsupported'

type Task = Record<string, unknown>

export function taskType(task: Task | undefined): TaskType {
  if (!task || typeof task !== 'object') return 'unknown'
  if ('call' in task) {
    const c = String(task.call)
    if (c === 'zeokeel' || c.startsWith('zeokeel:')) return 'call_zeokeel'
    if (c === 'http') return 'call_http'
    if (c === 'mcp') return 'call_mcp'
    return 'call_other'
  }
  if ('run' in task) {
    const r = (task.run ?? {}) as Record<string, unknown>
    if ('script' in r) return 'run_script'
    if ('workflow' in r) return 'run_workflow'
    return 'run_other'
  }
  if ('for' in task) return 'for'
  if ('switch' in task) return 'switch'
  if ('try' in task) return 'try'
  if ('fork' in task) return 'fork'
  for (const k of ['set', 'raise', 'wait', 'emit', 'listen', 'do'] as const) if (k in task) return k
  return 'unknown'
}

export function taskSupport(t: TaskType): Support {
  switch (t) {
    case 'call_http':
    case 'run_script':
    case 'run_workflow':
    case 'fork':
      return 'p1'
    case 'call_mcp':
      return 'p2'
    case 'call_other':
    case 'run_other':
    case 'unknown':
      return 'unsupported'
    default:
      return 'mvp'
  }
}

/** 可在设计器中新建的任务类型（run: script 的平台写法尚未定义，只能在 YAML 视图中编辑）。 */
export const PALETTE: readonly TaskType[] = [
  'call_zeokeel',
  'set',
  'switch',
  'for',
  'try',
  'raise',
  'wait',
  'emit',
  'listen',
  'do',
  'call_http',
  'run_workflow',
  'fork',
]

const BASE_NAME: Partial<Record<TaskType, string>> = {
  call_zeokeel: 'call',
  call_http: 'http',
  for: 'loop',
  do: 'group',
  run_workflow: 'subflow',
}

/** taskTemplate 返回新建任务的初始内容。 */
export function taskTemplate(t: TaskType): Task {
  switch (t) {
    case 'call_zeokeel':
      return { call: 'zeokeel:1.0.0@default', with: { capability: '', args: {} } }
    case 'call_http':
      return { call: 'http', with: { method: 'get', endpoint: '' } }
    case 'set':
      return { set: {} }
    case 'switch':
      // biome-ignore lint/suspicious/noThenProperty: Open Workflow 的流程指令键名就是 then
      return { switch: [{ default: { then: 'continue' } }] }
    case 'for':
      // biome-ignore lint/suspicious/noTemplateCurlyInString: Open Workflow 运行时表达式 ${ … }，不是模板字符串
      return { for: { each: 'item', in: '${ input.items }' }, do: [] }
    case 'try':
      return { try: [], catch: { errors: {}, do: [] } }
    case 'raise':
      return {
        raise: { error: { type: 'https://serverlessworkflow.io/spec/1.0.0/errors/runtime', status: 500, title: '' } },
      }
    case 'wait':
      return { wait: { seconds: 10 } }
    case 'emit':
      return { emit: { event: { with: { type: '', data: {} } } } }
    case 'listen':
      return { listen: { to: { one: { with: { type: '' } } } } }
    case 'do':
      return { do: [] }
    case 'run_workflow':
      return { run: { workflow: { namespace: '', name: '', version: '1.0.0' } } }
    case 'fork':
      return { fork: { branches: [] } }
    default:
      return {}
  }
}

export interface TaskEntry {
  index: number
  name: string
  type: TaskType
  task: Task
  /** 任务内容的路径（[...列表路径, index, name]）。 */
  path: Path
}

function at(obj: unknown, path: Path): unknown {
  let cur = obj
  for (const k of path) {
    if (cur === null || typeof cur !== 'object') return undefined
    cur = (cur as Record<string | number, unknown>)[k]
  }
  return cur
}

/** taskList 返回 listPath 处的任务列表。 */
export function taskList(wf: WorkflowResource | undefined, listPath: Path): TaskEntry[] {
  const list = at(wf, listPath)
  if (!Array.isArray(list)) return []
  return list.flatMap((item, index) => {
    if (!item || typeof item !== 'object') return []
    const [name, task] = Object.entries(item as Record<string, Task>)[0] ?? []
    if (name === undefined) return []
    return [{ index, name, type: taskType(task), task: (task ?? {}) as Task, path: [...listPath, index, name] }]
  })
}

/** 任务中嵌套的子列表（do、for.do、try、catch.do、fork.branches）相对任务的路径。 */
export function childLists(t: TaskEntry): { key: string; path: Path }[] {
  switch (t.type) {
    case 'do':
    case 'for':
      return [{ key: 'do', path: [...t.path, 'do'] }]
    case 'try':
      return [
        { key: 'try', path: [...t.path, 'try'] },
        { key: 'catch', path: [...t.path, 'catch', 'do'] },
      ]
    case 'fork':
      return [{ key: 'branches', path: [...t.path, 'fork', 'branches'] }]
    default:
      return []
  }
}

export type Trigger =
  | { kind: 'none' }
  | { kind: 'cron'; cron: string }
  | { kind: 'event'; type: string; subject?: string; data?: Record<string, unknown> }

export function trigger(wf: WorkflowResource | undefined): Trigger {
  const s = (wf?.spec?.schedule ?? {}) as Record<string, unknown>
  if (typeof s.cron === 'string') return { kind: 'cron', cron: s.cron }
  const w = at(s, ['on', 'one', 'with']) as Record<string, unknown> | undefined
  if (w) {
    const t: Trigger = { kind: 'event', type: String(w.type ?? '') }
    if (typeof w.subject === 'string') t.subject = w.subject
    if (w.data && typeof w.data === 'object') t.data = w.data as Record<string, unknown>
    return t
  }
  return { kind: 'none' }
}

export function setTrigger(doc: YamlDoc, t: Trigger): void {
  if (t.kind !== 'event') {
    setAt(doc, ['spec', 'schedule'], t.kind === 'cron' ? { cron: t.cron } : undefined)
    return
  }
  const w: Record<string, unknown> = { type: t.type }
  if (t.subject) w.subject = t.subject
  if (t.data && Object.keys(t.data).length) w.data = t.data
  setAt(doc, ['spec', 'schedule'], { on: { one: { with: w } } })
}

export const START = '__start'
export const END = '__end'

export interface FlowNode {
  id: string
  label: string
  type: TaskType | 'start' | 'end'
  support?: Support
  /** 嵌套子任务数。 */
  children?: number
  conditional?: boolean
}

export interface FlowEdge {
  id: string
  source: string
  target: string
  label?: string
}

/** 流程指令（then）解析为目标节点；continue 为下一个任务。 */
function resolve(then: unknown, next: string, names: Set<string>): string | undefined {
  if (then === undefined || then === 'continue') return next
  if (then === 'end' || then === 'exit') return END
  const s = String(then)
  return names.has(s) ? s : undefined
}

export function flowGraph(wf: WorkflowResource | undefined, listPath: Path): { nodes: FlowNode[]; edges: FlowEdge[] } {
  const tasks = taskList(wf, listPath)
  const names = new Set(tasks.map((t) => t.name))
  const nodes: FlowNode[] = [{ id: START, label: START, type: 'start' }]
  const first = tasks[0]?.name ?? END
  const edges: FlowEdge[] = [{ id: `${START}->${first}`, source: START, target: first }]
  tasks.forEach((t, i) => {
    const next = tasks[i + 1]?.name ?? END
    const node: FlowNode = { id: t.name, label: t.name, type: t.type, support: taskSupport(t.type) }
    const children = childLists(t).reduce((n, c) => n + taskList(wf, c.path).length, 0)
    if (childLists(t).length) node.children = children
    if (t.task.if !== undefined) node.conditional = true
    nodes.push(node)
    if (t.type === 'raise') return
    if (t.type === 'switch' && Array.isArray(t.task.switch)) {
      for (const c of t.task.switch as Record<string, Record<string, unknown>>[]) {
        const [cname, body] = Object.entries(c ?? {})[0] ?? []
        if (cname === undefined) continue
        const target = resolve(body?.then, next, names)
        if (target) edges.push({ id: `${t.name}->${target}#${cname}`, source: t.name, target, label: cname })
      }
      return
    }
    const target = resolve(t.task.then, next, names)
    if (target) edges.push({ id: `${t.name}->${target}`, source: t.name, target })
  })
  nodes.push({ id: END, label: END, type: 'end' })
  return { nodes, edges }
}

// ---------- 编辑 ----------

function listNames(doc: YamlDoc, listPath: Path): string[] {
  const s = nodeAt(doc, listPath)
  if (!isSeq(s)) return []
  return (s as YAMLSeq).items.map((it) => {
    const m = it as YAMLMap
    const k = isMap(m) ? m.items[0]?.key : undefined
    return String(isScalar(k) ? k.value : k)
  })
}

/** addTask 在 after 之后（省略时追加到末尾）插入新任务，返回任务名。 */
export function addTask(doc: YamlDoc, listPath: Path, type: TaskType, after?: string): string {
  const names = listNames(doc, listPath)
  const name = uniqueName(BASE_NAME[type] ?? type, names)
  const at = after === undefined ? undefined : names.indexOf(after) + 1
  appendItem(doc, listPath, { [name]: taskTemplate(type) }, at)
  return name
}

/** 修改同一列表中所有指向 from 的 then（任务级与 switch 分支）。 */
function rewriteThen(doc: YamlDoc, listPath: Path, from: string, to: string): void {
  listNames(doc, listPath).forEach((n, i) => {
    const p = [...listPath, i, n]
    if (getAt(doc, [...p, 'then']) === from) setAt(doc, [...p, 'then'], to)
    const sw = getAt(doc, [...p, 'switch'])
    if (Array.isArray(sw)) {
      sw.forEach((c, j) => {
        const cname = Object.keys(c ?? {})[0]
        if (cname !== undefined && getAt(doc, [...p, 'switch', j, cname, 'then']) === from) {
          setAt(doc, [...p, 'switch', j, cname, 'then'], to)
        }
      })
    }
  })
}

export function renameTask(doc: YamlDoc, listPath: Path, index: number, to: string): void {
  const names = listNames(doc, listPath)
  const from = names[index]
  if (from === undefined || from === to) return
  if (!to || names.includes(to)) throw new Error(`任务 ${to} 已存在`)
  if (['continue', 'exit', 'end'].includes(to)) throw new Error(`${to} 是流程指令，不能作为任务名`)
  const item = nodeAt(doc, [...listPath, index]) as YAMLMap
  const pair = item.items[0]
  if (pair && isScalar(pair.key)) pair.key.value = to
  rewriteThen(doc, listPath, from, to)
}

export function removeTask(doc: YamlDoc, listPath: Path, index: number): void {
  const name = listNames(doc, listPath)[index]
  if (name === undefined) return
  removeItem(doc, listPath, index)
  rewriteThen(doc, listPath, name, 'continue')
}

export function moveTask(doc: YamlDoc, listPath: Path, from: number, to: number): void {
  moveItem(doc, listPath, from, to)
}

/** setTaskProp 设置任务内的属性（rel 相对任务内容）；undefined 删除。 */
export function setTaskProp(doc: YamlDoc, taskPath: Path, rel: Path, value: unknown): void {
  setAt(doc, [...taskPath, ...rel], value)
}

/** replaceTask 用新内容整体替换任务（例如修改 YAML 片段后）。 */
export function replaceTask(doc: YamlDoc, taskPath: Path, task: Task): void {
  setAt(doc, taskPath, task)
}

/** addSwitchCase 为 switch 任务新增分支（when 默认恒真，需要用户修改）。 */
export function addSwitchCase(doc: YamlDoc, taskPath: Path, then: string): string {
  const cases = (getAt(doc, [...taskPath, 'switch']) as Record<string, unknown>[] | undefined) ?? []
  const taken = cases.map((c) => Object.keys(c ?? {})[0] ?? '')
  let n = cases.length + 1
  while (taken.includes(`case${n}`)) n++
  const name = `case${n}`
  // biome-ignore lint/suspicious/noTemplateCurlyInString: Open Workflow 运行时表达式 ${ … }
  appendItem(doc, [...taskPath, 'switch'], { [name]: { when: '${ true }', then } })
  return name
}

/** connectTasks：在图上从 source 连到 target。switch 新增分支；其他任务写 then（连到自然后继时删除 then）。 */
export function connectTasks(doc: YamlDoc, listPath: Path, source: string, target: string): void {
  const names = listNames(doc, listPath)
  const i = names.indexOf(source)
  if (i < 0 || target === START || target === source) return
  const p = [...listPath, i, source]
  const then = target === END ? 'end' : target
  if (getAt(doc, [...p, 'switch']) !== undefined) {
    addSwitchCase(doc, p, then)
    return
  }
  const natural = names[i + 1] ?? END
  setAt(doc, [...p, 'then'], target === natural ? undefined : then)
}

/** setWorkflowName 修改 metadata.name，同时同步 document.name（第 5.7 节第 4 条）。 */
export function setWorkflowName(doc: YamlDoc, name: string): void {
  setAt(doc, ['metadata', 'name'], name)
  setAt(doc, ['spec', 'document', 'name'], name.replace(/_/g, '-'))
}

export function newWorkflow(apiVersion: string, app: string, name: string, title: string): WorkflowResource {
  return {
    apiVersion: apiVersion as WorkflowResource['apiVersion'],
    kind: 'Workflow',
    metadata: { name, title },
    spec: {
      document: { dsl: '1.1.0', namespace: app, name: name.replace(/_/g, '-'), version: '1.0.0' },
      evaluate: { language: 'cel' },
      do: [],
    },
  }
}
