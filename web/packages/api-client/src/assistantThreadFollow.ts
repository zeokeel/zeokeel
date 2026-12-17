// SSE 断线重连（since）：跟随任务事件直到终态，断线/网络错误时以最后 seq 重连补齐。
import { ApiError } from './errors.ts'
import type { AgentEventsResult, AgentTaskEvent, TaskStreamEvent } from './personalAssistant.ts'

// ---------- SSE 断线重连（since）----------

export type FollowStatusName = 'connecting' | 'open' | 'reconnecting' | 'closed'

export interface FollowTaskEventsOptions {
  taskId: string
  since?: number
  signal?: AbortSignal
  /** 打开一次 SSE 流（可注入 mock；页面传 streamTaskEvents）。 */
  open: (taskId: string, since: number, signal?: AbortSignal) => AsyncIterable<TaskStreamEvent>
  onEvent: (event: AgentTaskEvent) => void
  onResult: (result: AgentEventsResult) => void
  onStatus?: (status: FollowStatusName, since: number) => void
  /** 连续重连失败上限（默认 5）；超过后抛出最后一次错误，由页面给「重新连接」入口。 */
  maxRetries?: number
  retryDelayMs?: number
  /** 测试注入：等待重连间隔（应支持 signal 中止）。 */
  delay?: (ms: number, signal?: AbortSignal) => Promise<void>
}

function isAbort(e: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true
  return e instanceof DOMException && e.name === 'AbortError'
}

function abortableDelay(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal?.aborted) {
      resolve()
      return
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      clearTimeout(timer)
      resolve()
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

/**
 * 跟随任务事件直到终态：断线/网络错误时以最后收到的 seq 作为 since 重连补齐（第 20.6.4 节）；
 * not_found/forbidden 等不可重试错误直接抛出；超过 maxRetries 抛最后一次错误。
 */
export async function followTaskEvents(opts: FollowTaskEventsOptions): Promise<void> {
  const { taskId, signal } = opts
  const maxRetries = opts.maxRetries ?? 5
  const retryDelayMs = opts.retryDelayMs ?? 1000
  const delay = opts.delay ?? abortableDelay
  let since = opts.since ?? 0
  let attempt = 0
  for (;;) {
    if (signal?.aborted) return
    opts.onStatus?.(attempt === 0 ? 'connecting' : 'reconnecting', since)
    try {
      const stream = opts.open(taskId, since, signal)
      opts.onStatus?.('open', since)
      let gotResult = false
      for await (const item of stream) {
        if (signal?.aborted) return
        if (item.type === 'task_event') {
          if (item.event.seq > since) since = item.event.seq
          attempt = 0
          opts.onEvent(item.event)
        } else {
          gotResult = true
          if (item.result.lastSeq > since) since = item.result.lastSeq
          opts.onResult(item.result)
        }
      }
      if (gotResult) {
        opts.onStatus?.('closed', since)
        return
      }
      // 流在终态 result 之前结束：按断线处理，带 since 重连
      throw new ApiError(0, { code: 'unavailable', message: '事件流意外结束', retryable: true })
    } catch (e) {
      if (isAbort(e, signal)) return
      if (e instanceof ApiError && !e.body.retryable && e.status !== 0) throw e
      attempt++
      if (attempt > maxRetries) throw e
      opts.onStatus?.('reconnecting', since)
      await delay(retryDelayMs, signal)
      if (signal?.aborted) return
    }
  }
}
