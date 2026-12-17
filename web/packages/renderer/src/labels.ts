// 人员、部门字段的显示名（第 12.3 节）：值是 ID，查询的 expand 只适用于 ref，列表、看板、详情显示前换成 {id, title}，
// formatValue 对 {id, title} 显示 title。
import { fieldsOf, type ObjectSchema } from './schema.ts'

type Row = Record<string, unknown>

const entityFields = (schema: ObjectSchema) =>
  fieldsOf(schema).filter(
    (f): f is typeof f & { type: 'user' | 'department' } => f.type === 'user' || f.type === 'department',
  )

/** entityIds：行中人员、部门字段的 ID（去重，按出现顺序）。 */
export function entityIds(rows: readonly Row[], schema: ObjectSchema): { user: string[]; department: string[] } {
  const out = { user: new Set<string>(), department: new Set<string>() }
  const fields = entityFields(schema)
  for (const r of rows) {
    for (const f of fields) {
      const v = r[f.name]
      if (typeof v === 'string' && v !== '') out[f.type].add(v)
    }
  }
  return { user: [...out.user], department: [...out.department] }
}

/** withLabels：把已知显示名的人员、部门值换成 {id, title}；没有可换的值时返回原数组。 */
export function withLabels<R extends Row>(
  rows: readonly R[],
  schema: ObjectSchema,
  names: ReadonlyMap<string, string>,
): R[] {
  const fields = entityFields(schema).map((f) => f.name)
  if (names.size === 0 || fields.length === 0) return rows as R[]
  return rows.map((r) => {
    let out: R | undefined
    for (const name of fields) {
      const v = r[name]
      const title = typeof v === 'string' ? names.get(v) : undefined
      if (title !== undefined) {
        out ??= { ...r }
        ;(out as Row)[name] = { id: v, title }
      }
    }
    return out ?? r
  })
}
