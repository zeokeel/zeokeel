// 企业知识库（第 22 章，ADR-355～358）：多库、按人 / 用户组 / 部门 / 全员授权只读，库管理员导入资料、
// AI 以 LLM Wiki 方式整理成页面、管理员可编辑（版本历史与回滚）；员工只读浏览，其助理按需查阅。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type CallOpts = { idempotencyKey?: string; signal?: AbortSignal }

export type KbRole = 'admin' | 'reader'
export type KbCompileStatus = '' | 'queued' | 'running' | 'done' | 'failed'

export interface KnowledgeBase {
  id: string
  name: string
  description: string
  icon: string
  role: KbRole
  pages: number
  sources: number
  compileStatus: KbCompileStatus
  createdAt: string
  updatedAt: string
}

export interface KbPageBrief {
  path: string
  title: string
  summary?: string
  editedBy?: 'ai' | 'human'
  humanEdited?: boolean
  locked?: boolean
  version?: number
  updatedAt?: string
}

export interface KbPerson {
  id: string
  name: string
}

export type KbGrantType = 'user' | 'group' | 'department' | 'all'
export interface KbGrant {
  type: KbGrantType
  id?: string
  name?: string
}

export interface KbChange {
  path: string
  title: string
  op: 'create' | 'update' | 'delete'
  humanEdited?: boolean
  mergedInto?: string
}

export interface KbCompile {
  id: string
  kbId: string
  mode: 'incremental' | 'rebuild'
  status: Exclude<KbCompileStatus, ''>
  requesterName?: string
  sourceIds: string[]
  summary: string
  error?: string
  changes: KbChange[]
  log: { at: string; text: string }[]
  modelCalls: number
  inputTokens: number
  outputTokens: number
  createdAt: string
  startedAt?: string
  finishedAt?: string
}

/** 绑定了本库的企业机器人（知识库管理员只读查看；绑定在「集成 → 企业机器人」中管理，ADR-393）。 */
export interface KbBotRef {
  id: string
  name: string
  enabled: boolean
  audience: 'internal' | 'external'
}

export interface KbDetail {
  kb: KnowledgeBase
  pages: KbPageBrief[]
  admins?: KbPerson[]
  grants?: KbGrant[]
  bots?: KbBotRef[]
  lastCompile?: KbCompile
}

export interface KbPage {
  kbId: string
  path: string
  title: string
  summary: string
  content: string
  sources: { id: string; title: string }[]
  locked: boolean
  version: number
  editedBy: 'ai' | 'human'
  editorName?: string
  humanEditedAt?: string
  createdAt: string
  updatedAt: string
}

export interface KbSource {
  id: string
  title: string
  kind: 'text' | 'file'
  fileName?: string
  mime?: string
  bytes: number
  chars: number
  status: 'uploading' | 'pending' | 'compiled' | 'failed'
  error?: string
  importerName?: string
  importedAt: string
  compiledAt?: string
  compileId?: string
  text?: string
  contentBase64?: string
}

export interface KbVersion {
  version: number
  path: string
  title: string
  editedBy: 'ai' | 'human'
  editorName?: string
  compileId?: string
  note?: string
  chars: number
  createdAt: string
}

export interface KbSearchHit {
  kbId: string
  kbName: string
  path: string
  title: string
  summary?: string
  snippet?: string
}

export const KB_LIST_KEY = ['platform.kb.list'] as const
export const KB_INDEX_PATH = 'index'
/** 分片上传每片的字节数（服务端每片解码后上限 2 MB）。 */
export const KB_UPLOAD_CHUNK = 1536 * 1024
export const KB_FILE_MAX = 20 * 1024 * 1024
export const KB_FILE_EXTS = ['.txt', '.md', '.markdown', '.docx', '.pdf'] as const

export const kbKey = (id: string) => ['platform.kb.get', id] as const
export const kbPageKey = (id: string, path: string) => ['platform.kb.page.get', id, path] as const

/** 员工界面中页面的站内地址。 */
export function kbPageHref(kbId: string, path: string): string {
  return `/assistant/knowledge/${kbId}?page=${encodeURIComponent(path).replace(/%20/g, '+')}`
}

/** 把正文中的 [[路径]] / [[路径|文字]] 换成站内 Markdown 链接（行内代码中的不变）。 */
export function kbWikiLinks(markdown: string, kbId: string): string {
  return markdown
    .split(/(`[^`]*`)/)
    .map((part) => (part.startsWith('`') ? part : replaceWikiLinks(part, kbId)))
    .join('')
}

// replaceWikiLinks 线性扫描 [[路径]] / [[路径|文字]]，避免带重复前缀的正则在长串上回溯。
function replaceWikiLinks(part: string, kbId: string): string {
  let out = ''
  let i = 0
  while (i < part.length) {
    const open = part.indexOf('[[', i)
    if (open < 0) {
      out += part.slice(i)
      break
    }
    const close = part.indexOf(']]', open + 2)
    if (close < 0) {
      out += part.slice(i)
      break
    }
    const body = part.slice(open + 2, close)
    const bar = body.indexOf('|')
    const rawPath = bar < 0 ? body : body.slice(0, bar)
    const label = bar < 0 ? undefined : body.slice(bar + 1)
    if (!body || body.includes(']') || !rawPath || (bar >= 0 && !label)) {
      out += part.slice(i, open + 1)
      i = open + 1
      continue
    }
    out += part.slice(i, open)
    const path = rawPath.trim()
    const text = (label ?? path.split('/').pop() ?? path).trim()
    out += `[${text}](${kbPageHref(kbId, path)})`
    i = close + 2
  }
  return out
}

const norm = (s: string) => s.replace(/\s+/g, '').trim()

/**
 * 页面正文的显示整理（U11，ADR-370）：
 * - 开头的一级标题与页面标题相同就去掉（页头已经显示标题，避免同一标题出现两次）；
 * - 列表里 "交通标准：[[差旅/交通标准]]" 这类前缀与链接文字重复的写法只保留链接。
 * 代码块（``` 围起来的部分）原样保留。
 */
export function tidyKbContent(content: string, title: string): string {
  const text = stripMatchingHeading(content, title)
  let fenced = false
  return text
    .split('\n')
    .map((line) => {
      if (/^\s*(```|~~~)/.test(line)) {
        fenced = !fenced
        return line
      }
      if (fenced) return line
      return tidyLinkPrefix(line)
    })
    .join('\n')
}

const isSpace = (ch: string): boolean => /\s/.test(ch)

// stripMatchingHeading 去掉与页面标题相同的开头 H1 及其后紧邻的空白行（线性扫描，不用嵌套量词正则）。
function stripMatchingHeading(text: string, title: string): string {
  let pos = 0
  while (pos < text.length && isSpace(text.charAt(pos))) pos++
  if (text.charAt(pos) !== '#') return text
  let p = pos + 1
  const spacesStart = p
  while (p < text.length && (text.charAt(p) === ' ' || text.charAt(p) === '\t')) p++
  if (p === spacesStart) return text
  let lineEnd = text.indexOf('\n', p)
  if (lineEnd < 0) lineEnd = text.length
  let contentEnd = lineEnd
  if (contentEnd > p && text.charAt(contentEnd - 1) === '\r') contentEnd--
  let titleEnd = contentEnd
  while (titleEnd > p) {
    const ch = text.charAt(titleEnd - 1)
    if (ch === ' ' || ch === '\t' || ch === '#') titleEnd--
    else break
  }
  if (titleEnd === p || norm(text.slice(p, titleEnd)) !== norm(title)) return text
  let next = lineEnd < text.length ? lineEnd + 1 : text.length
  let wsEnd = next
  while (wsEnd < text.length && isSpace(text.charAt(wsEnd))) wsEnd++
  let lastNewline = -1
  for (let k = next; k < wsEnd; k++) if (text.charAt(k) === '\n') lastNewline = k
  if (lastNewline >= 0) next = lastNewline + 1
  return text.slice(next)
}

// tidyLinkPrefix 把列表行里与链接文字重复的前缀（如“交通标准：[[差旅/交通标准]]”）替换为只保留链接。
function tidyLinkPrefix(line: string): string {
  let i = 0
  while (i < line.length && (line.charAt(i) === ' ' || line.charAt(i) === '\t')) i++
  let hasMarker = false
  const marker = line.charAt(i)
  if (marker === '-' || marker === '*' || marker === '+') {
    i++
    hasMarker = true
  } else {
    let digits = i
    while (digits < line.length && line.charAt(digits) >= '0' && line.charAt(digits) <= '9') digits++
    if (digits > i && (line.charAt(digits) === '.' || line.charAt(digits) === ')')) {
      i = digits + 1
      hasMarker = true
    }
  }
  if (!hasMarker) return line
  const gapStart = i
  while (i < line.length && (line.charAt(i) === ' ' || line.charAt(i) === '\t')) i++
  if (i === gapStart) return line
  const bullet = line.slice(0, i)
  const rest = line.slice(i)
  let end = rest.length
  while (end > 0 && isSpace(rest.charAt(end - 1))) end--
  if (end < 4 || !rest.slice(0, end).endsWith(']]')) return line
  const open = rest.lastIndexOf('[[', end - 2)
  if (open < 0) return line
  const link = rest.slice(open, end)
  const body = link.slice(2, -2)
  if (!body || body.includes(']')) return line
  const bar = body.indexOf('|')
  const rawPath = bar < 0 ? body : body.slice(0, bar)
  const rawLabel = bar < 0 ? undefined : body.slice(bar + 1)
  if (!rawPath || (bar >= 0 && !rawLabel)) return line
  const before = rest.slice(0, open)
  let colonAt = before.length
  while (colonAt > 0 && isSpace(before.charAt(colonAt - 1))) colonAt--
  const colon = before.charAt(colonAt - 1)
  if (colon !== '：' && colon !== ':') return line
  const prefix = norm(before.slice(0, colonAt - 1))
  if (!prefix) return line
  const linkText = norm(rawLabel ?? rawPath.split('/').pop() ?? rawPath)
  return linkText === prefix || linkText.startsWith(prefix) ? `${bullet}${link}` : line
}

/** 整理摘要与整理过程里的内部路径（总览页的路径 index）换成业务说法（U11，ADR-370）。 */
export function kbHumanText(text: string): string {
  return replaceOverviewIndex(text).replace(/(^|[^A-Za-z0-9_/.-])index(?![A-Za-z0-9_])/g, '$1总览页')
}

function replaceOverviewIndex(text: string): string {
  let out = ''
  let i = 0
  while (i < text.length) {
    const idx = text.indexOf('总览页', i)
    if (idx < 0) {
      out += text.slice(i)
      break
    }
    out += text.slice(i, idx)
    let j = idx + 3
    while (j < text.length && isSpace(text.charAt(j))) j++
    if (text.charAt(j) === '（' || text.charAt(j) === '(') j++
    while (j < text.length && isSpace(text.charAt(j))) j++
    if (text.startsWith('index', j)) {
      let k = j + 5
      while (k < text.length && isSpace(text.charAt(k))) k++
      if (text.charAt(k) === '）' || text.charAt(k) === ')') k++
      out += '总览页'
      i = k
    } else {
      out += '总览页'
      i = idx + 3
    }
  }
  return out
}

export interface KbTreeNode {
  /** 完整路径。 */
  key: string
  title: string
  page?: KbPageBrief
  children: KbTreeNode[]
}

/** 由页面路径构造目录树：总览页置顶，其余按路径排序；只有下级页面的目录也是节点（page 为空）。 */
export function buildKbTree(pages: readonly KbPageBrief[]): KbTreeNode[] {
  const root: KbTreeNode = { key: '', title: '', children: [] }
  const byKey = new Map<string, KbTreeNode>([['', root]])
  const sorted = [...pages].sort((a, b) =>
    a.path === KB_INDEX_PATH ? -1 : b.path === KB_INDEX_PATH ? 1 : a.path.localeCompare(b.path, 'zh-CN'),
  )
  for (const p of sorted) {
    const segs = p.path.split('/')
    let parent = root
    segs.forEach((seg, i) => {
      const key = segs.slice(0, i + 1).join('/')
      let node = byKey.get(key)
      if (!node) {
        node = { key, title: seg, children: [] }
        byKey.set(key, node)
        parent.children.push(node)
      }
      if (i === segs.length - 1) {
        node.page = p
        node.title = p.title || seg
      }
      parent = node
    })
  }
  return root.children
}

/** 上传前检查：不支持的格式返回 'format'，超过 20 MB 返回 'size'。 */
export function kbAcceptFile(file: { name: string; size: number }): 'format' | 'size' | undefined {
  const lower = file.name.toLowerCase()
  if (!KB_FILE_EXTS.some((ext) => lower.endsWith(ext))) return 'format'
  if (file.size > KB_FILE_MAX) return 'size'
  return undefined
}

function toBase64(bytes: Uint8Array): string {
  let bin = ''
  const step = 0x8000
  for (let i = 0; i < bytes.length; i += step) {
    bin += String.fromCharCode(...bytes.subarray(i, i + step))
  }
  return btoa(bin)
}

/** 上传文件（大文件分片）；返回最后一片的结果（含抽取状态与 compileId）。 */
export async function uploadKbFile(
  client: Caller,
  kbId: string,
  file: Blob & { name: string },
  opts: { onProgress?: (fraction: number) => void; signal?: AbortSignal } = {},
): Promise<KbSource> {
  const total = file.size
  let offset = 0
  let uploadId: string | undefined
  let last: KbSource | undefined
  do {
    const end = Math.min(offset + KB_UPLOAD_CHUNK, total)
    const chunk = new Uint8Array(await file.slice(offset, end).arrayBuffer())
    const final = end >= total
    const args: Record<string, unknown> = { kbId, name: file.name, contentBase64: toBase64(chunk), final }
    if (uploadId) args.uploadId = uploadId
    last = await client.call<KbSource>('platform.kb.source.upload', args, opts.signal ? { signal: opts.signal } : {})
    uploadId = last.id
    offset = end
    opts.onProgress?.(total === 0 ? 1 : offset / total)
  } while (offset < total)
  return last
}

export function listKnowledgeBases(
  client: Caller,
  opts: CallOpts = {},
): Promise<{ items: KnowledgeBase[]; canCreate: boolean }> {
  return client.call('platform.kb.list', {}, opts)
}

export function getKnowledgeBase(client: Caller, id: string, opts: CallOpts = {}): Promise<KbDetail> {
  return client.call('platform.kb.get', { id }, opts)
}

export function createKnowledgeBase(
  client: Caller,
  input: { name: string; description?: string; icon?: string; adminIds?: string[] },
  opts: CallOpts = {},
): Promise<KnowledgeBase> {
  return client.call('platform.kb.create', { ...input }, opts)
}

export function updateKnowledgeBase(
  client: Caller,
  input: { id: string; name?: string; description?: string; icon?: string },
  opts: CallOpts = {},
): Promise<KnowledgeBase> {
  return client.call('platform.kb.update', { ...input }, opts)
}

export function deleteKnowledgeBase(
  client: Caller,
  id: string,
  opts: CallOpts = {},
): Promise<{ id: string; deleted: boolean }> {
  return client.call('platform.kb.delete', { id }, opts)
}

export function setKbAdmins(
  client: Caller,
  id: string,
  userIds: string[],
  opts: CallOpts = {},
): Promise<{ admins: KbPerson[] }> {
  return client.call('platform.kb.admins.set', { id, userIds }, opts)
}

export function setKbGrants(
  client: Caller,
  id: string,
  grants: KbGrant[],
  opts: CallOpts = {},
): Promise<{ grants: KbGrant[] }> {
  return client.call(
    'platform.kb.grants.set',
    { id, grants: grants.map((g) => (g.type === 'all' ? { type: 'all' } : { type: g.type, id: g.id })) },
    opts,
  )
}

export function getKbPage(client: Caller, kbId: string, path: string, opts: CallOpts = {}): Promise<KbPage> {
  return client.call('platform.kb.page.get', { kbId, path }, opts)
}

export function saveKbPage(
  client: Caller,
  input: {
    kbId: string
    path: string
    newPath?: string
    title?: string
    summary?: string
    content: string
    locked?: boolean
    baseVersion?: number
  },
  opts: CallOpts = {},
): Promise<KbPage> {
  return client.call('platform.kb.page.save', { ...input }, opts)
}

export function deleteKbPage(
  client: Caller,
  kbId: string,
  path: string,
  opts: CallOpts = {},
): Promise<{ path: string; deleted: boolean }> {
  return client.call('platform.kb.page.delete', { kbId, path }, opts)
}

export function listKbPageVersions(
  client: Caller,
  kbId: string,
  path: string,
  version?: number,
  opts: CallOpts = {},
): Promise<{
  items: KbVersion[]
  content?: string
  version?: { version: number; title: string; summary: string; path: string }
}> {
  return client.call('platform.kb.page.versions', version ? { kbId, path, version } : { kbId, path }, opts)
}

export function rollbackKbPage(
  client: Caller,
  kbId: string,
  path: string,
  version: number,
  opts: CallOpts = {},
): Promise<KbPage> {
  return client.call('platform.kb.page.rollback', { kbId, path, version }, opts)
}

export function searchKnowledgeBases(
  client: Caller,
  query: string,
  kbId?: string,
  opts: CallOpts = {},
): Promise<{ items: KbSearchHit[] }> {
  return client.call('platform.kb.search', kbId ? { query, kbId } : { query }, opts)
}

export function listKbSources(client: Caller, kbId: string, opts: CallOpts = {}): Promise<{ items: KbSource[] }> {
  return client.call('platform.kb.source.list', { kbId }, opts)
}

export function getKbSource(client: Caller, id: string, withFile = false, opts: CallOpts = {}): Promise<KbSource> {
  return client.call('platform.kb.source.get', withFile ? { id, withFile } : { id }, opts)
}

export function importKbText(
  client: Caller,
  input: { kbId: string; title: string; text: string },
  opts: CallOpts = {},
): Promise<KbSource> {
  return client.call('platform.kb.source.import', { ...input }, opts)
}

export function deleteKbSource(
  client: Caller,
  id: string,
  opts: CallOpts = {},
): Promise<{ id: string; deleted: boolean }> {
  return client.call('platform.kb.source.delete', { id }, opts)
}

export function startKbCompile(
  client: Caller,
  kbId: string,
  mode: 'incremental' | 'rebuild' = 'rebuild',
  opts: CallOpts = {},
): Promise<KbCompile> {
  return client.call('platform.kb.compile.start', { kbId, mode }, opts)
}

export function listKbCompiles(client: Caller, kbId: string, opts: CallOpts = {}): Promise<{ items: KbCompile[] }> {
  return client.call('platform.kb.compile.list', { kbId }, opts)
}
