// 新建表单丢字段值的回归（Playwright real 01、07）：FormEditor 每次渲染都用 applyFormulas 生成新的 data 交给 JSON Forms，
// 而 JSON Forms 的 onChange 有 10ms 防抖。这里按 React 的实际顺序模拟"表单内部状态 ↔ 父组件 data"的往复。

import { Actions, type CoreActions, coreReducer, defaultMiddleware, type JsonFormsCore } from '@jsonforms/core'
import { createCel } from '@zeokeel/cel'
import { createAjv, createDataSync } from '@zeokeel/jsonforms-antd'
import { describe, expect, it } from 'vitest'
import { applyFormulas } from './formula.ts'
import type { ObjectSchema } from './schema.ts'

type Mw = (s: JsonFormsCore, a: CoreActions, r: typeof coreReducer) => JsonFormsCore

const raw: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '商机名称' },
    customer: { type: 'string', format: 'uuid', 'x-zeokeel-type': 'ref' },
    contract_file: { type: 'string', format: 'uuid', 'x-zeokeel-type': 'file' },
    discount: { type: 'number' },
    net: { type: 'number', readOnly: true, 'x-zeokeel-formula': 'has(self.discount) ? 1.0 - self.discount : 1.0' },
  },
}
const ctx = {
  cel: createCel({ timeZone: 'Asia/Shanghai' }),
  user: { id: 'u1', roles: [], departments: [] },
  now: new Date('2026-12-10T00:00:00Z'),
  timeZone: 'Asia/Shanghai',
}
const ui = { type: 'VerticalLayout', elements: [] }
const ajv = createAjv()

/** FormEditor + SchemaForm 的数据流：parent 是 FormEditor 的 state，core 是 JSON Forms 内部状态。 */
function formEditor(mw: Mw, onEmit: (d: unknown) => void = () => {}) {
  let parent: Record<string, unknown> = {}
  let core = mw(
    { data: {}, schema: {}, uischema: ui, errors: [], additionalErrors: [], validationMode: 'ValidateAndHide' },
    Actions.init(applyFormulas(raw, parent, ctx), raw as never, ui, { ajv: ajv as never }),
    coreReducer,
  )
  return {
    get data() {
      return core.data as Record<string, unknown>
    },
    /** 控件 handleChange（含异步回调里的写回）。 */
    change(path: string, v: unknown) {
      core = mw(
        core,
        Actions.update(path, () => v),
        coreReducer,
      )
    },
    /** 防抖到期：onChange → setData。 */
    emit() {
      onEmit(core.data)
      parent = core.data as Record<string, unknown>
    },
    /** FormEditor 重新渲染：data={applyFormulas(...)} 是新对象，JSON Forms 的 effect 发出 UPDATE_CORE。 */
    render() {
      core = mw(
        core,
        Actions.updateCore(applyFormulas(raw, parent, ctx), raw as never, ui, {
          ajv: ajv as never,
          additionalErrors: [],
        }),
        coreReducer,
      )
    },
  }
}

function scenario(f: ReturnType<typeof formEditor>) {
  f.change('name', '首单')
  f.emit()
  f.render() // 公式字段让 data 变成新对象 → core 变化 → 又一次 onChange（往复）
  f.change('customer', '0193a1b2-0000-7000-8000-000000000001') // 选择客户
  f.render() // 父组件在收到这次 onChange 之前重新渲染（往复中的上一轮）
  f.emit()
  f.render()
  f.change('contract_file', '0193a1b2-0000-7000-8000-0000000000ff') // 附件上传完成写回
  f.render()
}

describe('新建表单：异步控件写回后已填字段不丢失', () => {
  it('复现：不做同步时，选择客户 / 上传附件被父组件的旧 data 冲掉', () => {
    const f = formEditor(defaultMiddleware as Mw)
    scenario(f)
    expect(f.data.contract_file).toBeUndefined()
  })

  it('SchemaForm 的数据同步：商机名称、客户、附件都保留，公式字段照常计算', () => {
    const sync = createDataSync(applyFormulas(raw, {}, ctx))
    const f = formEditor(sync.middleware as Mw, (d) => sync.emitted(d))
    scenario(f)
    expect(f.data).toMatchObject({
      name: '首单',
      customer: '0193a1b2-0000-7000-8000-000000000001',
      contract_file: '0193a1b2-0000-7000-8000-0000000000ff',
      net: 1,
    })
  })
})
