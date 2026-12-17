// DSL 源文本（多文档 YAML）的读写。可视化编辑器以完整的源文本为唯一状态：
// 每次编辑只重新序列化被修改的那个文档，其他文档保持原文；被修改的文档经 yaml 的 Document API
// 修改，保留注释与键顺序（规格第 5.3.3、12.5 节）。
import { Document, parseDocument } from 'yaml'

export type YamlDoc = Document.Parsed | Document

/** 一个资源（多文档 YAML 中的一个非空文档）。 */
export interface ResourceEntry<T = Record<string, unknown>> {
  /** 在 splitDocs 结果中的序号。 */
  index: number
  kind: string
  name: string
  id?: string
  value: T
  /** 资源正文第一行在整个源文本中的行号（1 起，不含 --- 行）。 */
  startLine: number
  errors: string[]
}

const SEPARATOR = /^---(?:[ \t].*)?$/
const DOC_END = /^\.\.\.\s*$/

/** splitDocs 按行首的 --- 把多文档 YAML 分段；分段保留分隔符行，拼接后与原文完全一致。 */
export function splitDocs(text: string): string[] {
  if (text === '') return []
  const lines = text.split(/(?<=\n)/)
  const parts: string[] = []
  let cur = ''
  for (const line of lines) {
    if (SEPARATOR.test(line.replace(/\r?\n$/, '')) && cur !== '') {
      parts.push(cur)
      cur = ''
    }
    cur += line
  }
  if (cur !== '') parts.push(cur)
  return parts
}

export function joinDocs(parts: readonly string[]): string {
  return parts.join('')
}

interface Segment {
  marker: string // "---\n" 或 ""
  body: string
}

function segment(part: string): Segment {
  const nl = part.indexOf('\n')
  const first = nl < 0 ? part : part.slice(0, nl)
  if (SEPARATOR.test(first.replace(/\r$/, ''))) {
    return { marker: nl < 0 ? `${part}\n` : part.slice(0, nl + 1), body: nl < 0 ? '' : part.slice(nl + 1) }
  }
  return { marker: '', body: part }
}

function parse(body: string): YamlDoc {
  return parseDocument(body, { keepSourceTokens: false })
}

const STRINGIFY = { lineWidth: 0, flowCollectionPadding: false } as const

function stringify(doc: YamlDoc): string {
  return doc.toString(STRINGIFY)
}

function isEmptyBody(body: string): boolean {
  return body
    .split('\n')
    .every((l) => l.trim() === '' || l.trim().startsWith('#') || DOC_END.test(l) || SEPARATOR.test(l))
}

/** listResources 解析每个非空文档。语法错误的文档仍然列出（errors 非空），不影响其他文档。 */
export function listResources(text: string): ResourceEntry[] {
  const out: ResourceEntry[] = []
  let line = 1
  splitDocs(text).forEach((part, index) => {
    const { marker, body } = segment(part)
    const startLine = line + (marker ? 1 : 0)
    line += part.split('\n').length - 1
    if (isEmptyBody(body)) return
    const doc = parse(body)
    const errors = doc.errors.map((e) => e.message)
    let value: unknown
    try {
      value = doc.toJS()
    } catch (e) {
      errors.push(e instanceof Error ? e.message : String(e))
    }
    const v = (value && typeof value === 'object' ? value : {}) as Record<string, unknown>
    const meta = (v.metadata && typeof v.metadata === 'object' ? v.metadata : {}) as Record<string, unknown>
    const entry: ResourceEntry = {
      index,
      kind: typeof v.kind === 'string' ? v.kind : '',
      name: typeof meta.name === 'string' ? meta.name : '',
      value: v,
      startLine,
      errors,
    }
    if (typeof meta.id === 'string') entry.id = meta.id
    out.push(entry)
  })
  return out
}

export function findResource(text: string, kind: string, name: string): ResourceEntry | undefined {
  return listResources(text).find((r) => r.kind === kind && r.name === name)
}

/** editResource 用 yaml Document API 修改第 index 个文档后写回；其他文档原文不变。 */
export function editResource(text: string, index: number, fn: (doc: YamlDoc) => void): string {
  const parts = splitDocs(text)
  const part = parts[index]
  if (part === undefined) return text
  const { marker, body } = segment(part)
  const doc = parse(body)
  if (doc.errors.length > 0) throw new Error(`第 ${index + 1} 个文档有语法错误，请先在 YAML 视图中修正`)
  const before = stringify(doc)
  fn(doc)
  const after = stringify(doc)
  if (after === before) return text
  let next = marker + after
  if (index < parts.length - 1 && !next.endsWith('\n')) next += '\n'
  parts[index] = next
  return joinDocs(parts)
}

/** addResource 把资源追加为最后一个文档。 */
export function addResource(text: string, resource: unknown): string {
  const doc = new Document(resource)
  const body = stringify(doc)
  if (listResources(text).length === 0 && isEmptyBody(text)) return text === '' ? body : `${text}${body}`
  const sep = text.endsWith('\n') ? '' : '\n'
  return `${text}${sep}---\n${body}`
}

/** removeResource 删除第 index 个文档；删除第一个文档时，下一个文档的分隔符一并去掉。 */
export function removeResource(text: string, index: number): string {
  const parts = splitDocs(text)
  if (parts[index] === undefined) return text
  const removed = segment(parts[index] ?? '')
  parts.splice(index, 1)
  if (index === 0 && parts.length > 0 && removed.marker === '') {
    const next = segment(parts[0] ?? '')
    // 保留被删除文档开头的注释（通常是文件头注释）
    const header = removed.body
      .split(/(?<=\n)/)
      .filter((l) => l.startsWith('#'))
      .join('')
    parts[0] = header + next.body
  }
  return joinDocs(parts)
}

/** resourceText 返回第 index 个文档的正文（不含 --- 行），用于 YAML 视图。 */
export function resourceText(text: string, index: number): string {
  const part = splitDocs(text)[index]
  return part === undefined ? '' : segment(part).body
}

/** replaceResourceText 用编辑后的正文替换第 index 个文档。 */
export function replaceResourceText(text: string, index: number, body: string): string {
  const parts = splitDocs(text)
  const part = parts[index]
  if (part === undefined) return text
  let next = segment(part).marker + body
  if (index < parts.length - 1 && !next.endsWith('\n')) next += '\n'
  parts[index] = next
  return joinDocs(parts)
}
