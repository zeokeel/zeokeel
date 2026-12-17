// 表单中的带值预填（x-zeokeel-lookup，ADR-064）：数据变化时读取新选择的关联记录，预填未被用户改过的字段。
import { useEffect, useRef } from 'react'
import { useApiClient } from './context.tsx'
import { capabilityId } from './data.ts'
import { applyLookups, type LookupPath, lookupNeeds, rowKey } from './lookup.ts'
import type { ObjectSchema } from './schema.ts'

type Rec = Record<string, unknown>
type SetData = (f: (cur: Rec) => Rec) => void

/**
 * useLookups：data 每次变化时按 lookupNeeds 读取关联记录（以当前用户身份，读不到则跳过，保存后由服务端带出），
 * 再用 applyLookups 写入。同一条记录在表单生命周期内只读取一次。original 为编辑时的原数据（原值视为未改动）。
 */
export function useLookups(app: string, schema: ObjectSchema, data: Rec, setData: SetData, original?: Rec): void {
  const client = useApiClient()
  const prev = useRef(data)
  const auto = useRef(new Map<string, unknown>())
  const cache = useRef(new Map<string, Promise<Rec | undefined>>())
  const orig = useRef(original)
  orig.current = original
  useEffect(() => {
    const before = prev.current
    prev.current = data
    if (before === data) return
    const needs = lookupNeeds(schema, before, data)
    if (needs.length === 0) return
    const was = (path: LookupPath, row?: string): unknown => {
      const o = orig.current
      if (!o) return undefined
      if (path.length === 3) {
        const rows = o[path[0] as string]
        const r = Array.isArray(rows)
          ? rows.find((x) => x && typeof x === 'object' && rowKey(x as Rec) === row)
          : undefined
        return r ? (r as Rec)[path[2] as string] : undefined
      }
      return o[path[0] as string]
    }
    for (const n of needs) {
      const fills = n.fills
      if (n.parent) {
        setData((cur) => applyLookups(cur, fills, cur, auto.current, was))
        continue
      }
      const key = `${n.object}:${n.id}`
      let p = cache.current.get(key)
      if (!p) {
        p = client
          .call<Rec>(capabilityId(app, n.object, 'get'), { id: n.id })
          .then((r) => (r && typeof r === 'object' ? r : undefined))
          .catch(() => undefined)
        cache.current.set(key, p)
      }
      void p.then((rec) => {
        if (rec) setData((cur) => applyLookups(cur, fills, rec, auto.current, was))
      })
    }
  }, [data, schema, app, client, setData])
}
