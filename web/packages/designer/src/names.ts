// 名称规则（规格第 00 章 "命名约定" 与 "保留名"）。编辑器只做即时提示，最终以 draft.validate 为准。

export type NameKind = 'field' | 'object' | 'transition' | 'role' | 'approval' | 'resource'

/** api_name：`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`，长度 1–48（不含 `__` 由正则保证）。 */
const API_NAME = /^[a-z][a-z0-9]*(_[a-z0-9]+)*$/

// 第 4.7 节的系统列与 PG 系统列
const RESERVED_FIELDS = new Set([
  'id',
  'created_at',
  'created_by',
  'updated_at',
  'updated_by',
  'owner_id',
  'row_version',
  'deleted_at',
  'deleted_by',
  'xmin',
  'xmax',
  'cmin',
  'cmax',
  'ctid',
  'tableoid',
])
const RESERVED_OBJECTS = new Set(
  'file approval job catalog confirmation dsl migration role trash ui search assistant comment audit webhook view sql flow bi secret'.split(
    ' ',
  ),
)
/** 生成动词（第 10.4.1 节），流转名与对象级 Action 名不得使用。 */
export const GENERATED_VERBS = [
  'query',
  'get',
  'aggregate',
  'create',
  'update',
  'assign',
  'delete',
  'restore',
  'history',
  'share',
  'unshare',
  'shares',
  'bulk_update',
  'bulk_transition',
  'bulk_delete',
  'import',
  'export',
] as const
const RESERVED_TRANSITIONS = new Set<string>(GENERATED_VERBS)

/** checkName 返回 undefined（合法）、'format'（格式不符）或 'reserved'（保留名）。 */
export function checkName(kind: NameKind, name: string): 'format' | 'reserved' | undefined {
  if (name.length < 1 || name.length > 48 || !API_NAME.test(name)) return 'format'
  switch (kind) {
    case 'field':
      return RESERVED_FIELDS.has(name) ? 'reserved' : undefined
    case 'object':
      return RESERVED_OBJECTS.has(name) ? 'reserved' : undefined
    case 'transition':
      return RESERVED_TRANSITIONS.has(name) ? 'reserved' : undefined
    case 'role':
      return name === 'admin' ? 'reserved' : undefined
    case 'approval':
      return name.startsWith('capability_') ? 'reserved' : undefined
    default:
      return undefined
  }
}

/** toApiName 把任意文本转换为尽量接近的 api_name（用于新建时的默认名）。 */
export function toApiName(s: string, fallback = 'item'): string {
  const n = trimTrailingUnderscores(
    s
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '_')
      .replace(/^[^a-z]+/, '')
      .slice(0, 48),
  )
  return API_NAME.test(n) ? n : fallback
}

function trimTrailingUnderscores(s: string): string {
  let end = s.length
  while (end > 0 && s.charCodeAt(end - 1) === 0x5f) end--
  return s.slice(0, end)
}
