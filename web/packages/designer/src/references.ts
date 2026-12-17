// 跨资源字段改名：对象内（renameField）之外，同步更新其他资源中对该字段的引用（第 5.3.1 节改名保持稳定 ID）。
// 覆盖：CEL 中的 self. / oldSelf. / child.、父对象的反向关系与汇总、表单 scope、视图配置、审批、
// 角色权限条目、流程中对该对象能力的调用参数与事件数据匹配、过账与单据转换（ADR-065、066）。CEL 基于 AST 改写（字符串字面量不动）。
import { Environment } from '@marcbachmann/cel-js'
import { isMap, isScalar, isSeq, type Node, parseDocument, visit } from 'yaml'
import { renameField } from './object.ts'
import { editResource, listResources, type ResourceEntry, resourceText, type YamlDoc } from './source.ts'
import { getAt, nodeAt } from './yamledit.ts'

const esc = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

const celEnv = new Environment({ enableOptionalTypes: true })

interface Ast {
  op: string
  args: unknown
  range: { start: number; end: number }
}
const isAst = (x: unknown): x is Ast => !!x && typeof x === 'object' && 'op' in x && 'range' in x

/**
 * renameCel 把表达式中 <根变量>.<from>（含 .?from 与 ['from']）改为 to：解析为 AST，只替换根变量
 * 直接成员上的字段标识符，按源码位置原位修改（保留格式，字符串字面量不动）。解析失败时原样返回。
 */
export function renameCel(expr: string, roots: readonly string[], from: string, to: string): string {
  if (!expr.includes(from)) return expr
  let ast: unknown
  try {
    ast = celEnv.parse(expr).ast
  } catch {
    return expr
  }
  const edits: { start: number; end: number; text: string }[] = []
  const isRoot = (n: unknown) => isAst(n) && n.op === 'id' && roots.includes(n.args as string)
  const walk = (n: unknown): void => {
    if (Array.isArray(n)) {
      for (const x of n) walk(x)
      return
    }
    if (!isAst(n)) {
      // map 条目等非节点对象
      if (n && typeof n === 'object') for (const v of Object.values(n)) walk(v)
      return
    }
    const args = n.args as unknown[]
    if ((n.op === '.' || n.op === '.?') && args[1] === from && isRoot(args[0])) {
      const end = n.range.end
      if (expr.slice(end - from.length, end) === from) edits.push({ start: end - from.length, end, text: to })
    }
    if ((n.op === '[]' || n.op === '[?]') && isRoot(args[0])) {
      const k = args[1]
      if (isAst(k) && k.op === 'value' && k.args === from) {
        const lit = expr.slice(k.range.start, k.range.end)
        const q = lit[0]
        if ((q === "'" || q === '"') && lit === `${q}${from}${q}`)
          edits.push({ start: k.range.start + 1, end: k.range.end - 1, text: to })
      }
    }
    if (n.op !== 'value' && n.op !== 'id') walk(n.args)
  }
  walk(ast)
  let out = expr
  for (const e of edits.sort((x, y) => y.start - x.start)) out = out.slice(0, e.start) + e.text + out.slice(e.end)
  return out
}

/** 对 node 下所有字符串值（不含键）调用 fn。 */
function mapValues(node: unknown, fn: (s: string) => string): void {
  if (!node || typeof node !== 'object') return
  visit(node as Node, {
    Scalar(key, n) {
      if (key === 'key' || typeof n.value !== 'string') return
      const v = fn(n.value)
      if (v !== n.value) n.value = v
    },
  })
}

const FIELD_KEYS = new Set(['field', 'groupBy', 'startField', 'endField', 'titleField'])
const FIELD_LIST_KEYS = new Set(['columns', 'quickFilters', 'card', 'fields', 'groupBy', 'deny', 'readOnly'])

/** 对 node 下按字段名引用的位置改名：键为 field 等的值、键为 columns 等的列表中的字符串项。 */
function renameFieldValues(node: unknown, from: string, to: string): void {
  if (!node || typeof node !== 'object') return
  visit(node as Node, {
    Pair(_, pair) {
      const k = isScalar(pair.key) ? String(pair.key.value) : ''
      const v = pair.value
      if (FIELD_KEYS.has(k) && isScalar(v) && v.value === from) v.value = to
      if (FIELD_LIST_KEYS.has(k) && isSeq(v)) {
        for (const it of v.items) if (isScalar(it) && it.value === from) it.value = to
      }
    },
  })
}

const SELF = ['self', 'oldSelf']

/**
 * renameFieldEverywhere 把对象 object 的字段 from 改名为 to，并更新整份源文本中对它的引用。
 * 新名不合法或已存在时抛错（原文不变）。
 */
export function renameFieldEverywhere(text: string, object: string, from: string, to: string): string {
  if (from === to) return text
  const rs = listResources(text)
  const target = rs.find((r) => r.kind === 'Object' && r.name === object)
  if (!target) throw new Error(`对象 ${object} 不存在`)
  const app = rs.find((r) => r.kind === 'Application')?.name
  const cel = (vars: readonly string[]) => (s: string) => renameCel(s, vars, from, to)

  let out = editResource(text, target.index, (d) => {
    renameField(d, from, to)
    mapValues(d.contents, cel(SELF))
  })
  for (const r of rs) {
    if (r.index === target.index) continue
    const fn = rewriter(r, object, from, to, app, cel, rs)
    if (fn) out = editResource(out, r.index, fn)
  }
  return out
}

type Cel = (vars: readonly string[]) => (s: string) => string

function specObject(r: ResourceEntry): string | undefined {
  const o = (r.value.spec as { object?: unknown } | undefined)?.object
  return typeof o === 'string' ? o : undefined
}

function rewriter(
  r: ResourceEntry,
  object: string,
  from: string,
  to: string,
  app: string | undefined,
  cel: Cel,
  rs: readonly ResourceEntry[],
): ((d: YamlDoc) => void) | undefined {
  switch (r.kind) {
    case 'Posting':
    case 'Conversion':
      return (d) => rewriteDocFlow(d, r.kind, rs, object, from, to, cel)
    case 'Object':
      return (d) => rewriteParent(d, object, from, to, cel)
    case 'Form':
      if (specObject(r) !== object) return undefined
      return (d) => {
        const scope = new RegExp(`^#/properties/${esc(from)}(?=/|$)`)
        mapValues(nodeAt(d, ['spec', 'uischema']), (s) => cel(SELF)(s).replace(scope, `#/properties/${to}`))
      }
    case 'View':
      if (specObject(r) !== object) return undefined
      return (d) => renameFieldValues(nodeAt(d, ['spec']), from, to)
    case 'Approval':
      if (specObject(r) !== object) return undefined
      return (d) => {
        renameFieldValues(nodeAt(d, ['spec', 'steps']), from, to)
        mapValues(nodeAt(d, ['spec', 'steps']), cel(SELF))
      }
    case 'Role':
      return (d) => rewriteRole(d, object, from, to, cel)
    case 'Workflow':
      return app ? (d) => rewriteWorkflow(d, app, object, from, to) : undefined
    default:
      return undefined
  }
}

/**
 * 角色权限条目：只属于该对象的条目原位改名；多个对象共用的条目引用该字段时，从中去掉该对象并追加
 * 一份只属于该对象、已改名的副本（其余对象的字段名不变）；"*" 条目无法拆分，在字段列表中追加新名
 * （deny / readOnly 只会更严格；CEL 与 rows.field 不变）。
 */
function rewriteRole(d: YamlDoc, object: string, from: string, to: string, cel: Cel): void {
  const base = ['spec', 'permissions']
  const ps = (getAt(d, base) as { objects?: unknown }[] | undefined) ?? []
  const seq = nodeAt(d, base)
  if (!isSeq(seq)) return
  const rename = (node: unknown) => {
    renameFieldValues(node, from, to)
    mapValues(node, cel(SELF))
  }
  ps.forEach((p, i) => {
    const objs = Array.isArray(p.objects) ? (p.objects as unknown[]) : []
    const node = nodeAt(d, [...base, i])
    if (objs.includes('*')) {
      for (const k of ['deny', 'readOnly']) {
        const list = nodeAt(d, [...base, i, 'fields', k])
        if (!isSeq(list)) continue
        const vals = list.items.map((x) => (isScalar(x) ? x.value : undefined))
        if (vals.includes(from) && !vals.includes(to)) list.items.push(d.createNode(to))
      }
      return
    }
    if (!objs.includes(object)) return
    if (objs.length === 1) {
      rename(node)
      return
    }
    const plain = { ...(p as Record<string, unknown>), objects: [object] }
    const copy = d.createNode(plain)
    rename(copy)
    if (JSON.stringify(copy.toJSON()) === JSON.stringify(plain)) return
    const objSeq = nodeAt(d, [...base, i, 'objects'])
    if (isSeq(objSeq)) objSeq.items = objSeq.items.filter((x) => !(isScalar(x) && x.value === object))
    seq.items.push(copy)
  })
}

/** childOf：对象 parent 的组成关系 rel 指向的明细对象名。 */
function childOf(rs: readonly ResourceEntry[], parent: unknown, rel: unknown): string | undefined {
  if (typeof parent !== 'string' || typeof rel !== 'string') return undefined
  const o = rs.find((r) => r.kind === 'Object' && r.name === parent)
  const rels = (o?.value.spec as { relations?: Record<string, { object?: unknown }> } | undefined)?.relations
  const c = rels?.[rel]?.object
  return typeof c === 'string' ? c : undefined
}

/** 把 map 节点中名为 from 的键改为 to（已有 to 时不动）。 */
function renameKey(d: YamlDoc, path: (string | number)[], from: string, to: string): void {
  const m = nodeAt(d, path)
  if (!isMap(m) || m.has(to)) return
  const p = m.items.find((x) => isScalar(x.key) && x.key.value === from)
  if (p && isScalar(p.key)) p.key.value = to
}

function renameScalar(d: YamlDoc, path: (string | number)[], from: string, to: string): void {
  const n = nodeAt(d, path)
  if (isScalar(n) && n.value === from) n.value = to
}

/**
 * 过账（Posting）与单据转换（Conversion，ADR-065、066）：源单据字段在表达式中为 self.<字段>，
 * 明细字段为 line.<字段>；目标对象的字段是 key / increment / set / map 的键与数量字段名。
 */
function rewriteDocFlow(
  d: YamlDoc,
  kind: string,
  rs: readonly ResourceEntry[],
  object: string,
  from: string,
  to: string,
  cel: Cel,
): void {
  const spec = (getAt(d, ['spec']) as Record<string, unknown> | undefined) ?? {}
  const exprs = (path: (string | number)[], roots: readonly string[]) => mapValues(nodeAt(d, path), cel(roots))
  if (kind === 'Posting') {
    const src = spec.object
    const line = childOf(rs, src, spec.for)
    for (const k of ['where', 'key', 'increment', 'set']) {
      if (src === object) exprs(['spec', k], ['self'])
      if (line === object) exprs(['spec', k], ['line'])
    }
    if (spec.target === object) for (const k of ['key', 'increment', 'set']) renameKey(d, ['spec', k], from, to)
    return
  }
  const lines = (spec.lines as { from?: unknown; to?: unknown } | undefined) ?? {}
  if (spec.from === object) {
    exprs(['spec', 'when'], ['self'])
    exprs(['spec', 'map'], ['self'])
    exprs(['spec', 'lines', 'where'], ['self'])
    exprs(['spec', 'lines', 'map'], ['self'])
  }
  if (spec.to === object) renameKey(d, ['spec', 'map'], from, to)
  if (childOf(rs, spec.from, lines.from) === object) {
    exprs(['spec', 'lines', 'where'], ['line'])
    exprs(['spec', 'lines', 'map'], ['line'])
    renameScalar(d, ['spec', 'lines', 'quantity', 'source'], from, to)
    renameScalar(d, ['spec', 'lines', 'quantity', 'converted'], from, to)
  }
  if (childOf(rs, spec.to, lines.to) === object) {
    renameKey(d, ['spec', 'lines', 'map'], from, to)
    renameScalar(d, ['spec', 'lines', 'quantity', 'target'], from, to)
  }
}

/** 父对象：反向关系 relations.<名>.field（子对象中的 ref 字段）与经由该关系的汇总。 */
function rewriteParent(d: YamlDoc, child: string, from: string, to: string, cel: Cel): void {
  const rels =
    (getAt(d, ['spec', 'relations']) as Record<string, { object?: string; field?: string }> | undefined) ?? {}
  const viaChild = new Set<string>()
  for (const [name, rel] of Object.entries(rels)) {
    if (rel?.object !== child) continue
    viaChild.add(name)
    if (rel.field === from) {
      const n = nodeAt(d, ['spec', 'relations', name, 'field'])
      if (isScalar(n)) n.value = to
    }
  }
  if (viaChild.size === 0) return
  const props =
    (getAt(d, ['spec', 'schema', 'properties']) as Record<string, Record<string, unknown>> | undefined) ?? {}
  for (const [f, s] of Object.entries(props)) {
    const roll = s?.['x-zeokeel-rollup'] as { relation?: string } | undefined
    if (!roll?.relation || !viaChild.has(roll.relation)) continue
    const node = nodeAt(d, ['spec', 'schema', 'properties', f, 'x-zeokeel-rollup'])
    const fieldNode = isMap(node) ? node.get('field', true) : undefined
    if (isScalar(fieldNode) && fieldNode.value === from) fieldNode.value = to
    const filter = isMap(node) ? node.get('filter', true) : undefined
    if (isScalar(filter) && typeof filter.value === 'string') filter.value = cel(['child'])(filter.value)
  }
}

const QUERY_VERBS = /^(query|aggregate|export|bulk_\w+)$/

/** 流程：对该对象能力的调用参数，以及该对象记录事件的 data.record 匹配。 */
function rewriteWorkflow(d: YamlDoc, app: string, object: string, from: string, to: string): void {
  const capRe = new RegExp(`^${esc(app)}\\.${esc(object)}\\.([a-z0-9_]+)$`)
  const subject = `${app}/${object}`
  visit(d.contents as Node, {
    Map(_, m) {
      const cap = m.get('capability')
      const args = m.get('args', true)
      if (typeof cap === 'string' && isMap(args)) {
        const verb = capRe.exec(cap)?.[1]
        if (verb && QUERY_VERBS.test(verb)) renameFieldValues(args, from, to)
        else if (verb && args.has(from) && !args.has(to)) {
          const p = args.items.find((x) => isScalar(x.key) && x.key.value === from)
          if (p && isScalar(p.key)) p.key.value = to
        }
      }
      if (m.get('subject') === subject) {
        const rec = m.getIn(['data', 'record'], true)
        if (isMap(rec)) {
          const p = rec.items.find((x) => isScalar(x.key) && x.key.value === from)
          if (p && isScalar(p.key) && !rec.has(to)) p.key.value = to
        }
      }
    },
  })
}

/** 改名后无法自动判断、需要手动确认的引用位置。 */
export interface ManualRef {
  /** "<kind>/<name>" */
  resource: string
  kind: string
  name: string
  /** 资源在源文本中的序号。 */
  index: number
  /** JSON Pointer，相对资源根。 */
  path: string
  snippet: string
  /** 在该资源 YAML 视图（resourceText）中的行号，1 起。 */
  line: number
}

type Hit = { path: (string | number)[]; snippet: string }

function walkStrings(v: unknown, path: (string | number)[], fn: (s: string, path: (string | number)[]) => void): void {
  if (typeof v === 'string') fn(v, path)
  else if (Array.isArray(v)) {
    for (const [i, x] of v.entries()) walkStrings(x, [...path, i], fn)
  } else if (v && typeof v === 'object') for (const [k, x] of Object.entries(v)) walkStrings(x, [...path, k], fn)
}

const EXPR = /\$\{([\s\S]*?)\}/g

/**
 * findManualRefs 找出可能仍引用旧字段名 from、但不能自动改名的位置：
 * "*" 权限条目中的 rows.field 与 CEL（self. / oldSelf.），流程 ${…} 运行时表达式中的同名标识符。
 */
export function findManualRefs(text: string, from: string): ManualRef[] {
  const out: ManualRef[] = []
  const word = new RegExp(`(?<![\\w])${esc(from)}(?![\\w])`)
  for (const r of listResources(text)) {
    const hits: Hit[] = []
    if (r.kind === 'Role') {
      const ps = ((r.value.spec as { permissions?: unknown[] } | undefined)?.permissions ?? []) as {
        objects?: unknown
      }[]
      ps.forEach((p, i) => {
        if (!Array.isArray(p.objects) || !p.objects.includes('*')) return
        walkStrings(p, ['spec', 'permissions', i], (s, path) => {
          const key = path.at(-1)
          if ((key === 'field' && s === from) || (key !== 'field' && renameCel(s, SELF, from, `${from}_`) !== s)) {
            hits.push({ path, snippet: key === 'field' ? `field: ${s}` : s })
          }
        })
      })
    } else if (r.kind === 'Workflow') {
      walkStrings(r.value.spec, ['spec'], (s, path) => {
        for (const m of s.matchAll(EXPR)) {
          if (word.test(m[1] ?? '')) {
            hits.push({ path, snippet: s })
            break
          }
        }
      })
    }
    if (hits.length === 0) continue
    const body = resourceText(text, r.index)
    const doc = parseDocument(body)
    for (const h of hits) {
      const node = doc.getIn(h.path, true) as { range?: [number, number, number] } | undefined
      const offset = node?.range?.[0] ?? 0
      out.push({
        resource: `${r.kind}/${r.name}`,
        kind: r.kind,
        name: r.name,
        index: r.index,
        path: h.path.map((x) => `/${String(x).replace(/~/g, '~0').replace(/\//g, '~1')}`).join(''),
        snippet: h.snippet,
        line: body.slice(0, offset).split('\n').length,
      })
    }
  }
  return out
}
