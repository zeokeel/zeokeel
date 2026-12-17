// 基于 yaml Document 的通用修改操作：只改动目标节点，其余节点（含注释、键顺序、引号风格）保持不变。
import { isMap, isNode, isScalar, isSeq, type Node, type Pair, type YAMLMap, type YAMLSeq } from 'yaml'
import type { YamlDoc } from './source.ts'

export type Path = readonly (string | number)[]

function keyOf(p: Pair): unknown {
  return isScalar(p.key) ? p.key.value : p.key
}

/** getAt 返回路径处的 JS 值（节点转换为普通对象）。 */
export function getAt(doc: YamlDoc, path: Path): unknown {
  const v = doc.getIn(path, true)
  if (v === undefined || v === null) return v ?? undefined
  return isNode(v) ? (v as Node).toJSON() : v
}

/** nodeAt 返回路径处的节点（不存在时 undefined）。 */
export function nodeAt(doc: YamlDoc, path: Path): unknown {
  return path.length === 0 ? doc.contents : doc.getIn(path, true)
}

/** setAt 设置路径处的值；value 为 undefined 时删除该键。对象 / 数组值转换为节点，便于之后继续深入修改。 */
export function setAt(doc: YamlDoc, path: Path, value: unknown): void {
  if (value === undefined) {
    if (doc.hasIn(path)) doc.deleteIn(path)
    return
  }
  // 中间节点不存在时逐级创建映射
  for (let i = 1; i < path.length; i++) {
    const sub = path.slice(0, i)
    const cur = doc.getIn(sub, true)
    if (cur === undefined || cur === null || (isScalar(cur) && cur.value === null)) {
      doc.setIn(sub, doc.createNode({}))
    }
  }
  // 标量原位修改值，保留该节点上的注释
  const cur = doc.getIn(path, true)
  if (isScalar(cur) && (value === null || typeof value !== 'object')) {
    cur.value = value
    return
  }
  const node = isNode(value) ? value : doc.createNode(value)
  doc.setIn(path, node)
}

function mapAt(doc: YamlDoc, path: Path): YAMLMap | undefined {
  const n = nodeAt(doc, path)
  return isMap(n) ? (n as YAMLMap) : undefined
}

function seqAt(doc: YamlDoc, path: Path): YAMLSeq | undefined {
  const n = nodeAt(doc, path)
  return isSeq(n) ? (n as YAMLSeq) : undefined
}

/** renameKey 在映射中原位改名（保持位置、值与注释）。新名已存在时抛错。 */
export function renameKey(doc: YamlDoc, mapPath: Path, from: string, to: string): void {
  if (from === to) return
  const m = mapAt(doc, mapPath)
  if (!m) return
  if (m.items.some((p) => keyOf(p) === to)) throw new Error(`名称 ${to} 已存在`)
  const pair = m.items.find((p) => keyOf(p) === from)
  if (!pair) return
  if (isScalar(pair.key)) pair.key.value = to
  else pair.key = doc.createNode(to)
}

/** moveKey 把映射中的键移动 delta 位；越界时不动。 */
export function moveKey(doc: YamlDoc, mapPath: Path, key: string, delta: number): void {
  const m = mapAt(doc, mapPath)
  if (!m) return
  const i = m.items.findIndex((p) => keyOf(p) === key)
  const j = i + delta
  if (i < 0 || j < 0 || j >= m.items.length) return
  const [p] = m.items.splice(i, 1)
  if (p) m.items.splice(j, 0, p)
}

/** moveItem 把序列中的元素从 from 移到 to；越界时不动。 */
export function moveItem(doc: YamlDoc, seqPath: Path, from: number, to: number): void {
  const s = seqAt(doc, seqPath)
  if (!s || from < 0 || to < 0 || from >= s.items.length || to >= s.items.length) return
  const [it] = s.items.splice(from, 1)
  s.items.splice(to, 0, it)
}

/** keysAt 返回映射的键（按原顺序）。 */
export function keysAt(doc: YamlDoc, mapPath: Path): string[] {
  return (mapAt(doc, mapPath)?.items ?? []).map((p) => String(keyOf(p)))
}

/** seqLength 返回序列长度（不是序列时为 0）。 */
export function seqLength(doc: YamlDoc, seqPath: Path): number {
  return seqAt(doc, seqPath)?.items.length ?? 0
}

/** appendItem 向序列追加元素；序列不存在时创建。 */
export function appendItem(doc: YamlDoc, seqPath: Path, value: unknown, at?: number): void {
  const s = seqAt(doc, seqPath)
  const node = isNode(value) ? value : doc.createNode(value)
  if (!s) {
    setAt(doc, seqPath, [])
    ;(seqAt(doc, seqPath) as YAMLSeq).items.push(node)
    return
  }
  if (at === undefined || at >= s.items.length) s.items.push(node)
  else s.items.splice(Math.max(0, at), 0, node)
}

/** removeItem 删除序列中的元素。 */
export function removeItem(doc: YamlDoc, seqPath: Path, index: number): void {
  const s = seqAt(doc, seqPath)
  if (s && index >= 0 && index < s.items.length) s.items.splice(index, 1)
}

/** uniqueName 生成不与已有名称冲突的名称：base、base_2、base_3…… */
export function uniqueName(base: string, taken: Iterable<string>): string {
  const set = new Set(taken)
  if (!set.has(base)) return base
  for (let i = 2; ; i++) {
    const n = `${base}_${i}`
    if (!set.has(n)) return n
  }
}
