// 文件预览侧栏、工作区目录树、历史版本与导出（第 21.11.6～21.11.8 节，ADR-347～350）。桌面工作台与手机端共用。

import type { ThreadFileInfo } from './assistantThreadFile.ts'
import type { ApiClient } from './client.ts'
import type { AssistantFileItem } from './personalAssistant.ts'

type Caller = Pick<ApiClient, 'call'>

export type FilePreviewKind =
  | 'html'
  | 'table'
  | 'slides'
  | 'markdown'
  | 'text'
  | 'pdf'
  | 'image'
  | 'too_large'
  | 'unsupported'

export interface FilePreviewTable {
  sheets: string[]
  sheet?: string
  rows: string[][]
  offset: number
  totalRows: number
  columns: number
  clipped?: boolean
}

export interface FilePreviewSlide {
  index: number
  title?: string
  texts: string[]
  images: string[]
}

/** platform.assistant.file.preview 的结果。 */
export interface FilePreview {
  path: string
  name: string
  bytes: number
  mime: string
  modifiedAt: string
  kind: FilePreviewKind
  html?: string
  text?: string
  language?: string
  lines?: number
  truncated?: boolean
  table?: FilePreviewTable
  slides?: FilePreviewSlide[]
  /** PDF / 图片：10 分钟有效的内联查看地址。 */
  url?: string
  limitBytes?: number
  versionId?: string
  /** 预览失败的原因（文件损坏等）。 */
  reason?: string
}

export interface FilePreviewArgs {
  path: string
  versionId?: string
  sheet?: string
  offset?: number
}

export async function previewAssistantFile(
  client: Caller,
  args: FilePreviewArgs,
  opts: { signal?: AbortSignal } = {},
): Promise<FilePreview> {
  const input: Record<string, unknown> = { path: args.path }
  if (args.versionId) input.versionId = args.versionId
  if (args.sheet) input.sheet = args.sheet
  if (args.offset) input.offset = args.offset
  return client.call<FilePreview>('platform.assistant.file.preview', input, opts.signal ? { signal: opts.signal } : {})
}

export interface FileDiff {
  diff: string
  added: number
  removed: number
  from?: { versionId: string; createdAt: string }
}

export async function diffAssistantFile(
  client: Caller,
  path: string,
  versionId?: string,
  opts: { signal?: AbortSignal } = {},
): Promise<FileDiff> {
  const input: Record<string, unknown> = { path }
  if (versionId) input.versionId = versionId
  return client.call<FileDiff>('platform.assistant.file.diff', input, opts.signal ? { signal: opts.signal } : {})
}

export type FileVersionSource = 'ai_write' | 'before_edit' | 'task' | 'restore' | 'export' | (string & {})

export interface FileVersion {
  id: string
  bytes: number
  sha256?: string
  source: FileVersionSource
  taskId?: string
  createdAt: string
  current: boolean
}

/** 历史版本最多保留的个数（与后端 fileVersionKeep 一致）。 */
export const FILE_VERSION_KEEP = 20

/**
 * 版本来源的文案键（items 新的在前）。最早一版由助理写入、且版本没有被清理过（不足保留上限）时，
 * 说明文件是助理新建的，显示 "助理新建"（U16）；其余按来源显示。
 */
export function fileVersionSourceKey(items: readonly FileVersion[], index: number): string {
  const v = items[index]
  if (!v) return 'filePreview.versions'
  if (v.source === 'ai_write' && index === items.length - 1 && items.length < FILE_VERSION_KEEP)
    return 'filePreview.versionSource_ai_create'
  return `filePreview.versionSource_${v.source}`
}

export interface FileVersionList {
  path: string
  exists: boolean
  items: FileVersion[]
}

export async function listAssistantFileVersions(
  client: Caller,
  path: string,
  opts: { signal?: AbortSignal } = {},
): Promise<FileVersionList> {
  return client.call<FileVersionList>(
    'platform.assistant.file.versions',
    { path },
    opts.signal ? { signal: opts.signal } : {},
  )
}

export async function restoreAssistantFileVersion(
  client: Caller,
  path: string,
  versionId: string,
  opts: { idempotencyKey?: string } = {},
): Promise<AssistantFileItem> {
  return client.call<AssistantFileItem>('platform.assistant.file.restore', { path, versionId }, opts)
}

/** 导出结果：文件条目 + 直接可用的下载地址（B11：一次导出只记一条审计，不再另调下载接口）。 */
export interface AssistantFileExportResult extends AssistantFileItem {
  downloadUrl?: string
  downloadExpiresAt?: string
}

/** 把 Markdown 导出为同目录同名的 Word 文档。 */
export async function exportAssistantFile(
  client: Caller,
  path: string,
  opts: { idempotencyKey?: string } = {},
): Promise<AssistantFileExportResult> {
  return client.call<AssistantFileExportResult>('platform.assistant.file.export', { path, format: 'docx' }, opts)
}

/** 导出结果里的下载地址；没有时（旧后端或重放）返回 undefined，由调用方退回下载接口。 */
export function exportedDownload(out: AssistantFileExportResult): { url: string; name: string } | undefined {
  return out.downloadUrl ? { url: out.downloadUrl, name: out.name } : undefined
}

// ---------- 文件类型 ----------

export type FileType = 'word' | 'excel' | 'ppt' | 'pdf' | 'image' | 'markdown' | 'code' | 'text' | 'archive' | 'other'

const TYPE_BY_EXT: Record<string, FileType> = {
  doc: 'word',
  docx: 'word',
  xls: 'excel',
  xlsx: 'excel',
  xlsm: 'excel',
  csv: 'excel',
  tsv: 'excel',
  ppt: 'ppt',
  pptx: 'ppt',
  pdf: 'pdf',
  png: 'image',
  jpg: 'image',
  jpeg: 'image',
  gif: 'image',
  webp: 'image',
  svg: 'image',
  md: 'markdown',
  markdown: 'markdown',
  txt: 'text',
  log: 'text',
  zip: 'archive',
  tar: 'archive',
  gz: 'archive',
  tgz: 'archive',
  '7z': 'archive',
  rar: 'archive',
}
const CODE_EXT = new Set(
  'go py js mjs ts tsx jsx java c h cpp cs rs rb php sh bash sql json yaml yml toml xml html htm css ini'.split(' '),
)

export function fileExt(name: string): string {
  const i = name.lastIndexOf('.')
  return i > 0 ? name.slice(i + 1).toLowerCase() : ''
}

export function fileTypeOf(name: string): FileType {
  const ext = fileExt(name)
  return TYPE_BY_EXT[ext] ?? (CODE_EXT.has(ext) ? 'code' : 'other')
}

export function canExportDocx(name: string): boolean {
  const ext = fileExt(name)
  return ext === 'md' || ext === 'markdown'
}

/** 表格列字母：0 → A，26 → AA。 */
export function columnLabel(i: number): string {
  let n = i + 1
  let s = ''
  while (n > 0) {
    const r = (n - 1) % 26
    s = String.fromCharCode(65 + r) + s
    n = Math.floor((n - 1) / 26)
  }
  return s
}

// ---------- 本对话的改动与目录树 ----------

export type FileChange = 'created' | 'modified' | 'changed'

export interface FileChangeInfo {
  change: FileChange
  /** 对话中写文件步骤记录的差异（按发生顺序）。 */
  diffs: string[]
}

const rank: Record<FileChange, number> = { created: 3, modified: 2, changed: 1 }

/**
 * 本对话改动过的文件：任务文件清单（file.list?taskId 的 change）+ 对话中 edit_file / write_file 步骤。
 * 新建优先于修改；没有标记的任务文件记为 "有改动"。
 */
export function conversationFileChanges(
  entries: ReadonlyArray<{ file?: ThreadFileInfo | undefined }>,
  taskItems: readonly AssistantFileItem[],
): Map<string, FileChangeInfo> {
  const out = new Map<string, FileChangeInfo>()
  const put = (path: string, change: FileChange, diff?: string) => {
    const cur = out.get(path)
    const next: FileChangeInfo = cur ?? { change, diffs: [] }
    if (rank[change] > rank[next.change]) next.change = change
    if (diff) next.diffs.push(diff)
    out.set(path, next)
  }
  for (const e of entries) {
    const f = e.file
    if (!f?.path || f.error || (f.op !== 'edit' && f.op !== 'write')) continue
    put(f.path, f.created ? 'created' : 'modified', f.diff)
  }
  for (const it of taskItems) {
    if (it.source !== 'workspace') continue
    const c = it.change
    put(it.path, c === 'created' || c === 'modified' ? (c as FileChange) : 'changed')
  }
  return out
}

export interface WorkspaceTreeNode {
  kind: 'dir' | 'file'
  name: string
  path: string
  file?: AssistantFileItem
  change?: FileChange
  /** 文件夹：其下改动过的文件数。 */
  changed?: number
  children?: WorkspaceTreeNode[]
}

const collator = new Intl.Collator('zh-CN', { numeric: true })

function sortTree(nodes: WorkspaceTreeNode[]): WorkspaceTreeNode[] {
  nodes.sort((a, b) => (a.kind !== b.kind ? (a.kind === 'dir' ? -1 : 1) : collator.compare(a.name, b.name)))
  for (const n of nodes) if (n.children) sortTree(n.children)
  return nodes
}

/** 由工作区文件路径组装目录树（文件夹在前、按名称排序），并标出改动。 */
export function buildWorkspaceTree(
  items: readonly AssistantFileItem[],
  changes: ReadonlyMap<string, { change: FileChange }>,
): WorkspaceTreeNode[] {
  const root: WorkspaceTreeNode[] = []
  const dirs = new Map<string, WorkspaceTreeNode>()
  for (const it of items) {
    if (it.source !== 'workspace') continue
    const segs = it.path.split('/')
    let level = root
    const chain: WorkspaceTreeNode[] = []
    for (let i = 0; i < segs.length - 1; i++) {
      const p = segs.slice(0, i + 1).join('/')
      let d = dirs.get(p)
      if (!d) {
        d = { kind: 'dir', name: segs[i] ?? p, path: p, children: [], changed: 0 }
        dirs.set(p, d)
        level.push(d)
      }
      chain.push(d)
      level = d.children ?? []
    }
    const node: WorkspaceTreeNode = { kind: 'file', name: it.name, path: it.path, file: it }
    const ch = changes.get(it.path)
    if (ch) {
      node.change = ch.change
      for (const d of chain) d.changed = (d.changed ?? 0) + 1
    }
    level.push(node)
  }
  return sortTree(root)
}

/** 只保留改动过的文件（与其所在文件夹）。 */
export function filterTreeChanged(nodes: readonly WorkspaceTreeNode[]): WorkspaceTreeNode[] {
  const out: WorkspaceTreeNode[] = []
  for (const n of nodes) {
    if (n.kind === 'file') {
      if (n.change) out.push(n)
    } else if ((n.changed ?? 0) > 0) {
      out.push({ ...n, children: filterTreeChanged(n.children ?? []) })
    }
  }
  return out
}
