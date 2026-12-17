// 渲染层记录 ID 提取：字段值可能是 ID 字符串或 expand 后的 { id, title } 对象（甘特图与树视图共用）。

/** idOf：字段值 → 记录 ID 字符串；空串、空值与非法值返回 undefined。 */
export const idOf = (v: unknown): string | undefined => {
  if (typeof v === 'string' && v !== '') return v
  if (v && typeof v === 'object' && 'id' in v) return String((v as { id: unknown }).id)
  return undefined
}
