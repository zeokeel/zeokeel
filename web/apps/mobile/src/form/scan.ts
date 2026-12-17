// 扫码匹配关联记录（ADR-098）：扫到的值依次按记录 ID、目标对象的业务编号（自动编号字段）、标题字段精确匹配，
// 取第一个有结果的层级；该层级只有一条时选中，否则视为未匹配（由用户在选择器中手工选择）。
import { type ApiClient, isUuid } from '@zeokeel/api-client'
import { capabilityId, type QueryResult, type UiManifest } from '@zeokeel/renderer'
import type { Option, RecordTarget } from '@zeokeel/ui'

/** scanKeyFields：用于匹配的字段：自动编号字段，再是标题字段。 */
export function scanKeyFields(m: UiManifest, object: string): string[] {
  const o = m.objects[object]
  if (!o) return []
  const out = Object.entries(o.schema.properties ?? {})
    .filter(([, s]) => s['x-zeokeel-type'] === 'autonumber')
    .map(([k]) => k)
  if (o.titleField && !out.includes(o.titleField)) out.push(o.titleField)
  return out
}

export async function matchScanned(
  client: ApiClient,
  app: string,
  m: UiManifest,
  target: RecordTarget,
  code: string,
): Promise<Option | undefined> {
  const value = code.trim()
  if (value === '') return undefined
  const targetApp = target.app ?? app
  const titleField = (targetApp === app ? m.objects[target.object]?.titleField : undefined) ?? 'id'
  const fields = isUuid(value) ? ['id'] : targetApp === app ? scanKeyFields(m, target.object) : []
  const where = Object.entries(target.where ?? {}).map(([field, v]) => ({ field, op: 'eq', value: v }))
  for (const field of fields) {
    const cond = { field, op: 'eq', value }
    const r = await client.call<QueryResult>(capabilityId(targetApp, target.object, 'query'), {
      filter: where.length > 0 ? { and: [cond, ...where] } : cond,
      fields: [titleField],
      limit: 2,
    })
    if (r.items.length === 0) continue
    if (r.items.length > 1) return undefined
    const it = r.items[0] as Record<string, unknown>
    const id = String(it.id)
    const t = it[titleField]
    return { value: id, label: typeof t === 'string' && t !== '' ? t : id }
  }
  return undefined
}
