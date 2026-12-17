// 看板：按 enum 分列；拖动卡片 = 执行对应流转（第 12.3.2 节）。
import { queryArgs } from './data.ts'
import type { StateMachineInfo, TransitionInfo } from './manifest.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'

export type StateMachine = StateMachineInfo

/** transitionFor：从 from 状态拖到 to 列时对应的流转；不存在或当前用户没有该能力时为 undefined。 */
export function transitionFor(
  sm: StateMachine,
  from: string,
  to: string,
  available: ReadonlySet<string>,
): TransitionInfo | undefined {
  if (from === to) return undefined
  return sm.transitions.find(
    (t) => t.to === to && (t.from.includes(from) || t.from.includes('*')) && available.has(t.name),
  )
}

/** groupByColumn：按字段值分列；不属于任何列的记录不显示。 */
export function groupByColumn<R extends Record<string, unknown>>(
  rows: readonly R[],
  field: string,
  columns: readonly string[],
): Map<string, R[]> {
  const out = new Map<string, R[]>(columns.map((c) => [c, []]))
  for (const r of rows) out.get(String(r[field]))?.push(r)
  return out
}

/** kanbanQueryArgs：看板的 <obj>.query 参数——卡片字段加分组字段，展开卡片中的引用字段（显示被引用记录的标题）。 */
export function kanbanQueryArgs(
  schema: ObjectSchema,
  card: readonly string[],
  groupBy: string,
  filter: unknown,
): Record<string, unknown> {
  const refs = new Set(
    fieldsOf(schema)
      .filter((f) => f.type === 'ref')
      .map((f) => f.name),
  )
  return queryArgs({
    fields: [...new Set([...card, groupBy])],
    expand: card.filter((n) => refs.has(n)),
    filter,
    limit: 200,
  })
}
