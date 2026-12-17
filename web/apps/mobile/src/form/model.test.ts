import { createAjv } from '@zeokeel/jsonforms-antd'
import type { ObjectSchema } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import {
  controlKind,
  controlNames,
  dateFromValue,
  dateToValue,
  errorsByField,
  fieldWriter,
  fromDecimalInput,
  fromPercentText,
  idsOf,
  layoutTree,
  pickerTarget,
  timeFromValue,
  timeToValue,
  toPercentText,
  validate,
} from './model.ts'

const schema: ObjectSchema = {
  type: 'object',
  required: ['name'],
  properties: {
    name: { type: 'string', title: '名称', maxLength: 5 },
    note: { type: 'string', title: '说明', 'x-zeokeel-type': 'longtext' },
    amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', pattern: '^-?\\d+(\\.\\d+)?$' },
    stage: {
      type: 'string',
      title: '阶段',
      oneOf: [
        { const: 'a', title: 'A' },
        { const: 'b', title: 'B' },
      ],
    },
    vip: { type: 'boolean', title: 'VIP' },
    owner: { type: 'string', format: 'uuid', title: '负责人', 'x-zeokeel-type': 'user' },
    customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
    body: { type: 'string', title: '正文', 'x-zeokeel-type': 'richtext' },
    code: { type: 'string', title: '编号', 'x-zeokeel-type': 'autonumber', readOnly: true },
  },
}

describe('controlKind', () => {
  it('按逻辑类型与 x-zeokeel-ui.widget 选择移动端控件', () => {
    const p = schema.properties ?? {}
    expect(controlKind(p.name ?? {})).toBe('input')
    expect(controlKind(p.note ?? {})).toBe('textarea')
    expect(controlKind(p.amount ?? {})).toBe('decimal')
    expect(controlKind(p.stage ?? {})).toBe('select')
    expect(controlKind(p.vip ?? {})).toBe('switch')
    expect(controlKind(p.owner ?? {})).toBe('picker')
    expect(controlKind(p.customer ?? {})).toBe('picker')
    expect(controlKind(p.body ?? {})).toBe('unsupported')
    expect(controlKind(p.code ?? {})).toBe('readonly')
    expect(controlKind({ type: 'string', 'x-zeokeel-ui': { widget: 'textarea' } })).toBe('textarea')
    expect(controlKind({ type: 'integer' })).toBe('integer')
    expect(controlKind({ type: 'string', format: 'date' })).toBe('date')
    expect(controlKind({ type: 'string', format: 'date-time' })).toBe('datetime')
    expect(controlKind({ type: 'string', format: 'time' })).toBe('time')
    expect(controlKind({ type: 'number', 'x-zeokeel-type': 'percent' })).toBe('percent')
    expect(controlKind({ type: 'object' })).toBe('json')
    expect(controlKind({ type: 'array', 'x-zeokeel-type': 'multifile' })).toBe('file')
    expect(controlKind({ type: 'array', 'x-zeokeel-type': 'multienum' })).toBe('multiselect')
  })
  it('设备控件（ADR-098）：扫码用于文本与关联，定位用于 json，拍照用于附件', () => {
    const scan = { 'x-zeokeel-ui': { widget: 'scan' } }
    expect(controlKind({ type: 'string', ...scan })).toBe('scan')
    expect(controlKind({ type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'asset' }, ...scan })).toBe('scan')
    expect(controlKind({ type: 'object', 'x-zeokeel-type': 'json', 'x-zeokeel-ui': { widget: 'location' } })).toBe(
      'location',
    )
    expect(controlKind({ type: 'string', 'x-zeokeel-type': 'file', 'x-zeokeel-ui': { widget: 'camera' } })).toBe(
      'camera',
    )
    expect(controlKind({ type: 'array', 'x-zeokeel-type': 'multifile', 'x-zeokeel-ui': { widget: 'camera' } })).toBe(
      'camera',
    )
    // 类型不匹配时取默认控件
    expect(controlKind({ type: 'integer', ...scan })).toBe('integer')
  })
})

describe('layoutTree', () => {
  const ajv = createAjv()
  const ui = {
    type: 'VerticalLayout',
    elements: [
      { type: 'Control', scope: '#/properties/name' },
      {
        type: 'HorizontalLayout',
        elements: [
          { type: 'Control', scope: '#/properties/amount', label: '金额（元）' },
          {
            type: 'Control',
            scope: '#/properties/stage',
            rule: { effect: 'DISABLE', condition: { scope: '#/properties/vip', schema: { const: true } } },
          },
        ],
      },
      {
        type: 'Group',
        label: '更多',
        elements: [{ type: 'Control', scope: '#/properties/note' }],
        rule: { effect: 'SHOW', condition: { scope: '#/properties/vip', schema: { const: true } } },
      },
      {
        type: 'Categorization',
        elements: [
          { type: 'Category', label: '甲', elements: [{ type: 'Label', text: '提示' }] },
          { type: 'Category', label: '乙', elements: [{ type: 'Control', scope: '#/properties/code' }] },
        ],
      },
      {
        type: 'Control',
        scope: '#/properties/owner',
        rule: {
          effect: 'HIDE',
          condition: { scope: '#', validate: (c: { fullData: { vip?: boolean } }) => !!c.fullData.vip },
        },
      },
    ],
  }

  it('规则按数据求值：隐藏的元素不出现，禁用向下传递为只读', () => {
    const off = layoutTree(ui, schema, { vip: false }, ajv)
    expect(off).toEqual([
      { kind: 'control', name: 'name', label: '名称', required: true, readOnly: false, control: 'input' },
      { kind: 'control', name: 'amount', label: '金额（元）', required: false, readOnly: false, control: 'decimal' },
      { kind: 'control', name: 'stage', label: '阶段', required: false, readOnly: false, control: 'select' },
      {
        kind: 'tabs',
        tabs: [
          { label: '甲', children: [{ kind: 'label', text: '提示' }] },
          {
            label: '乙',
            children: [
              { kind: 'control', name: 'code', label: '编号', required: false, readOnly: true, control: 'readonly' },
            ],
          },
        ],
      },
      { kind: 'control', name: 'owner', label: '负责人', required: false, readOnly: false, control: 'picker' },
    ])
    const on = layoutTree(ui, schema, { vip: true }, ajv)
    expect(on.find((n) => n.kind === 'control' && n.name === 'stage')).toMatchObject({ readOnly: true })
    expect(on.find((n) => n.kind === 'group')).toMatchObject({
      label: '更多',
      children: [{ kind: 'control', name: 'note' }],
    })
    expect(on.some((n) => n.kind === 'control' && n.name === 'owner')).toBe(false)
  })

  it('未知元素类型与 scope 指向不存在的字段时忽略', () => {
    expect(
      layoutTree(
        { type: 'VerticalLayout', elements: [{ type: 'Foo' }, { type: 'Control', scope: '#/properties/zzz' }] },
        schema,
        {},
        ajv,
      ),
    ).toEqual([])
  })
})

describe('校验与错误', () => {
  const ajv = createAjv()
  it('JSON Schema 校验：required 映射到缺失字段，其余映射到 instancePath', () => {
    const errs = validate(ajv, schema, { name: '123456' })
    const by = errorsByField(errs)
    expect(Object.keys(by)).toEqual(['name'])
    const missing = errorsByField(validate(ajv, schema, {}))
    expect(Object.keys(missing)).toEqual(['name'])
  })
  it('按提交的样子校验：空值（编辑时记录里的 null、清空的 ""）等同未填，系统字段不参与', () => {
    expect(validate(ajv, schema, { name: 'ok', id: 'r1', row_version: 3, note: null })).toEqual([])
    expect(Object.keys(errorsByField(validate(ajv, schema, { name: '' })))).toEqual(['name'])
  })
  it('对象级错误（instancePath 为空）归到 "" 键', () => {
    expect(
      errorsByField([{ instancePath: '', message: '总额不符', keyword: 'x', schemaPath: '', params: {} }]),
    ).toEqual({
      '': ['总额不符'],
    })
  })
})

describe('值转换', () => {
  it('decimal / money 是十进制字符串', () => {
    expect(fromDecimalInput(' 0012.50 ')).toBe('12.50')
    expect(fromDecimalInput('')).toBeUndefined()
    expect(fromDecimalInput('1e3')).toBe('1e3')
  })
  it('percent：0–1 ↔ 百分数文本', () => {
    expect(toPercentText(0.125)).toBe('12.5')
    expect(fromPercentText('12.5')).toBe(0.125)
    expect(fromPercentText('')).toBeUndefined()
  })
  it('date 按本地日期，datetime 为 RFC 3339 UTC', () => {
    const d = dateFromValue('date', '2026-03-04')
    expect(d?.getFullYear()).toBe(2026)
    expect(d?.getMonth()).toBe(2)
    expect(d?.getDate()).toBe(4)
    expect(dateToValue('date', new Date(2026, 2, 4, 23, 59))).toBe('2026-03-04')
    expect(dateToValue('datetime', new Date('2026-03-04T01:02:03Z'))).toBe('2026-03-04T01:02:03.000Z')
    expect(dateFromValue('datetime', 'bad')).toBeUndefined()
  })
  it('time：HH:MM:SS ↔ 选择器的列值', () => {
    expect(timeFromValue('08:05:00')).toEqual(['08', '05', '00'])
    expect(timeFromValue('x')).toEqual(['00', '00', '00'])
    expect(timeToValue(['8', '5', '0'])).toBe('08:05:00')
  })
})

describe('pickerTarget', () => {
  it('人员、部门、记录选择；数组为多选', () => {
    expect(pickerTarget({ type: 'string', 'x-zeokeel-type': 'user' })).toEqual({ kind: 'user', multiple: false })
    expect(pickerTarget({ type: 'array', 'x-zeokeel-type': 'multiuser' })).toEqual({ kind: 'user', multiple: true })
    expect(pickerTarget({ type: 'string', 'x-zeokeel-type': 'department' })).toEqual({
      kind: 'department',
      multiple: false,
    })
    expect(
      pickerTarget({ type: 'array', 'x-zeokeel-type': 'multiref', items: { 'x-zeokeel-ref': { object: 'tag' } } }),
    ).toEqual({ kind: 'record', multiple: true, target: { object: 'tag' } })
    expect(pickerTarget({ type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'c', app: 'x' } })).toEqual({
      kind: 'record',
      multiple: false,
      target: { object: 'c', app: 'x' },
    })
    expect(pickerTarget({ type: 'string' })).toBeUndefined()
  })
  it('idsOf：单值与数组统一为 ID 列表', () => {
    expect(idsOf(undefined)).toEqual([])
    expect(idsOf('a')).toEqual(['a'])
    expect(idsOf(['a', 'b'])).toEqual(['a', 'b'])
  })
})

describe('fieldWriter：异步控件回写不使用旧快照', () => {
  it('先填 A，上传开始时的旧回调稍后写回 B：A 仍在', () => {
    let parent: Record<string, unknown> = {}
    const latest = { current: parent }
    const write = fieldWriter(latest, (d) => {
      parent = d
    })
    write('name', '商机A')
    // 父组件重新渲染：ref 指向新 data
    latest.current = parent
    write('file', 'f1')
    expect(parent).toEqual({ name: '商机A', file: 'f1' })
  })

  it('父组件尚未重新渲染时连续两次回写也不丢值；undefined 删除字段', () => {
    let parent: Record<string, unknown> = { x: 1 }
    const write = fieldWriter({ current: parent }, (d) => {
      parent = d
    })
    write('a', 1)
    write('b', 2)
    write('x', undefined)
    expect(parent).toEqual({ a: 1, b: 2 })
  })
})

describe('controlNames（布局节点中的字段，用于页签错误计数）', () => {
  it('递归收集分组与页签中的字段', () => {
    const c = (name: string) => ({
      kind: 'control' as const,
      name,
      label: name,
      required: false,
      readOnly: false,
      control: 'input' as const,
    })
    expect(
      controlNames([
        c('a'),
        { kind: 'group', label: 'g', children: [c('b')] },
        { kind: 'tabs', tabs: [{ label: 't', children: [c('c')] }] },
        { kind: 'label', text: 'x' },
      ]),
    ).toEqual(['a', 'b', 'c'])
  })
})

describe('组成明细（ADR-060）', () => {
  it('layoutTree：带 x-zeokeel-composition 的数组为明细卡片列表', () => {
    const s = {
      type: 'object' as const,
      properties: {
        lines: { type: 'array', title: '明细', items: { type: 'object' }, 'x-zeokeel-composition': { name: 'lines' } },
      },
    }
    const tree = layoutTree({ type: 'Control', scope: '#/properties/lines' }, s, {}, createAjv())
    expect(tree).toEqual([
      { kind: 'control', name: 'lines', label: '明细', required: false, readOnly: false, control: 'subtable' },
    ])
  })
})

describe('errorsByField：明细中的错误归到明细字段', () => {
  it('/lines/2 的必填与 /lines/2/qty 都归到 lines', () => {
    const e = (instancePath: string, keyword = 'x', params = {}) => ({
      instancePath,
      keyword,
      params,
      schemaPath: '',
      message: 'm',
    })
    expect(
      errorsByField([
        e('/lines/2', 'required', { missingProperty: 'product' }),
        e('/lines/2/qty'),
        e('', 'required', { missingProperty: 'name' }),
      ]),
    ).toEqual({
      lines: ['m', 'm'],
      name: ['m'],
    })
  })
})
