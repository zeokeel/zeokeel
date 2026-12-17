// 离线新建队列（ADR-098）：离线或网络错误时新建提交进入本机队列（带生成的幂等键，照片以 Blob 暂存，总量 ≤ 50 MB）；
// 恢复在线或回到前台时按入队顺序重试。校验失败的条目标记为需要修改，留在 "待提交" 中由用户处理。
// 编辑已有记录不进队列（避免与他人修改冲突），只保存草稿。
import { ApiError, type ErrorBody } from '@zeokeel/api-client'
import type { LocalBlob } from './drafts.ts'
import type { Keyed, LocalStore } from './store.ts'

/** 本机暂存照片的总量上限。 */
export const MAX_QUEUE_BYTES = 50 * 1024 * 1024

export interface QueueItem extends Keyed {
  /** key 即幂等键（idempotency_key）。 */
  user: string
  env: 'prod' | 'test'
  app: string
  object: string
  /** 列表中的显示名（对象名 + 记录标题）。 */
  title: string
  /** create 的参数；暂存照片的字段值为 LocalBlob.id。 */
  args: Record<string, unknown>
  blobs: LocalBlob[]
  createdAt: string
  status: 'waiting' | 'failed'
  /** 字段错误的说明（逐条，服务端的业务语言文案）。 */
  error?: string
  /** 失败时的服务端错误（界面经 errorText 显示，ADR-041）。 */
  failure?: { status: number; body: ErrorBody }
}

/** 提交队列条目所需的服务端调用（由页面以 api-client 实现）。 */
export interface Submitter {
  upload(app: string, env: QueueItem['env'], object: string, field: string, file: File): Promise<string>
  create(
    app: string,
    env: QueueItem['env'],
    object: string,
    args: Record<string, unknown>,
    idempotencyKey: string,
  ): Promise<unknown>
}

export class QueueQuotaError extends Error {
  constructor() {
    super('offline queue quota exceeded')
    this.name = 'QueueQuotaError'
  }
}

/** isNetworkError：连接失败（api-client 的状态 0，或 fetch 本身的 TypeError）。 */
export function isNetworkError(e: unknown): boolean {
  return (e instanceof ApiError && e.status === 0) || e instanceof TypeError
}

const byTime = (a: QueueItem, b: QueueItem) => a.createdAt.localeCompare(b.createdAt) || a.key.localeCompare(b.key)

/** queueFor：该用户的队列条目（按入队顺序）。 */
export async function queueFor(s: LocalStore, user: string): Promise<QueueItem[]> {
  return (await s.list<QueueItem>('queue')).filter((q) => q.user === user).sort(byTime)
}

const blobBytes = (bs: readonly LocalBlob[]) => bs.reduce((n, b) => n + (b.blob?.size ?? 0), 0)

/** enqueue：入队（key 省略时生成幂等键）；暂存照片总量超过上限时抛出 QueueQuotaError。 */
export async function enqueue(
  s: LocalStore,
  item: Omit<QueueItem, 'key' | 'status' | 'createdAt'> & { key?: string },
  at: Date,
): Promise<QueueItem> {
  const key = item.key ?? crypto.randomUUID()
  const others = (await s.list<QueueItem>('queue')).filter((q) => q.key !== key)
  if (blobBytes(others.flatMap((q) => q.blobs)) + blobBytes(item.blobs) > MAX_QUEUE_BYTES) throw new QueueQuotaError()
  const q: QueueItem = { ...item, key, status: 'waiting', createdAt: at.toISOString() }
  await s.put('queue', q)
  return q
}

/** replaceIds：把字段值中的占位 ID 换成服务端文件 ID（单值与数组）。 */
export function replaceIds(args: Record<string, unknown>, map: ReadonlyMap<string, string>): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(args)) {
    if (typeof v === 'string') out[k] = map.get(v) ?? v
    else if (Array.isArray(v)) out[k] = v.map((x) => (typeof x === 'string' ? (map.get(x) ?? x) : x))
    else out[k] = v
  }
  return out
}

/** failureOf：记录失败原因：字段错误逐条列出；其余保留服务端错误体，由界面按 ADR-041 显示。 */
function failureOf(e: unknown): Pick<QueueItem, 'error' | 'failure'> {
  if (!(e instanceof ApiError)) return {}
  const fe = e.fieldErrors.map((f) => f.message).filter(Boolean)
  return fe.length > 0 ? { error: fe.join('；') } : { failure: { status: e.status, body: e.body } }
}

/** failureError：还原队列条目中保存的服务端错误（显示用）。 */
export function failureError(q: QueueItem): ApiError | undefined {
  return q.failure ? new ApiError(q.failure.status, q.failure.body) : undefined
}

/** uploadBlobs：上传条目中暂存的照片，每张成功后立即写回队列（之后断网也不重复上传）。 */
export async function uploadBlobs(s: LocalStore, item: QueueItem, sub: Submitter): Promise<QueueItem> {
  let cur = item
  for (const b of item.blobs) {
    const id = await sub.upload(
      cur.app,
      cur.env,
      cur.object,
      b.field,
      new File([b.blob], b.name, { type: b.blob.type }),
    )
    cur = {
      ...cur,
      args: replaceIds(cur.args, new Map([[b.id, id]])),
      blobs: cur.blobs.filter((x) => x.id !== b.id),
    }
    await s.put('queue', cur)
  }
  return cur
}

export interface FlushResult {
  submitted: number
  /** 需要用户修改的条目数（含之前已失败的）。 */
  failed: number
  /** 仍在等待联网的条目数。 */
  waiting: number
}

let running: Promise<FlushResult> | undefined

/**
 * flushQueue：按顺序提交该用户等待中的条目。网络仍不可用时停止（剩余条目保留）；其他错误把条目标记为需要修改并继续。
 * 同一时刻只运行一次（并发调用返回同一结果）。
 */
export function flushQueue(s: LocalStore, user: string, sub: Submitter): Promise<FlushResult> {
  running ??= (async () => {
    const r: FlushResult = { submitted: 0, failed: 0, waiting: 0 }
    let offline = false
    for (const item of await queueFor(s, user)) {
      if (item.status === 'failed') {
        r.failed++
        continue
      }
      if (offline) {
        r.waiting++
        continue
      }
      try {
        const ready = await uploadBlobs(s, item, sub)
        await sub.create(ready.app, ready.env, ready.object, ready.args, ready.key)
        await s.delete('queue', ready.key)
        r.submitted++
      } catch (e) {
        if (isNetworkError(e)) {
          offline = true
          r.waiting++
          continue
        }
        const latest = (await s.get<QueueItem>('queue', item.key)) ?? item
        await s.put<QueueItem>('queue', { ...latest, status: 'failed', ...failureOf(e) })
        r.failed++
      }
    }
    return r
  })().finally(() => {
    running = undefined
  })
  return running
}
