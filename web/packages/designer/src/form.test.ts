import { describe, expect, it } from 'vitest'
import {
  addElement,
  defaultUischema,
  elementAt,
  fieldOfScope,
  moveElement,
  newForm,
  removeElement,
  scopeOf,
  setElementProp,
  unusedFields,
} from './form.ts'
import { editResource, listResources } from './source.ts'

const OBJ = {
  kind: 'Object',
  metadata: { name: 'o', title: 'O' },
  spec: {
    titleField: 'name',
    schema: {
      properties: {
        name: { type: 'string', title: '名称' },
        amount: { type: 'integer', title: '数量' },
        total: { type: 'integer', title: '合计', readOnly: true },
        note: { type: 'string', title: '备注' },
      },
    },
  },
} as never

const FORM = `kind: Form
metadata: {name: o_default, title: 表单}
spec:
  object: o
  purpose: [create, edit]
  uischema:
    type: VerticalLayout
    elements:
      - type: Group   # 基本
        label: 基本信息
        elements:
          - {type: Control, scope: "#/properties/name"}
      - {type: Control, scope: "#/properties/amount"}
`
const ui = (src: string) => ((listResources(src)[0]?.value ?? {}) as { spec: { uischema: never } }).spec.uischema
const edit = (fn: Parameters<typeof editResource>[2]) => editResource(FORM, 0, fn)

describe('表单布局（第 5.10 节，JSON Forms UI Schema）', () => {
  it('scope 与字段名互转', () => {
    expect(scopeOf('name')).toBe('#/properties/name')
    expect(fieldOfScope('#/properties/name')).toBe('name')
    expect(fieldOfScope('#')).toBeUndefined()
  })

  it('defaultUischema：每个非只读字段一个 Control，放在一个 VerticalLayout 中', () => {
    expect(defaultUischema(OBJ)).toEqual({
      type: 'VerticalLayout',
      elements: [
        { type: 'Control', scope: '#/properties/name' },
        { type: 'Control', scope: '#/properties/amount' },
        { type: 'Control', scope: '#/properties/note' },
      ],
    })
  })

  it('unusedFields 列出未放入表单的字段', () => {
    expect(unusedFields(OBJ, ui(FORM)).map((f) => f.name)).toEqual(['total', 'note'])
  })

  it('elementAt 按下标路径取元素', () => {
    expect(elementAt(ui(FORM), [0, 0])).toEqual({ type: 'Control', scope: '#/properties/name' })
    expect(elementAt(ui(FORM), [])).toMatchObject({ type: 'VerticalLayout' })
    expect(elementAt(ui(FORM), [5])).toBeUndefined()
  })

  it('addElement 向布局追加；removeElement 删除；moveElement 移动', () => {
    let out = edit((d) => addElement(d, [0], { type: 'Control', scope: '#/properties/note' }))
    expect(elementAt(ui(out), [0, 1])).toEqual({ type: 'Control', scope: '#/properties/note' })
    expect(out).toContain('# 基本')
    out = editResource(out, 0, (d) => moveElement(d, [1], -1))
    expect(elementAt(ui(out), [0])).toEqual({ type: 'Control', scope: '#/properties/amount' })
    out = editResource(out, 0, (d) => removeElement(d, [1, 0]))
    expect(elementAt(ui(out), [1])).toMatchObject({ type: 'Group', elements: [{ scope: '#/properties/note' }] })
  })

  it('addElement 不能加到 Control 中', () => {
    expect(() => edit((d) => addElement(d, [1], { type: 'Control', scope: '#/properties/note' }))).toThrow()
  })

  it('setElementProp 设置标签、规则；undefined 删除', () => {
    const out = edit((d) => {
      setElementProp(d, [0], 'label', '基础')
      setElementProp(d, [1], 'rule', { effect: 'HIDE', condition: { type: 'x-zeokeel-cel', expression: 'true' } })
    })
    expect(elementAt(ui(out), [0])).toMatchObject({ label: '基础' })
    expect(elementAt(ui(out), [1])).toMatchObject({ rule: { effect: 'HIDE' } })
    const out2 = editResource(out, 0, (d) => setElementProp(d, [1], 'rule', undefined))
    expect(elementAt(ui(out2), [1])).toEqual({ type: 'Control', scope: '#/properties/amount' })
  })

  it('newForm 使用默认布局', () => {
    expect(newForm('paas.example.com/v1', 'o_form', '表单', OBJ)).toMatchObject({
      kind: 'Form',
      spec: { object: 'o', purpose: ['create', 'edit'], uischema: { type: 'VerticalLayout' } },
    })
  })
})
