// 列表页的导入、导出与批量操作（规格第 7.11、7.12、12.3.6 节）：任务轮询、文件上传下载与结果整理。
import type { ApiClient } from '@zeokeel/api-client'
import { capabilityId } from './data.ts'
import type { FieldMeta } from './schema.ts'

/** <app>.job.get 的输出（第 10.4.2 节）。 */
export interface JobView {
  id: string
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | (string & {})
  progress?: { done?: number; total?: number } | null
  result?: unknown
  lastError?: string | null
}

export const isJobFinished = (s: JobView['status']): boolean => s === 'succeeded' || s === 'failed' || s === 'cancelled'

/** 任务进度百分比（没有进度时为 undefined）。 */
export function jobPercent(j: Pick<JobView, 'progress' | 'status'>): number | undefined {
  if (j.status === 'succeeded') return 100
  const done = j.progress?.done
  const total = j.progress?.total
  if (typeof done !== 'number' || typeof total !== 'number' || total <= 0) return undefined
  return Math.min(100, Math.floor((done / total) * 100))
}

const sleep = (ms: number, signal?: AbortSignal) =>
  new Promise<void>((resolve, reject) => {
    const t = setTimeout(resolve, ms)
    signal?.addEventListener('abort', () => {
      clearTimeout(t)
      reject(new DOMException('已取消', 'AbortError'))
    })
  })

/** 失败的任务：message 为后端的业务语言原因（lastError）。 */
export class JobFailedError extends Error {
  constructor(
    message: string,
    readonly job: JobView,
  ) {
    super(message)
  }
}

/**
 * waitJob 每 intervalMs 调用一次 <app>.job.get，直到任务结束；每次读取后调用 onUpdate。
 * 成功返回任务（result 为任务结果）；失败或取消时抛出 JobFailedError。
 */
export async function waitJob(
  client: ApiClient,
  app: string,
  jobId: string,
  opts: { signal?: AbortSignal; intervalMs?: number; onUpdate?: (j: JobView) => void } = {},
): Promise<JobView> {
  const interval = opts.intervalMs ?? 1000
  for (;;) {
    const j = await client.call<JobView>(
      capabilityId(app, 'job', 'get'),
      { id: jobId },
      opts.signal ? { signal: opts.signal } : {},
    )
    opts.onUpdate?.(j)
    if (j.status === 'succeeded') return j
    if (isJobFinished(j.status)) throw new JobFailedError(j.lastError || j.status, j)
    await sleep(interval, opts.signal)
  }
}

/** <app>.file.get 的下载信息（第 13.1.4 节）。 */
export interface FileLink {
  downloadUrl: string
  downloadToken: string
}

/** <app>.file.get 的完整输出（第 13.1.4 节第 2 步）。 */
export interface FileGetOutput extends FileLink {
  name: string
  size: number
  mime: string
  expiresAt: string
}

const PREVIEW_IMAGE = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp'])

/** 可预览的类型（第 13.1.5 节）：PNG、JPEG、GIF、WebP（不含 SVG）与 PDF；其他一律下载。 */
export function previewKind(mime: string): 'image' | 'pdf' | undefined {
  const m = (mime.split(';')[0] ?? '').trim().toLowerCase()
  if (PREVIEW_IMAGE.has(m)) return 'image'
  if (m === 'application/pdf') return 'pdf'
  return undefined
}

/** 预览 URL：下载令牌放在 query string（有效 60 秒）。 */
export function previewUrl(downloadUrl: string, token: string): string {
  return `${downloadUrl}${downloadUrl.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}`
}

/** file / multifile 字段的值 → 文件 ID 列表。 */
export function fileIdsOf(v: unknown): string[] {
  const one = (x: unknown): string | undefined =>
    typeof x === 'string'
      ? x || undefined
      : x && typeof x === 'object' && typeof (x as { id?: unknown }).id === 'string'
        ? (x as { id: string }).id
        : undefined
  const list = Array.isArray(v) ? v : [v]
  return list.map(one).filter((x): x is string => !!x)
}

/** 浏览器下载：POST 表单（字段 token）到 downloadUrl（第 13.1.4 节第 3 步），页面不离开。 */
export function submitDownload(f: FileLink, doc: Document = document): void {
  const form = doc.createElement('form')
  form.method = 'POST'
  form.action = f.downloadUrl
  form.style.display = 'none'
  const input = doc.createElement('input')
  input.type = 'hidden'
  input.name = 'token'
  input.value = f.downloadToken
  form.appendChild(input)
  doc.body.appendChild(form)
  form.submit()
  form.remove()
}

/** downloadFile 取下载令牌并触发浏览器下载（导出文件、导入模板只有本人可读）。 */
export async function downloadFile(client: ApiClient, app: string, fileId: string): Promise<void> {
  const f = await client.call<FileLink>(capabilityId(app, 'file', 'get'), { fileId })
  submitDownload(f)
}

export const IMPORT_MAX_BYTES = 50 * 1024 * 1024
const XLSX = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'

/** 导入文件的 MIME：按扩展名判定（浏览器对 .csv 常给出空或 application/vnd.ms-excel）；不支持时为 undefined。 */
export function importMime(name: string): string | undefined {
  const n = name.toLowerCase()
  if (n.endsWith('.xlsx')) return XLSX
  if (n.endsWith('.csv')) return 'text/csv'
  return undefined
}

/** uploadImportFile 以 purpose: import 上传导入文件（第 13.1.3 节），返回文件 ID。 */
export async function uploadImportFile(
  client: ApiClient,
  app: string,
  object: string,
  file: File,
  signal?: AbortSignal,
): Promise<string> {
  const mime = importMime(file.name) ?? 'text/csv'
  const r = await client.call<{ fileId: string; uploadUrl?: string; uploadToken?: string }>(
    capabilityId(app, 'file', 'upload'),
    { object, purpose: 'import', name: file.name, size: file.size, mime },
    { idempotencyKey: crypto.randomUUID(), ...(signal ? { signal } : {}) },
  )
  if (r.uploadUrl && r.uploadToken) await client.upload(r.uploadUrl, r.uploadToken, file, signal)
  return r.fileId
}

/** 批量与导入任务的一条失败明细（后端 internal/data/jobs.go failure）。 */
export interface JobFailure {
  id?: string
  row?: number
  code: string
  message: string
  fieldErrors?: Array<{ field: string; reason?: string; message: string }>
}

/** 批量与导入任务的结果（后端 jobResult）。 */
export interface JobResult {
  mode?: string
  total: number
  succeeded: number
  created?: number
  updated?: number
  failed: JobFailure[]
  failedTruncated?: boolean
  headers?: string[]
  mapping?: Record<string, string>
}

export function asJobResult(v: unknown): JobResult {
  const r = (v && typeof v === 'object' ? v : {}) as Partial<JobResult>
  return {
    ...r,
    total: Number(r.total ?? 0),
    succeeded: Number(r.succeeded ?? 0),
    failed: Array.isArray(r.failed) ? r.failed : [],
  }
}

/** 一行失败明细的显示：一条字段错误一行（字段标题、原因）；没有字段错误时字段为空。 */
export interface FailureLine {
  key: string
  /** 导入：文件中的行号；批量：记录 ID。 */
  row?: number
  id?: string
  field: string
  reason: string
}

export function failureLines(r: JobResult, fields: readonly FieldMeta[]): FailureLine[] {
  const title = (name: string) => fields.find((f) => f.name === name)?.title ?? name
  const out: FailureLine[] = []
  r.failed.forEach((f, i) => {
    const base = {
      ...(f.row !== undefined ? { row: f.row } : {}),
      ...(f.id !== undefined ? { id: f.id } : {}),
    }
    if (f.fieldErrors && f.fieldErrors.length > 0) {
      for (const [k, fe] of f.fieldErrors.entries()) {
        out.push({ key: `${i}-${k}`, ...base, field: title(fe.field), reason: fe.message })
      }
    } else {
      out.push({ key: `${i}`, ...base, field: '', reason: f.message })
    }
  })
  return out
}

/** 预检的列对应：表头 → 字段标题（未对应的列为 undefined）。 */
export function mappingLines(
  r: JobResult,
  fields: readonly FieldMeta[],
): Array<{ header: string; field: string | undefined }> {
  return (r.headers ?? [])
    .filter((h) => h.trim() !== '')
    .map((h) => {
      const name = r.mapping?.[h.trim()]
      return { header: h, field: name ? (fields.find((f) => f.name === name)?.title ?? name) : undefined }
    })
}

/** 可作为导入 upsert_key 的字段：可写的唯一业务字段由后端校验，这里列出可写的简单字段（文本、编号、邮箱、电话）。 */
export function upsertCandidates(fields: readonly FieldMeta[]): FieldMeta[] {
  return fields.filter(
    (f) => !f.readOnly && f.access === 'write' && ['text', 'email', 'phone', 'url', 'integer'].includes(f.type ?? ''),
  )
}

const NOT_BULK = new Set(['file', 'multifile', 'autonumber', 'richtext', 'json'])

/** 可批量修改的字段：可写、非只读、非状态字段、非附件 / 富文本 / JSON（第 12.3.6 节）。 */
export function bulkFields(fields: readonly FieldMeta[], stateField?: string): FieldMeta[] {
  return fields.filter(
    (f) => f.access === 'write' && !f.readOnly && f.name !== stateField && !NOT_BULK.has(f.type ?? ''),
  )
}

/** 选中行的上限（第 7.11 节 ids 最多 1000）。 */
export const BULK_MAX = 1000

/** 导出参数（第 7.12 节）：当前筛选、排序与可见列。 */
export function exportArgs(p: {
  filter?: unknown
  sort?: ReadonlyArray<{ field: string; dir: 'asc' | 'desc' }>
  fields: readonly string[]
  format: 'xlsx' | 'csv'
}): Record<string, unknown> {
  return {
    format: p.format,
    fields: [...p.fields],
    ...(p.filter !== undefined ? { filter: p.filter } : {}),
    ...(p.sort && p.sort.length > 0 ? { sort: p.sort.slice(0, 3) } : {}),
  }
}

/** 批量修改的 values：只提交选中的一个字段；空值为 null（清空）。 */
export function bulkValues(field: string, value: unknown): Record<string, unknown> {
  return { [field]: value === undefined || value === '' ? null : value }
}
