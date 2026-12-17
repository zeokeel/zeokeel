/** 任意 JSON 值。 */
export type JsonValue = string | number | boolean | null | JsonValue[] | { [key: string]: JsonValue }

/** JSON Schema 文档（2020-12）；平台扩展关键字以 x-zeokeel- 开头。 */
export type JsonSchema = { [key: string]: unknown }

/** isRecord：是否为普通对象（非 null、非数组）；跨包统一用它收窄响应体与字段值。 */
export function isRecord(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
}

/** asNumber：有限数字；非数字、NaN、±Infinity 时返回 fallback（缺省 undefined）。 */
export function asNumber(v: unknown): number | undefined
export function asNumber(v: unknown, fallback: number): number
export function asNumber(v: unknown, fallback?: number): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? v : fallback
}

/** asString：字符串；非字符串时返回 fallback（缺省 undefined）。 */
export function asString(v: unknown): string | undefined
export function asString(v: unknown, fallback: string): string
export function asString(v: unknown, fallback?: string): string | undefined {
  return typeof v === 'string' ? v : fallback
}

/** isEmptyValue：空值（null、undefined、空串、空数组）——界面显示与筛选的 "未填写" 统一口径。 */
export function isEmptyValue(v: unknown): boolean {
  return v === null || v === undefined || v === '' || (Array.isArray(v) && v.length === 0)
}

/** UUID 字符串（8-4-4-4-12 位十六进制，大小写不敏感）。 */
export const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

/** isUuid：是否为 UUID 字符串（类型守卫）。 */
export function isUuid(v: unknown): v is string {
  return typeof v === 'string' && UUID_RE.test(v)
}

/** idem：写操作的幂等键参数（{ idempotencyKey }），直接展开进 ApiClient.call 的 opts。 */
export function idem(): { idempotencyKey: string } {
  return { idempotencyKey: crypto.randomUUID() }
}
