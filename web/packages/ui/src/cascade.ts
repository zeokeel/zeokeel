// 级联选择（x-zeokeel-ref.match，规格第 5.5.3 节，ADR-051）：记录选择按表单中上游字段的值筛选，
// 上游变化后清掉不再匹配的已选值。桌面端（jsonforms-antd）与移动端表单共用。
import { isEmptyValue } from '@zeokeel/api-client'
import { useEffect, useMemo, useRef, useState } from 'react'
import type { PickerSource, RecordTarget } from './source.tsx'

/** 字段的 x-zeokeel-ref（界面需要的部分）。 */
export interface CascadeRef {
  object: string
  app?: string
  /** <目标对象字段> → <本对象字段>。 */
  match?: Readonly<Record<string, string>>
}

/** cascadeWhere：match 在表单数据 data 下的等值条件；上游字段为空的条件不参与，全部为空时返回 undefined。 */
export function cascadeWhere(ref: CascadeRef, data: unknown): Record<string, unknown> | undefined {
  if (!ref.match || !data || typeof data !== 'object') return undefined
  const rec = data as Record<string, unknown>
  const out: Record<string, unknown> = {}
  for (const [target, source] of Object.entries(ref.match)) {
    const v = rec[source]
    if (!isEmptyValue(v)) out[target] = v
  }
  return Object.keys(out).length > 0 ? out : undefined
}

/** cascadeTarget：记录选择的目标（带当前的筛选条件）。 */
export function cascadeTarget(ref: CascadeRef, data: unknown): RecordTarget {
  const where = cascadeWhere(ref, data)
  return { object: ref.object, ...(ref.app ? { app: ref.app } : {}), ...(where ? { where } : {}) }
}

/** targetKey：目标的稳定键（条件按键排序），用于记忆化与判断条件是否变化。 */
export function targetKey(t: RecordTarget | undefined): string {
  if (!t) return ''
  const where = t.where
    ? Object.keys(t.where)
        .sort()
        .map((k) => [k, t.where?.[k]])
    : []
  return JSON.stringify([t.app ?? '', t.object, where])
}

/** stillMatching：按带条件的目标解析已选 ID，返回仍能查到（仍匹配）的 ID，保持原顺序。 */
export async function stillMatching(
  source: PickerSource,
  target: RecordTarget,
  ids: readonly string[],
  signal?: AbortSignal,
): Promise<string[]> {
  if (ids.length === 0) return []
  const found = new Set((await source.resolve('record', ids, target, signal)).map((o) => o.value))
  return ids.filter((id) => found.has(id))
}

/** useCascadeTarget：按表单数据记忆化的记录选择目标；没有 ref 时为 undefined。 */
export function useCascadeTarget(ref: CascadeRef | undefined, data: unknown): RecordTarget | undefined {
  const next = ref ? cascadeTarget(ref, data) : undefined
  const key = targetKey(next)
  // biome-ignore lint/correctness/useExhaustiveDependencies: 以条件的稳定键记忆化，表单数据的其他变化不产生新目标
  return useMemo(() => next, [key])
}

/**
 * useCascadeClear：筛选条件变化后（不含首次渲染），已选值不再匹配时调用 onChange(仍匹配的 ID)；
 * 返回是否刚清掉过值（用于在字段下提示），用户重新选择后复位。
 */
export function useCascadeClear(
  source: PickerSource,
  target: RecordTarget | undefined,
  ids: readonly string[],
  onChange: (kept: string[]) => void,
): boolean {
  const key = targetKey(target)
  const prev = useRef(key)
  const latest = useRef({ ids, onChange })
  latest.current = { ids, onChange }
  const [cleared, setCleared] = useState(false)
  useEffect(() => {
    if (prev.current === key) return
    prev.current = key
    const { ids: current } = latest.current
    if (!target?.where || current.length === 0) return
    const ac = new AbortController()
    stillMatching(source, target, current, ac.signal)
      .then((kept) => {
        if (ac.signal.aborted || kept.length === current.length) return
        latest.current.onChange(kept)
        setCleared(true)
      })
      .catch(() => {})
    return () => ac.abort()
  }, [key, source, target])
  const idKey = ids.join(',')
  useEffect(() => {
    if (idKey !== '') setCleared(false)
  }, [idKey])
  return cleared
}
