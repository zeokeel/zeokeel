import { isMigrationTerminal } from '@zeokeel/api-client'

const POLL_MS = 2000
// 失败、暂停的迁移需要人工续跑，停止轮询
const STOPPED = new Set(['failed', 'paused'])

/** migration.get 的轮询间隔：进行中 2 秒；结束、失败、暂停时停止（返回 false）。 */
export function pollInterval(status: string | undefined): number | false {
  if (status === undefined) return POLL_MS
  return isMigrationTerminal(status) || STOPPED.has(status) ? false : POLL_MS
}

/** 失败或暂停的迁移可以续跑（migration.resume）。 */
export function canResume(status: string): boolean {
  return STOPPED.has(status)
}

/** 未结束的迁移可以中止（migration.abort）。 */
export function canAbort(status: string): boolean {
  return !isMigrationTerminal(status)
}
