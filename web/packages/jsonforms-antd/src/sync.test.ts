import { Actions, type CoreActions, coreReducer, defaultMiddleware, type JsonFormsCore } from '@jsonforms/core'
import { describe, expect, it } from 'vitest'
import { createAjv } from './ajv.ts'
import { createDataSync, mergeExternalData } from './sync.ts'

const ajv = createAjv()
const schema = {
  type: 'object',
  properties: {
    name: { type: 'string' },
    customer: { type: 'string' },
    file: { type: 'string' },
    f: { type: 'number' },
  },
} as const
const ui = { type: 'VerticalLayout', elements: [] }

type Mw = (s: JsonFormsCore, a: CoreActions, r: typeof coreReducer) => JsonFormsCore

function machine(mw: Mw, data: Record<string, unknown>) {
  let state = mw(
    { data: {}, schema: {}, uischema: ui, errors: [], additionalErrors: [], validationMode: 'ValidateAndShow' },
    Actions.init(data, schema, ui, { ajv: ajv as never }),
    coreReducer,
  )
  return {
    get data() {
      return state.data as Record<string, unknown>
    },
    /** 控件（含异步回调）调用 handleChange。 */
    set(path: string, v: unknown) {
      state = mw(
        state,
        Actions.update(path, () => v),
        coreReducer,
      )
    },
    /** 父组件重新渲染后 JsonForms 的 useEffect 推送 props（数据可能落后于表单内部状态）。 */
    push(d: Record<string, unknown>, additionalErrors: unknown[] = []) {
      state = mw(
        state,
        Actions.updateCore(d, schema, ui, { ajv: ajv as never, additionalErrors: additionalErrors as never }),
        coreReducer,
      )
    },
  }
}

describe('表单数据同步：父组件落后的 data 不得覆盖控件刚写入的值', () => {
  it('复现：JSON Forms 默认行为下，旧快照的 updateCore 会清掉异步控件写入的值', () => {
    const m = machine(defaultMiddleware as Mw, {})
    m.set('name', '商机A')
    const snapshot = { ...m.data } // 防抖 onChange 交给父组件的数据
    m.set('customer', 'c1') // 引用下拉框选择 / 附件上传完成后写回
    m.push({ ...snapshot }) // 父组件用旧数据重新渲染（applyFormulas 每次返回新对象）
    expect(m.data.customer).toBeUndefined()
  })

  it('填 A → 父组件旧快照 → 异步写回 B：A、B 都保留', () => {
    const sync = createDataSync({})
    const m = machine(sync.middleware as Mw, {})
    m.set('name', '商机A')
    sync.emitted(m.data)
    const parent = { ...m.data, f: 0.9 } // 含公式字段的派生数据
    m.set('file', 'file-1')
    m.push(parent)
    expect(m.data).toEqual({ name: '商机A', file: 'file-1', f: 0.9 })
    m.push({ ...parent }, [{ keyword: 'server' }]) // 仅 additionalErrors 变化的推送
    expect(m.data).toEqual({ name: '商机A', file: 'file-1', f: 0.9 })
  })

  it('异步写回早于父组件收到上一次 onChange：仍保留先填的字段', () => {
    const sync = createDataSync({})
    const m = machine(sync.middleware as Mw, {})
    m.set('name', '商机A')
    m.set('customer', 'c1')
    m.push({}) // 父组件还没收到任何 onChange
    expect(m.data).toEqual({ name: '商机A', customer: 'c1' })
  })

  it('父组件真正修改的字段仍会生效（含删除）', () => {
    const sync = createDataSync({ name: 'x', customer: 'c1' })
    const m = machine(sync.middleware as Mw, { name: 'x', customer: 'c1' })
    m.set('file', 'f1')
    m.push({ name: 'y' })
    expect(m.data).toEqual({ name: 'y', file: 'f1' })
  })

  it('没有变化时保持同一个对象（避免 onChange ↔ updateCore 往复）', () => {
    const sync = createDataSync({})
    const m = machine(sync.middleware as Mw, {})
    m.set('name', 'a')
    sync.emitted(m.data)
    const before = m.data
    m.push({ ...before })
    expect(m.data).toBe(before)
  })
})

describe('mergeExternalData', () => {
  it('只把父组件相对基线改动的键合并到当前数据', () => {
    const ours = { a: 1, b: [1, 2], c: 3 }
    expect(mergeExternalData(ours, { a: 1, b: [1, 2] }, { a: 1, b: [1, 2] })).toBe(ours)
    expect(mergeExternalData(ours, { a: 1 }, { a: 2 })).toEqual({ a: 2, b: [1, 2], c: 3 })
    expect(mergeExternalData(ours, { a: 1, c: 3 }, { a: 1 })).toEqual({ a: 1, b: [1, 2] })
    expect(mergeExternalData(ours, {}, { b: [1, 2] })).toBe(ours)
  })
})
