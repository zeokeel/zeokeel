// 渲染器使用的能力（规格第 12.3.1 节、第 7.2 节）。

const NAME = /^[a-z][a-z0-9_]*$/

/** capabilityId 组装 <app>.<对象或领域>.<动作>。 */
export function capabilityId(app: string, scope: string, action: string): string {
  for (const p of [app, scope, action]) {
    if (!NAME.test(p)) throw new TypeError(`非法的名称：${p}`)
  }
  return `${app}.${scope}.${action}`
}

export interface QueryInput {
  fields: string[]
  expand?: string[]
  cursor?: string
  limit?: number
  /** 第 7.2.1 节的过滤条件。 */
  filter?: unknown
  sort?: ReadonlyArray<{ field: string; dir: 'asc' | 'desc' }>
}

const DEFAULT_LIMIT = 50
const MAX_LIMIT = 200
const MAX_EXPAND = 5
const MAX_SORT = 3

/** queryArgs 生成 <obj>.query 的参数：limit 默认 50、最大 200；expand 最多 5 个。 */
export function queryArgs(q: QueryInput): Record<string, unknown> {
  const out: Record<string, unknown> = { fields: q.fields, limit: Math.min(q.limit ?? DEFAULT_LIMIT, MAX_LIMIT) }
  if (q.expand && q.expand.length > 0) out.expand = q.expand.slice(0, MAX_EXPAND)
  if (q.cursor) out.cursor = q.cursor
  if (q.filter) out.filter = q.filter
  if (q.sort && q.sort.length > 0) out.sort = q.sort.slice(0, MAX_SORT)
  return out
}

/** <obj>.query 的输出（第 7.2.3 节）。 */
export interface QueryResult<T = Record<string, unknown>> {
  items: T[]
  nextCursor?: string | null
  hasMore: boolean
}
