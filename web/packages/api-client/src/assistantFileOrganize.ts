// 工作区整理与大文件上传（第 21.11.1、21.11.5 节，ADR-477）：
// - platform.assistant.file.mkdir / rename / move：新建文件夹、重命名、移动（仅界面、仅本人、幂等）；
// - platform.assistant.file.upload.begin + tus 风格的 HEAD / PATCH /agent/files/uploads/<令牌> + upload {name, uploadId}：
//   分片上传，中断后按服务端已收到的偏移续传。
import type { ApiClient } from './client.ts'
import { ASSISTANT_UPLOAD_MAX_BYTES, type AssistantFileItem, uploadAssistantFile } from './personalAssistant.ts'
import { defaultTransport, type Transport } from './transport.ts'

type Caller = Pick<ApiClient, 'call'>
type MutOpts = { idempotencyKey?: string; signal?: AbortSignal }

export interface AssistantMoveResult {
  path: string
  from: string
  kind: 'file' | 'dir'
}

/** 新建文件夹（中间各级一起创建；已存在时 created=false）。 */
export async function mkdirAssistantFolder(
  client: Caller,
  path: string,
  opts: MutOpts = {},
): Promise<{ path: string; created: boolean }> {
  return client.call<{ path: string; created: boolean }>('platform.assistant.file.mkdir', { path }, opts)
}

/** 重命名文件或文件夹（同一文件夹内，不覆盖）。 */
export async function renameAssistantFile(
  client: Caller,
  path: string,
  name: string,
  opts: MutOpts = {},
): Promise<AssistantMoveResult> {
  return client.call<AssistantMoveResult>('platform.assistant.file.rename', { path, name }, opts)
}

/** 移动到已存在的文件夹（dir 为空字符串表示工作区根，不覆盖）。 */
export async function moveAssistantFile(
  client: Caller,
  path: string,
  dir: string,
  opts: MutOpts = {},
): Promise<AssistantMoveResult> {
  return client.call<AssistantMoveResult>('platform.assistant.file.move', { path, dir }, opts)
}

/** 从文件路径推出所有文件夹（含各级上级，跳过隐藏目录），按名称排序。 */
export function workspaceFolders(paths: string[]): string[] {
  const out = new Set<string>()
  for (const p of paths) {
    const segs = p.split('/')
    for (let i = 1; i < segs.length; i++) {
      const seg = segs[i - 1] ?? ''
      if (seg === '' || seg.startsWith('.')) break
      out.add(segs.slice(0, i).join('/'))
    }
  }
  return [...out].sort()
}

export interface AssistantUploadSession {
  uploadId: string
  url: string
  bytes: number
  offset: number
  chunkBytes: number
  maxBytes: number
  expiresAt: string
}

/** 开始分片上传：校验大小与工作区剩余空间，返回上传地址。 */
export async function beginAssistantUpload(
  client: Caller,
  input: { name: string; bytes: number; dir?: string },
  opts: { signal?: AbortSignal } = {},
): Promise<AssistantUploadSession> {
  return client.call<AssistantUploadSession>(
    'platform.assistant.file.upload.begin',
    { ...input },
    opts.signal ? { signal: opts.signal } : {},
  )
}

export interface ChunkedUploadOptions {
  dir?: string
  /** 已被服务端收到的字节数。 */
  onProgress?: (sent: number, total: number) => void
  signal?: AbortSignal
  /** 提交（platform.assistant.file.upload）的幂等键。 */
  idempotencyKey?: string
  /** 同一位置连续失败的重试次数（默认 5；每次重试前 HEAD 取回服务端偏移）。 */
  retries?: number
  /** 发送上传请求（默认浏览器 fetch，测试注入替身）。 */
  transport?: Transport
  sleep?: (ms: number) => Promise<void>
  /** 续传记录（ADR-481）：给出时按文件指纹记下上传令牌，刷新页面后重新选择同一文件从服务端已收到的位置续传。 */
  resume?: UploadResumeStore
}

// ---------- 刷新页面后续传（ADR-481） ----------

/** 一条续传记录：上传令牌与地址（服务端令牌 24 小时有效，偏移即服务端临时文件大小）。 */
export interface UploadResumeEntry {
  uploadId: string
  url: string
  chunkBytes: number
  expiresAt: string
}

export interface UploadResumeStore {
  get(key: string): UploadResumeEntry | undefined
  set(key: string, e: UploadResumeEntry): void
  delete(key: string): void
}

/** 续传记录在 localStorage 中的键。 */
export const UPLOAD_RESUME_STORAGE_KEY = 'zk.assistantUploads'
/** 续传记录最长保留 24 小时（与服务端上传令牌、临时文件清理一致）。 */
const UPLOAD_RESUME_TTL_MS = 24 * 3600_000

/**
 * 文件指纹：名称、大小、修改时间与目标文件夹的哈希（cyrb53，不把文件名明文写进 localStorage）。
 * 同一文件重新选择时指纹相同；内容改过（修改时间或大小变化）时不同。
 */
export function uploadFingerprint(file: { name: string; size: number; lastModified?: number }, dir = ''): string {
  const str = `${file.name}\u0000${file.size}\u0000${file.lastModified ?? 0}\u0000${dir}`
  let h1 = 0xdeadbeef
  let h2 = 0x41c6ce57
  for (let i = 0; i < str.length; i++) {
    const c = str.charCodeAt(i)
    h1 = Math.imul(h1 ^ c, 2654435761)
    h2 = Math.imul(h2 ^ c, 1597334677)
  }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909)
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909)
  return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(36)
}

type StoredEntry = UploadResumeEntry & { savedAt: number }

/**
 * 基于 localStorage 的续传记录。读写失败（隐私模式、禁用站点数据）时静默不记录；
 * 每次读写都清理过期记录（保存超过 24 小时或已过 expiresAt）。
 */
export function localUploadResumeStore(
  storage: Storage | undefined = typeof localStorage === 'undefined' ? undefined : localStorage,
  now: () => number = Date.now,
): UploadResumeStore {
  const fresh = (e: StoredEntry, t: number) => t - e.savedAt < UPLOAD_RESUME_TTL_MS && !(Date.parse(e.expiresAt) <= t)
  const load = (): Record<string, StoredEntry> => {
    try {
      const raw = storage?.getItem(UPLOAD_RESUME_STORAGE_KEY)
      const v: unknown = raw ? JSON.parse(raw) : {}
      return v && typeof v === 'object' ? (v as Record<string, StoredEntry>) : {}
    } catch {
      return {}
    }
  }
  const save = (m: Record<string, StoredEntry>) => {
    try {
      if (Object.keys(m).length === 0) storage?.removeItem(UPLOAD_RESUME_STORAGE_KEY)
      else storage?.setItem(UPLOAD_RESUME_STORAGE_KEY, JSON.stringify(m))
    } catch {
      // 存储不可用：不记录，刷新后从头上传
    }
  }
  const pruned = () => {
    const t = now()
    const m = load()
    let changed = false
    for (const [k, e] of Object.entries(m)) {
      if (!e || typeof e.uploadId !== 'string' || typeof e.url !== 'string' || !fresh(e, t)) {
        delete m[k]
        changed = true
      }
    }
    return { m, changed }
  }
  return {
    get(key) {
      const { m, changed } = pruned()
      if (changed) save(m)
      const e = m[key]
      return e ? { uploadId: e.uploadId, url: e.url, chunkBytes: e.chunkBytes, expiresAt: e.expiresAt } : undefined
    },
    set(key, e) {
      const { m } = pruned()
      m[key] = { ...e, savedAt: now() }
      save(m)
    },
    delete(key) {
      const { m } = pruned()
      delete m[key]
      save(m)
    },
  }
}

const UPLOAD_CONTENT_TYPE = 'application/offset+octet-stream'

/** 读取响应头里的偏移；没有或不合法时返回 undefined。 */
function offsetOf(res: Response): number | undefined {
  const v = res.headers.get('Upload-Offset')
  if (v === null) return undefined
  const n = Number(v)
  return Number.isSafeInteger(n) && n >= 0 ? n : undefined
}

/**
 * 分片上传一个文件并提交：每片 PATCH 追加；网络中断、偏移不一致或服务端临时错误时，HEAD 取回服务端已收到的字节数
 * 从那里续传（连续失败超过 retries 次时报错）。返回提交后的文件。
 */
export async function uploadAssistantFileChunked(
  client: Caller,
  file: Blob & { name: string },
  opts: ChunkedUploadOptions = {},
): Promise<AssistantFileItem> {
  const doFetch = opts.transport ?? defaultTransport
  const sleep = opts.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)))
  const retries = opts.retries ?? 5
  const base = { cache: 'no-store' as const, ...(opts.signal ? { signal: opts.signal } : {}) }
  const fp = opts.resume ? uploadFingerprint(file, opts.dir ?? '') : ''
  // 续传（ADR-481）：同一文件有未完成的上传时 HEAD 查服务端已收到的字节数；令牌失效或临时文件已清理时重新开始
  let s: { uploadId: string; url: string; offset: number; chunkBytes: number } | undefined
  const prev = opts.resume?.get(fp)
  if (prev) {
    try {
      const head = await doFetch(prev.url, { ...base, method: 'HEAD' })
      const cur = head.ok ? offsetOf(head) : undefined
      if (cur !== undefined && cur <= file.size) s = { ...prev, offset: cur }
    } catch (e) {
      if (opts.signal?.aborted) throw e
    }
    if (!s) opts.resume?.delete(fp)
  }
  if (!s) {
    const b = await beginAssistantUpload(
      client,
      { name: file.name, bytes: file.size, ...(opts.dir ? { dir: opts.dir } : {}) },
      opts.signal ? { signal: opts.signal } : {},
    )
    s = b
    opts.resume?.set(fp, { uploadId: b.uploadId, url: b.url, chunkBytes: b.chunkBytes, expiresAt: b.expiresAt })
  }
  const chunk = Math.max(1, s.chunkBytes)
  let offset = s.offset
  let failures = 0
  opts.onProgress?.(offset, file.size)
  while (offset < file.size) {
    opts.signal?.throwIfAborted()
    let ok = false
    try {
      const res = await doFetch(s.url, {
        ...base,
        method: 'PATCH',
        headers: { 'Content-Type': UPLOAD_CONTENT_TYPE, 'Upload-Offset': String(offset), 'Tus-Resumable': '1.0.0' },
        body: file.slice(offset, Math.min(file.size, offset + chunk)),
      })
      const next = offsetOf(res)
      if (res.status === 204 && next !== undefined) {
        offset = next
        ok = true
      } else if (res.status === 401 || res.status === 404 || res.status === 413 || res.status === 415) {
        opts.resume?.delete(fp)
        throw new Error(`上传失败（HTTP ${res.status}），请重新上传`)
      }
    } catch (e) {
      if (opts.signal?.aborted || (e instanceof Error && e.message.startsWith('上传失败'))) throw e
    }
    if (ok) {
      failures = 0
      opts.onProgress?.(offset, file.size)
      continue
    }
    failures++
    if (failures > retries) throw new Error('网络不稳定，上传多次中断，请稍后重试')
    await sleep(Math.min(30_000, 1000 * 2 ** (failures - 1)))
    try {
      const head = await doFetch(s.url, { ...base, method: 'HEAD' })
      const cur = head.ok ? offsetOf(head) : undefined
      if (cur !== undefined) offset = cur
      opts.onProgress?.(offset, file.size)
    } catch {
      // 下一轮再试
    }
  }
  const out = await client.call<AssistantFileItem>(
    'platform.assistant.file.upload',
    { name: file.name, uploadId: s.uploadId },
    {
      ...(opts.idempotencyKey ? { idempotencyKey: opts.idempotencyKey } : {}),
      ...(opts.signal ? { signal: opts.signal } : {}),
    },
  )
  opts.resume?.delete(fp)
  return out
}

// ---------- 对话输入框附件（ADR-481） ----------

/** 附件是否走分片上传：超过一次性上传上限（2 MB）的文件分片上传；单文件上限由服务端 agent.workspace.upload_max 校验。 */
export function attachmentNeedsChunked(bytes: number): boolean {
  return bytes > ASSISTANT_UPLOAD_MAX_BYTES
}

/** 选择附件时 prepareUpload 不再按 2 MB 拦截（上限交给服务端，超限时返回含上限的业务提示）。 */
export const ATTACHMENT_PREPARE_MAX_BYTES = Number.MAX_SAFE_INTEGER

/**
 * 上传一个输入框附件到 uploads/：不超过 2 MB 时用已读出的 contentBase64 一次性上传；
 * 更大的走分片上传（resume 给出时刷新页面后重新选择同一文件可续传）。
 */
export async function uploadComposerAttachment(
  client: Caller,
  file: Blob & { name: string },
  opts: Omit<ChunkedUploadOptions, 'dir'> & { contentBase64?: string | undefined } = {},
): Promise<AssistantFileItem> {
  const { contentBase64, ...rest } = opts
  if (!attachmentNeedsChunked(file.size) && contentBase64 !== undefined) {
    return uploadAssistantFile(
      client,
      { name: file.name, contentBase64 },
      {
        ...(rest.idempotencyKey ? { idempotencyKey: rest.idempotencyKey } : {}),
        ...(rest.signal ? { signal: rest.signal } : {}),
      },
    )
  }
  return uploadAssistantFileChunked(client, file, rest)
}
