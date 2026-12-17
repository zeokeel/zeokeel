// 表单数据同步（第 12.3.4 节）：JSON Forms 的 onChange 有 10ms 防抖，父组件的 data 总是落后于表单内部状态；
// 而 data / additionalErrors 等 props 一变，JSON Forms 就用 props 里的 data 整体覆盖内部状态（UPDATE_CORE）。
// 父组件每次渲染都给出新对象（公式字段计算、错误数组）时，会把控件刚写入的值（尤其是引用选择、附件上传这类
// 异步写回）用旧快照冲掉。这里用中间件做三方合并：只把父组件相对"它已知的数据"真正改动的字段合并进当前数据。

import { type Middleware, UPDATE_CORE } from '@jsonforms/core'
import { isRecord } from '@zeokeel/api-client'

type Data = Record<string, unknown>

function same(a: unknown, b: unknown): boolean {
  if (a === b) return true
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) return false
  if (Array.isArray(a) !== Array.isArray(b)) return false
  const ka = Object.keys(a)
  const kb = Object.keys(b)
  if (ka.length !== kb.length) return false
  return ka.every((k) => Object.hasOwn(b, k) && same((a as Data)[k], (b as Data)[k]))
}

/**
 * mergeExternalData 三方合并：base 是父组件已知的数据，theirs 是父组件这次给出的数据，ours 是表单当前数据。
 * 只有 theirs 相对 base 改动、且与 ours 不同的字段才写入；没有需要写入的字段时返回 ours 本身。
 */
export function mergeExternalData(ours: Data, base: Data, theirs: Data): Data {
  let out: Data | undefined
  for (const k of new Set([...Object.keys(base), ...Object.keys(theirs)])) {
    const v = theirs[k]
    if (same(base[k], v) || same(ours[k], v)) continue
    out ??= { ...ours }
    if (v === undefined) delete out[k]
    else out[k] = v
  }
  return out ?? ours
}

export interface DataSync {
  middleware: Middleware
  /** 记录交给父组件的数据（onChange 时调用）。 */
  emitted(data: unknown): void
}

/** createDataSync 为一个 SchemaForm 实例创建数据同步中间件；initial 为首次传入的 data。 */
export function createDataSync(initial: unknown): DataSync {
  let base: Data = isRecord(initial) ? initial : {}
  const middleware: Middleware = (state, action, reducer) => {
    if (action.type === UPDATE_CORE && isRecord(state.data) && isRecord(action.data)) {
      const theirs = action.data
      const data = mergeExternalData(state.data, base, theirs)
      base = theirs
      return reducer(state, { ...action, data })
    }
    return reducer(state, action)
  }
  return {
    middleware,
    emitted(data) {
      if (isRecord(data)) base = data
    },
  }
}
