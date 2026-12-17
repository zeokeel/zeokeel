// 文件工具在对话中的详情（第 21.8.7 节，ADR-311～314）：tool_result.file → 步骤行 "读取 X（第 a–b 行，共 N 行）"、
// "在工作区搜索 'xxx'（N 处）"、"修改了 X（+N / −M 行）"，展开可看差异或命中文件。
import { asNumber, asString, isRecord } from './json.ts'

/** present：present_files 把文件交给员工（ADR-361）。 */
export type ThreadFileOp = 'read' | 'list' | 'search' | 'edit' | 'write' | 'present'

export interface ThreadFileHit {
  path: string
  count?: number
  line?: number
}

export interface ThreadFileInfo {
  op: ThreadFileOp
  /** 工作区相对路径与文件名。 */
  path?: string
  name?: string
  /** read：text | table | workbook | document | slides | json | pdf | image | binary。 */
  kind?: string
  startLine?: number
  endLine?: number
  totalLines?: number
  totalRows?: number
  pages?: string
  totalPages?: number
  sheet?: string
  /** list / search：查询与条数、命中文件。 */
  query?: string
  count?: number
  files?: ThreadFileHit[]
  /** edit / write：新增与删除行数、是否新建、统一差异。 */
  added?: number
  removed?: number
  created?: boolean
  diff?: string
  error?: boolean
}

const OPS: readonly ThreadFileOp[] = ['read', 'list', 'search', 'edit', 'write', 'present']
/** 非空白字符串；空白串按缺失处理。 */
const str = (v: unknown): string | undefined => {
  const s = asString(v)
  return s !== undefined && s.trim() !== '' ? s : undefined
}
/** 非负有限数字；负数按缺失处理。 */
const num = (v: unknown): number | undefined => {
  const n = asNumber(v)
  return n !== undefined && n >= 0 ? n : undefined
}

export function parseThreadFile(raw: unknown): ThreadFileInfo | undefined {
  if (!isRecord(raw)) return undefined
  const op = raw.op
  if (typeof op !== 'string' || !OPS.includes(op as ThreadFileOp)) return undefined
  const out: ThreadFileInfo = { op: op as ThreadFileOp }
  for (const k of ['path', 'name', 'kind', 'pages', 'sheet', 'query', 'diff'] as const) {
    const v = str(raw[k])
    if (v !== undefined) out[k] = v
  }
  for (const k of [
    'startLine',
    'endLine',
    'totalLines',
    'totalRows',
    'totalPages',
    'count',
    'added',
    'removed',
  ] as const) {
    const v = num(raw[k])
    if (v !== undefined) out[k] = v
  }
  if (raw.created === true) out.created = true
  if (raw.error === true) out.error = true
  if (Array.isArray(raw.files)) {
    const files: ThreadFileHit[] = []
    for (const it of raw.files) {
      if (!isRecord(it)) continue
      const p = str(it.path)
      if (!p) continue
      const hit: ThreadFileHit = { path: p }
      const c = num(it.count)
      if (c !== undefined) hit.count = c
      const l = num(it.line)
      if (l !== undefined) hit.line = l
      files.push(hit)
    }
    if (files.length > 0) out.files = files.slice(0, 20)
  }
  return out
}

export interface FileToolTitleKey {
  key: string
  params: Record<string, string | number>
}

const t = (key: string, params: Record<string, string | number>): FileToolTitleKey => ({ key, params })

/** 结果到达后的业务化标题（i18n 键 assistantFile.* 与参数）；没有摘要（进行中或失败）时返回 undefined，由调用方用原标题。 */
export function fileToolTitle(f: ThreadFileInfo | undefined): FileToolTitleKey | undefined {
  if (!f || f.error) return undefined
  const name = f.name ?? f.path ?? ''
  switch (f.op) {
    case 'read': {
      if (f.totalPages !== undefined && f.pages) {
        return t('assistantFile.readPages', { name, pages: f.pages.replace('-', '–'), total: f.totalPages })
      }
      if (f.totalRows !== undefined && f.startLine !== undefined && f.endLine !== undefined) {
        return f.sheet
          ? t('assistantFile.readSheetRows', {
              name,
              sheet: f.sheet,
              start: f.startLine,
              end: f.endLine,
              total: f.totalRows,
            })
          : t('assistantFile.readRows', { name, start: f.startLine, end: f.endLine, total: f.totalRows })
      }
      if (f.totalLines !== undefined && f.startLine !== undefined && f.endLine !== undefined) {
        if (f.startLine === 1 && f.endLine === f.totalLines)
          return t('assistantFile.readAll', { name, total: f.totalLines })
        return t('assistantFile.readLines', { name, start: f.startLine, end: f.endLine, total: f.totalLines })
      }
      return name ? t('assistantFile.read', { name }) : undefined
    }
    case 'list':
      if (f.count === undefined) return undefined
      return f.query
        ? t('assistantFile.listPattern', { query: f.query, count: f.count })
        : t('assistantFile.list', { count: f.count })
    case 'search':
      if (f.count === undefined || !f.query) return undefined
      return f.count === 0
        ? t('assistantFile.searchNone', { query: f.query })
        : t('assistantFile.search', { query: f.query, count: f.count })
    case 'edit':
      if (f.added === undefined || !name) return undefined
      return t('assistantFile.edited', { name, added: f.added, removed: f.removed ?? 0 })
    case 'write':
      if (f.added === undefined || !name) return undefined
      return f.created
        ? t('assistantFile.created', { name, added: f.added })
        : t('assistantFile.written', { name, added: f.added, removed: f.removed ?? 0 })
    case 'present':
      if (!name) return undefined
      return t('workspaceTidy.presented', { name, count: f.files?.length ?? 1 })
  }
  return undefined
}
