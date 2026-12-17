import { isRecord } from '@zeokeel/api-client'

/** 选择器的一个选项。 */
export interface Option {
  value: string
  label: string
}

/** mergeOptions 按 value 合并选项：后来者覆盖标签，顺序按首次出现。 */
export function mergeOptions(a: readonly Option[], b: readonly Option[]): Option[] {
  const m = new Map<string, Option>()
  for (const o of [...a, ...b]) m.set(o.value, o)
  return [...m.values()]
}

function one(v: unknown): Option | undefined {
  if (typeof v === 'string') return { value: v, label: v }
  if (isRecord(v) && typeof v.id === 'string') {
    return { value: v.id, label: typeof v.title === 'string' ? v.title : v.id }
  }
  return undefined
}

/** optionsFromValue 从字段值（ID、ID 数组或 expand 后的 {id, title}）得到已选项的选项。 */
export function optionsFromValue(v: unknown): Option[] {
  const arr = Array.isArray(v) ? v : [v]
  return arr.map(one).filter((o): o is Option => o !== undefined)
}

export interface Debounced<A extends unknown[]> {
  (...args: A): void
  cancel(): void
}

/** debounce：wait 毫秒内只执行最后一次调用。 */
export function debounce<A extends unknown[]>(fn: (...args: A) => void, wait: number): Debounced<A> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const d = (...args: A) => {
    if (timer !== undefined) clearTimeout(timer)
    timer = setTimeout(() => {
      timer = undefined
      fn(...args)
    }, wait)
  }
  d.cancel = () => {
    if (timer !== undefined) clearTimeout(timer)
    timer = undefined
  }
  return d
}

/** appendId 在当前值（单个 ID、ID 数组或空）后追加 ID，已存在则不重复。 */
export function appendId(current: string | readonly string[] | undefined, id: string): string[] {
  const ids = current === undefined ? [] : typeof current === 'string' ? [current] : [...current]
  return ids.includes(id) ? ids : [...ids, id]
}
