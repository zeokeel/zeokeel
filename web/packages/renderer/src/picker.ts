// 选择器数据来源的实现：通过能力取数（第 12.3.1 节；输出结构见 @zeokeel/api-client platform.ts）。
import type { ApiClient, OrgSearchOutput, OrgTreeOutput, PlatformUser } from '@zeokeel/api-client'
import type { EntityKind, Option, PickerSource, RecordTarget } from '@zeokeel/ui'
import { capabilityId, type QueryResult } from './data.ts'
import type { UiManifest } from './manifest.ts'

const LIMIT = 20

export function createPickerSource(client: ApiClient, app: string, manifest: UiManifest): PickerSource {
  const o = (signal?: AbortSignal) => (signal ? { signal } : {})

  const recordQuery = (target: RecordTarget) => {
    const targetApp = target.app ?? app
    const titleField = (targetApp === app ? manifest.objects[target.object]?.titleField : undefined) ?? 'id'
    return { cap: capabilityId(targetApp, target.object, 'query'), titleField }
  }
  // 级联选择的等值条件（x-zeokeel-ref.match，ADR-051）与其他条件 and 合并
  const withWhere = (target: RecordTarget, base: unknown): unknown => {
    const conds = Object.entries(target.where ?? {}).map(([field, value]) => ({ field, op: 'eq', value }))
    const all = base === undefined ? conds : [base, ...conds]
    if (all.length === 0) return undefined
    return all.length === 1 ? all[0] : { and: all }
  }
  const recordOptions = (r: QueryResult, titleField: string): Option[] =>
    r.items.map((it) => {
      const id = String(it.id)
      const t = it[titleField]
      return { value: id, label: typeof t === 'string' && t !== '' ? t : id }
    })

  const userOption = (u: Pick<PlatformUser, 'id' | 'displayName' | 'username'>): Option => ({
    value: u.id,
    label: u.displayName || u.username || u.id,
  })

  // 无关键词时的默认人员：本人主部门（没有时取第一个部门）及下级部门的成员，去重，最多 LIMIT 个
  const myDepartmentMembers = async (signal?: AbortSignal): Promise<Option[]> => {
    const dept = manifest.user?.primaryDepartment ?? manifest.user?.departments[0]
    if (!dept) return []
    const t = await client.call<OrgTreeOutput>('platform.org.tree', { rootId: dept, includeMembers: true }, o(signal))
    const out = new Map<string, Option>()
    for (const d of t.departments)
      for (const m of d.members ?? []) if (!out.has(m.id)) out.set(m.id, { value: m.id, label: m.displayName })
    return [...out.values()].slice(0, LIMIT)
  }

  const departmentTree = async (signal?: AbortSignal): Promise<Option[]> => {
    const t = await client.call<OrgTreeOutput>('platform.org.tree', {}, o(signal))
    return t.departments.map((d) => ({ value: d.id, label: d.name }))
  }

  // 记录解析按目标合并：同一时刻（同一轮微任务）内的多次 resolve 合并为一次查询，避免明细子表每行各查一次。
  // 合并后的查询不随单个调用取消（结果仍会缓存在各选择器中）。
  const pending = new Map<string, { target: RecordTarget; ids: Set<string>; done: Promise<Map<string, Option>> }>()
  const resolveRecords = (target: RecordTarget, ids: readonly string[]): Promise<Map<string, Option>> => {
    const key = JSON.stringify([target.app ?? '', target.object, Object.entries(target.where ?? {}).sort()])
    const hit = pending.get(key)
    if (hit) {
      for (const id of ids) hit.ids.add(id)
      return hit.done
    }
    const batch = { target, ids: new Set(ids), done: Promise.resolve(new Map<string, Option>()) }
    batch.done = Promise.resolve().then(async () => {
      pending.delete(key)
      const { cap, titleField } = recordQuery(target)
      const all = [...batch.ids]
      const out = new Map<string, Option>()
      for (let i = 0; i < all.length; i += 200) {
        const chunk = all.slice(i, i + 200)
        const r = await client.call<QueryResult>(
          cap,
          {
            fields: [titleField],
            limit: chunk.length,
            filter: withWhere(target, { field: 'id', op: 'in', value: chunk }),
          },
          {},
        )
        for (const opt of recordOptions(r, titleField)) out.set(opt.value, opt)
      }
      return out
    })
    pending.set(key, batch)
    return batch.done
  }

  return {
    async search(kind: EntityKind, q: string, target?: RecordTarget, signal?: AbortSignal): Promise<Option[]> {
      switch (kind) {
        case 'user': {
          // 任何登录用户可调用的 platform.org.search / org.tree（platform.user.list 只给管理员，ADR-111）
          if (!q) {
            const mine = await myDepartmentMembers(signal)
            if (mine.length > 0) return mine
          }
          const r = await client.call<OrgSearchOutput>('platform.org.search', { query: q, limit: LIMIT }, o(signal))
          return r.users.map((u) => ({ value: u.id, label: u.displayName || u.id }))
        }
        case 'department': {
          if (!q) return departmentTree(signal)
          const r = await client.call<OrgSearchOutput>('platform.org.search', { query: q, limit: LIMIT }, o(signal))
          return r.departments.map((d) => ({ value: d.id, label: d.name }))
        }
        case 'record': {
          if (!target) return []
          const { cap, titleField } = recordQuery(target)
          const args: Record<string, unknown> = { fields: [titleField], limit: LIMIT }
          const filter = withWhere(target, q ? { field: titleField, op: 'contains', value: q } : undefined)
          if (filter !== undefined) args.filter = filter
          return recordOptions(await client.call<QueryResult>(cap, args, o(signal)), titleField)
        }
      }
    },

    async resolve(kind: EntityKind, ids: readonly string[], target?: RecordTarget, signal?: AbortSignal) {
      if (ids.length === 0) return []
      switch (kind) {
        case 'user': {
          // 批量取显示名（≤ 200 个，任何已登录用户可调用）；失败时不解析（显示 ID）
          const r = await client
            .call<{ items: Array<Pick<PlatformUser, 'id' | 'displayName'>> }>(
              'platform.user.lookup',
              { ids: [...new Set(ids)].slice(0, 200) },
              o(signal),
            )
            .catch(() => ({ items: [] }))
          return r.items.map((u) => userOption({ ...u, username: '' }))
        }
        case 'department': {
          const set = new Set(ids)
          return (await departmentTree(signal)).filter((d) => set.has(d.value))
        }
        case 'record': {
          if (!target) return []
          const found = await resolveRecords(target, ids)
          return ids.flatMap((id) => {
            const hit = found.get(id)
            return hit ? [hit] : []
          })
        }
      }
    },

    async upload(target, file, signal) {
      const r = await client.call<{ fileId: string; uploadUrl: string; uploadToken: string }>(
        capabilityId(app, 'file', 'upload'),
        {
          object: target.object,
          field: target.field,
          name: file.name,
          size: file.size,
          mime: file.type || 'application/octet-stream',
        },
        { idempotencyKey: crypto.randomUUID(), ...o(signal) },
      )
      await client.upload(r.uploadUrl, r.uploadToken, file, signal)
      return { id: r.fileId, name: file.name }
    },
  }
}
