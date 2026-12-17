// 对象与字段建模（规格第 5.5 节）：逻辑类型、约束、校验规则。编辑操作直接修改 yaml Document。
import type { ObjectResource, ObjectTypes } from '@zeokeel/schema-types'
import { isMap, isScalar, isSeq, type YAMLMap, type YAMLSeq } from 'yaml'
import { checkName } from './names.ts'
import type { YamlDoc } from './source.ts'
import { getAt, moveKey, nodeAt, type Path, renameKey, setAt } from './yamledit.ts'

export type FieldSchema = ObjectTypes.Schema1
export type ValidationRule = ObjectTypes.ValidationRule

/** 第 5.5.4 节的全部逻辑类型。 */
export const LOGICAL_TYPES = [
  'text',
  'longtext',
  'richtext',
  'integer',
  'decimal',
  'money',
  'percent',
  'boolean',
  'date',
  'datetime',
  'time',
  'enum',
  'multienum',
  'user',
  'multiuser',
  'department',
  'ref',
  'multiref',
  'file',
  'multifile',
  'email',
  'phone',
  'url',
  'json',
  'autonumber',
] as const
export type LogicalType = (typeof LOGICAL_TYPES)[number]

const isLogical = (s: unknown): s is LogicalType => (LOGICAL_TYPES as readonly unknown[]).includes(s)

const PROPS: Path = ['spec', 'schema', 'properties']
const REQUIRED: Path = ['spec', 'schema', 'required']
const fieldPath = (name: string): Path => [...PROPS, name]

/** inferType 按第 5.5.4 节的推断规则推出逻辑类型；无法推断时返回 undefined。 */
export function inferType(f: FieldSchema): LogicalType | undefined {
  switch (f.type) {
    case 'string':
      switch (f.format) {
        case 'date':
          return 'date'
        case 'date-time':
          return 'datetime'
        case 'time':
          return 'time'
        case 'email':
          return 'email'
        case 'uri':
          return 'url'
        case 'uuid':
          return f['x-zeokeel-ref'] ? 'ref' : undefined
      }
      return f.oneOf || f.enum ? 'enum' : 'text'
    case 'integer':
      return 'integer'
    case 'number':
      return 'decimal'
    case 'boolean':
      return 'boolean'
    case 'object':
      return 'json'
    default:
      return undefined
  }
}

/** logicalType：显式的 x-zeokeel-type 优先，否则推断。 */
export function logicalType(f: FieldSchema): LogicalType | undefined {
  const t = f['x-zeokeel-type']
  return isLogical(t) ? t : inferType(f)
}

const UUID = { type: 'string', format: 'uuid' } as const
const OPTION = [{ const: 'option1', title: '选项 1' }]

/** baseSchema 返回逻辑类型的基础关键字（能推断的类型不写 x-zeokeel-type）。 */
export function baseSchema(t: LogicalType): FieldSchema {
  switch (t) {
    case 'text':
      return { type: 'string' }
    case 'longtext':
    case 'richtext':
    case 'phone':
      return { type: 'string', 'x-zeokeel-type': t }
    case 'integer':
      return { type: 'integer' }
    case 'decimal':
      return { type: 'string', 'x-zeokeel-type': 'decimal', 'x-zeokeel-precision': 18, 'x-zeokeel-scale': 6 }
    case 'money':
      return { type: 'string', 'x-zeokeel-type': 'money', 'x-zeokeel-precision': 18, 'x-zeokeel-scale': 2 }
    case 'percent':
      return { type: 'number', 'x-zeokeel-type': 'percent', minimum: 0, maximum: 1 }
    case 'boolean':
      return { type: 'boolean' }
    case 'date':
      return { type: 'string', format: 'date' }
    case 'datetime':
      return { type: 'string', format: 'date-time' }
    case 'time':
      return { type: 'string', format: 'time' }
    case 'email':
      return { type: 'string', format: 'email' }
    case 'url':
      return { type: 'string', format: 'uri' }
    case 'enum':
      return { type: 'string', oneOf: OPTION.map((o) => ({ ...o })) }
    case 'multienum':
      return {
        type: 'array',
        'x-zeokeel-type': 'multienum',
        items: { type: 'string', oneOf: OPTION.map((o) => ({ ...o })) },
      }
    case 'user':
    case 'department':
    case 'file':
      return { ...UUID, 'x-zeokeel-type': t }
    case 'multiuser':
    case 'multifile':
      return { type: 'array', 'x-zeokeel-type': t, items: { ...UUID } }
    case 'ref':
      return { ...UUID, 'x-zeokeel-ref': { object: '' } }
    case 'multiref':
      return { type: 'array', 'x-zeokeel-type': 'multiref', items: { ...UUID }, 'x-zeokeel-ref': { object: '' } }
    case 'json':
      return { type: 'object' }
    case 'autonumber':
      return {
        type: 'string',
        readOnly: true,
        'x-zeokeel-type': 'autonumber',
        'x-zeokeel-autonumber': { format: '{seq:6}' },
      }
  }
}

// 与类型相关的关键字：切换类型时全部移除，再写入新类型的基础关键字。
const TYPE_KEYS = [
  'type',
  'format',
  'oneOf',
  'enum',
  'items',
  'x-zeokeel-type',
  'x-zeokeel-precision',
  'x-zeokeel-scale',
  'x-zeokeel-ref',
  'x-zeokeel-file',
  'x-zeokeel-autonumber',
]
const STRING_C = ['minLength', 'maxLength', 'pattern']
const NUMBER_C = ['minimum', 'maximum', 'exclusiveMinimum', 'exclusiveMaximum', 'multipleOf']
const ARRAY_C = ['minItems', 'maxItems', 'uniqueItems']
export const ALL_CONSTRAINTS = [...STRING_C, ...NUMBER_C, ...ARRAY_C]

/** allowedConstraints 返回该逻辑类型可用的 JSON Schema 约束关键字（第 5.5.2 节）。 */
export function allowedConstraints(t: LogicalType | undefined): string[] {
  switch (t) {
    case 'text':
    case 'longtext':
    case 'phone':
    case 'email':
    case 'url':
      return STRING_C
    case 'integer':
    case 'percent':
      return NUMBER_C
    case 'decimal':
    case 'money':
      return []
    case 'multienum':
    case 'multiuser':
    case 'multiref':
    case 'multifile':
      return ARRAY_C
    default:
      return []
  }
}

export interface FieldInfo {
  name: string
  title: string
  type: LogicalType | undefined
  required: boolean
  readOnly: boolean
  id?: string
  /** ref / multiref 的目标对象。 */
  ref?: string
  refApp?: string
  computed?: 'formula' | 'rollup' | 'autonumber'
  schema: FieldSchema
}

/** fieldsOf 按声明顺序列出对象的字段。 */
export function fieldsOf(obj: ObjectResource | undefined): FieldInfo[] {
  const schema = obj?.spec?.schema
  const props = schema?.properties ?? {}
  const required = new Set(schema?.required ?? [])
  return Object.entries(props).flatMap(([name, s]) => {
    if (!s) return []
    const t = logicalType(s)
    const info: FieldInfo = {
      name,
      title: s.title ?? name,
      type: t,
      required: required.has(name),
      readOnly: s.readOnly === true,
      schema: s,
    }
    if (s['x-zeokeel-id']) info.id = s['x-zeokeel-id']
    const ref = s['x-zeokeel-ref']
    if (ref?.object) info.ref = ref.object
    if (ref?.app) info.refApp = ref.app
    if (s['x-zeokeel-formula']) info.computed = 'formula'
    else if (s['x-zeokeel-rollup']) info.computed = 'rollup'
    else if (t === 'autonumber') info.computed = 'autonumber'
    return [info]
  })
}

function fieldNames(doc: YamlDoc): string[] {
  const m = nodeAt(doc, PROPS)
  return isMap(m) ? (m as YAMLMap).items.map((p) => String(isScalar(p.key) ? p.key.value : p.key)) : []
}

function assertFieldName(doc: YamlDoc, name: string): void {
  const err = checkName('field', name)
  if (err === 'format') throw new Error(`字段名 ${name} 不符合 api_name 规则`)
  if (err === 'reserved') throw new Error(`字段名 ${name} 是保留名`)
  if (fieldNames(doc).includes(name)) throw new Error(`字段 ${name} 已存在`)
}

/** addField 追加字段（类型的基础关键字 + title）。 */
export function addField(doc: YamlDoc, name: string, type: LogicalType, title: string): void {
  assertFieldName(doc, name)
  const { type: jt, ...rest } = baseSchema(type)
  setAt(doc, fieldPath(name), { type: jt, title, ...rest })
}

/** 修改序列中的字符串项（字段名列表）。 */
function mapStringSeq(doc: YamlDoc, path: Path, fn: (s: string) => string | undefined): void {
  const n = nodeAt(doc, path)
  if (!isSeq(n)) return
  const seq = n as YAMLSeq
  for (let i = seq.items.length - 1; i >= 0; i--) {
    const it = seq.items[i]
    const v = isScalar(it) ? it.value : it
    if (typeof v !== 'string') continue
    const next = fn(v)
    if (next === undefined) seq.items.splice(i, 1)
    else if (next !== v) {
      if (isScalar(it)) it.value = next
      else seq.items[i] = doc.createNode(next)
    }
  }
}

function forEachIndex(doc: YamlDoc, path: Path, fn: (i: number) => void): void {
  const n = nodeAt(doc, path)
  if (isSeq(n)) for (let i = 0; i < (n as YAMLSeq).items.length; i++) fn(i)
}

/** 对象内引用字段名的位置：required、titleField、状态机、索引、检索字段、流转 requiredFields、反向关系不涉及。 */
function rewriteFieldRefs(doc: YamlDoc, fn: (s: string) => string | undefined): void {
  mapStringSeq(doc, REQUIRED, fn)
  mapStringSeq(doc, ['spec', 'search', 'fields'], fn)
  mapStringSeq(doc, ['spec', 'bi', 'includeSensitive'], fn)
  forEachIndex(doc, ['spec', 'indexes'], (i) => mapStringSeq(doc, ['spec', 'indexes', i, 'fields'], fn))
  forEachIndex(doc, ['spec', 'stateMachine', 'transitions'], (i) =>
    mapStringSeq(doc, ['spec', 'stateMachine', 'transitions', i, 'requiredFields'], fn),
  )
  for (const p of [
    ['spec', 'titleField'],
    ['spec', 'stateMachine', 'field'],
  ]) {
    const v = getAt(doc, p)
    if (typeof v === 'string') {
      const next = fn(v)
      if (next !== undefined && next !== v) setAt(doc, p, next)
    }
  }
}

/** removeField 删除字段，并从 required、索引、检索字段、流转 requiredFields 中移除。 */
export function removeField(doc: YamlDoc, name: string): void {
  setAt(doc, fieldPath(name), undefined)
  rewriteFieldRefs(doc, (s) => (s === name ? undefined : s))
  // 删除后为空的索引一并删除
  const idx = nodeAt(doc, ['spec', 'indexes'])
  if (isSeq(idx)) {
    const seq = idx as YAMLSeq
    for (let i = seq.items.length - 1; i >= 0; i--) {
      const f = getAt(doc, ['spec', 'indexes', i, 'fields'])
      if (Array.isArray(f) && f.length === 0) seq.items.splice(i, 1)
    }
  }
  pruneEmpty(doc, REQUIRED)
}

/** renameField 原位改名（稳定 ID 不变，第 5.3.1 节），同时更新对象内引用该字段的位置。 */
export function renameField(doc: YamlDoc, from: string, to: string): void {
  if (from === to) return
  assertFieldName(doc, to)
  renameKey(doc, PROPS, from, to)
  rewriteFieldRefs(doc, (s) => (s === from ? to : s))
}

/** setFieldType 切换逻辑类型：移除旧的类型关键字与不再适用的约束，写入新类型的基础关键字。 */
export function setFieldType(doc: YamlDoc, name: string, t: LogicalType): void {
  const p = fieldPath(name)
  const cur = getAt(doc, p) as FieldSchema | undefined
  if (!cur) return
  const allowed = new Set(allowedConstraints(t))
  for (const k of TYPE_KEYS) setAt(doc, [...p, k], undefined)
  for (const k of ALL_CONSTRAINTS) if (!allowed.has(k)) setAt(doc, [...p, k], undefined)
  if (t !== 'autonumber' && !cur['x-zeokeel-formula'] && !cur['x-zeokeel-rollup'])
    setAt(doc, [...p, 'readOnly'], undefined)
  const base = baseSchema(t)
  const m = nodeAt(doc, p) as YAMLMap
  // type 放在最前面，其余追加
  if (base.type) {
    m.items.unshift(doc.createPair('type', base.type))
  }
  for (const [k, v] of Object.entries(base)) {
    if (k === 'type') continue
    setAt(doc, [...p, k], v)
  }
}

function pruneEmpty(doc: YamlDoc, path: Path): void {
  const v = getAt(doc, path)
  if (Array.isArray(v) && v.length === 0) setAt(doc, path, undefined)
}

/** setRequired 把字段加入 / 移出对象级 required。 */
export function setRequired(doc: YamlDoc, name: string, on: boolean): void {
  const cur = (getAt(doc, REQUIRED) as string[] | undefined) ?? []
  if (on) {
    if (cur.includes(name)) return
    const n = nodeAt(doc, REQUIRED)
    if (isSeq(n)) (n as YAMLSeq).items.push(doc.createNode(name))
    else setAt(doc, REQUIRED, [name])
  } else {
    mapStringSeq(doc, REQUIRED, (s) => (s === name ? undefined : s))
    pruneEmpty(doc, REQUIRED)
  }
}

/** setFieldProp 设置字段的一个关键字；value 为 undefined、空字符串时删除。 */
export function setFieldProp(doc: YamlDoc, name: string, key: string, value: unknown): void {
  setAt(doc, [...fieldPath(name), key], value === '' ? undefined : value)
}

/** moveField 调整字段顺序（字段顺序决定默认表单与默认列表的列顺序，第 5.10、5.11 节）。 */
export function moveField(doc: YamlDoc, name: string, delta: number): void {
  moveKey(doc, PROPS, name, delta)
}

export interface EnumOption {
  value: string
  title: string
}

/** enumOptions 读取 oneOf（或 enum）形式的选项。 */
export function enumOptions(f: FieldSchema | undefined): EnumOption[] {
  if (!f) return []
  if (f.oneOf) return f.oneOf.map((o) => ({ value: String(o.const), title: o.title ?? String(o.const) }))
  if (f.enum) return f.enum.map((v) => ({ value: String(v), title: String(v) }))
  if (f.items) return enumOptions(f.items)
  return []
}

/** setEnumOptions 以 oneOf 形式写入选项（需要显示名时必须用 oneOf，第 5.5.2 节）；enum 键随之删除。 */
export function setEnumOptions(doc: YamlDoc, schemaPath: Path, options: readonly EnumOption[]): void {
  setAt(doc, [...schemaPath, 'enum'], undefined)
  const seq = doc.createNode(options.map((o) => ({ const: o.value, title: o.title }))) as YAMLSeq
  for (const it of seq.items) if (isMap(it)) (it as YAMLMap).flow = true
  setAt(doc, [...schemaPath, 'oneOf'], seq)
}

/** setValidations 写入 x-zeokeel-validations（对象级：['spec','schema']；字段级：字段路径）；空列表删除键。 */
export function setValidations(doc: YamlDoc, schemaPath: Path, rules: readonly ValidationRule[]): void {
  const clean = rules.map((r) => Object.fromEntries(Object.entries(r).filter(([, v]) => v !== undefined && v !== '')))
  setAt(doc, [...schemaPath, 'x-zeokeel-validations'], clean.length ? clean : undefined)
}

/** newObject 生成一个新对象资源：一个必填的名称字段作为 titleField。 */
export function newObject(apiVersion: string, name: string, title: string): ObjectResource {
  return {
    apiVersion: apiVersion as ObjectResource['apiVersion'],
    kind: 'Object',
    metadata: { name, title },
    spec: {
      titleField: 'name',
      schema: {
        $schema: 'https://json-schema.org/draft/2020-12/schema',
        type: 'object',
        required: ['name'],
        properties: { name: { type: 'string', title: '名称', maxLength: 200 } },
      },
    },
  }
}

export { fieldPath, PROPS as FIELDS_PATH }
