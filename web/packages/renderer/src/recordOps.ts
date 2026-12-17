// 记录的单条操作（ADR-115、116，第 12.3.2 节）：更换负责人（assign）、删除（delete）、恢复（restore）与 "最近删除"。
import { capabilityId } from './data.ts'
import type { UiManifest } from './manifest.ts'
import type { ObjectSchema } from './schema.ts'

type Rec = Record<string, unknown>

/** 当前用户对该对象可执行的记录操作；recover 为 "最近删除"（includeDeleted 需要 delete 权限，恢复需要 restore）。 */
export interface RecordOps {
  assign: boolean
  delete: boolean
  restore: boolean
  recover: boolean
}

export function recordOps(app: string, object: string, caps: ReadonlySet<string> | undefined): RecordOps {
  const has = (verb: string) => !!caps?.has(capabilityId(app, object, verb))
  const del = has('delete')
  const restore = has('restore')
  return { assign: has('assign'), delete: del, restore, recover: del && restore }
}

/** 选人表单中的字段名。 */
export const ASSIGN_FIELD = 'owner_id'

/** assignSchema：更换负责人对话框的表单（一个必填的人员字段）。 */
export function assignSchema(title: string): ObjectSchema {
  return {
    type: 'object',
    required: [ASSIGN_FIELD],
    properties: { [ASSIGN_FIELD]: { type: 'string', format: 'uuid', title, 'x-zeokeel-type': 'user' } },
  } as ObjectSchema
}

const version = (r: Rec) => (typeof r.row_version === 'number' ? { row_version: r.row_version } : {})

/** assignArgs：<obj>.assign 的输入 {id, row_version, owner_id}（第 10.4.1 节）。 */
export function assignArgs(record: Rec, ownerId: string): Rec {
  return { id: record.id, ...version(record), owner_id: ownerId }
}

/** deleteArgs：<obj>.delete 的输入 {id, row_version}。 */
export function deleteArgs(record: Rec): Rec {
  return { id: record.id, ...version(record) }
}

/** restoreArgs：<obj>.restore 的输入 {id}（row_version 可省略）。 */
export function restoreArgs(id: string): Rec {
  return { id }
}

/** deletedByMeArgs："最近删除" 的查询：本人删除、仍在保留期内的记录（第 7.2 节 includeDeleted），按删除时间倒序。 */
export function deletedByMeArgs(m: UiManifest, object: string): Rec {
  const tf = m.objects[object]?.titleField
  return {
    fields: ['id', ...(tf ? [tf] : []), 'deleted_at'],
    includeDeleted: true,
    filter: {
      and: [
        { field: 'deleted_at', op: 'is_null', value: false },
        { field: 'deleted_by', op: 'eq', value: '$me' },
      ],
    },
    sort: [{ field: 'deleted_at', dir: 'desc' }],
    limit: 50,
  }
}

/** recordTitleOf：提示与列表中的记录名：标题字段的值，没有时为对象名。 */
export function recordTitleOf(m: UiManifest, object: string, record: Rec): string {
  const o = m.objects[object]
  const v = o?.titleField ? record[o.titleField] : undefined
  if (typeof v === 'string' && v !== '') return v
  if (typeof v === 'number') return String(v)
  return o?.title ?? object
}
