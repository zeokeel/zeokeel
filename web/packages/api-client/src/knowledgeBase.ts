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
    .map((part) =>
      part.startsWith('`')
        ? part
        : part.replace(/\[\[([^\]|]+)(?:\|([^\]]+))?\]\]/g, (_, rawPath: string, label?: string) => {
            const path = rawPath.trim()
            const text = (label ?? path.split('/').pop() ?? path).trim()
            return `[${text}](${kbPageHref(kbId, path)})`
          }),
    )
    .join('')
}

const norm = (s: string) => s.replace(/\s+/g, '').trim()

/**
 * 页面正文的显示整理（U11，ADR-370）：
 * - 开头的一级标题与页面标题相同就去掉（页头已经显示标题，避免同一标题出现两次）；
 * - 列表里 "交通标准：[[差旅/交通标准]]" 这类前缀与链接文字重复的写法只保留链接。
 * 代码块（``` 围起来的部分）原样保留。
 */
export function tidyKbContent(content: string, title: string): string {
  let text = content
  const first = /^\s*#[ \t]+(.+?)[ \t]*#*[ \t]*(?:\r?\n|$)/.exec(text)
  if (first?.[1] && norm(first[1]) === norm(title)) text = text.slice(first[0].length).replace(/^\s*\n/, '')
  let fenced = false
  return text
    .split('\n')
    .map((line) => {
      if (/^\s*(```|~~~)/.test(line)) {
        fenced = !fenced
        return line
      }
      if (fenced) return line
      const m = /^(\s*(?:[-*+]|\d+[.)])\s+)(.+?)\s*[：:]\s*(\[\[([^\]|]+)(?:\|([^\]]+))?\]\])\s*$/.exec(line)
      if (!m) return line
      const [, bullet, prefix = '', link, path = '', label] = m
      const linkText = norm(label ?? path.split('/').pop() ?? path)
      const p = norm(prefix)
      return p && (linkText === p || linkText.startsWith(p)) ? `${bullet}${link}` : line
    })
    .join('\n')
}

/** 整理摘要与整理过程里的内部路径（总览页的路径 index）换成业务说法（U11，ADR-370）。 */
export function kbHumanText(text: string): string {
  return text
    .replace(/总览页\s*[（(]?\s*index\s*[）)]?/g, '总览页')
    .replace(/(^|[^A-Za-z0-9_/.-])index(?![A-Za-z0-9_])/g, '$1总览页')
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
