// 提交前的 JSON Schema 校验（规格第 12.3.3 节）：表单按 ajv 错误（必填、pattern、长度、范围等）拦截提交，不必等后端报错。
import type { ErrorObject } from 'ajv'
import type { Ajv } from './ajv.ts'
import { ajvMessage, type Translate } from './messages.ts'

type Schema = { properties?: Record<string, unknown> } & Record<string, unknown>

const empty = (v: unknown) => v === undefined || v === null || v === ''

// 同一个 schema 对象只编译一次（表单每次渲染都会校验）
const compiled = new WeakMap<Ajv, WeakMap<object, ReturnType<Ajv['compile']>>>()

function compile(ajv: Ajv, schema: Schema) {
  let m = compiled.get(ajv)
  if (!m) {
    m = new WeakMap()
    compiled.set(ajv, m)
  }
  let fn = m.get(schema)
  if (!fn) {
    fn = ajv.compile(schema)
    m.set(schema, fn)
  }
  return fn
}

/**
 * schemaErrors：按提交的样子校验表单数据：只看 schema 中的字段，空值（null、''）等同未填（与 createArgs / updateArgs 一致）。
 * required 错误的 instancePath 改为 /<缺失字段>，便于按字段显示；给出 t 时 message 为当前语言（见 ajvMessage）。
 */
export function schemaErrors(ajv: Ajv, schema: Schema, data: Record<string, unknown>, t?: Translate): ErrorObject[] {
  const props = schema.properties ?? {}
  const payload: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(data)) if (Object.hasOwn(props, k) && !empty(v)) payload[k] = v
  const fn = compile(ajv, schema)
  if (fn(payload)) return []
  return (fn.errors ?? []).map((e) => {
    const missing = e.keyword === 'required' ? (e.params as { missingProperty?: string }).missingProperty : undefined
    const out: ErrorObject = missing ? { ...e, instancePath: `${e.instancePath}/${missing}` } : { ...e }
    if (t) out.message = ajvMessage(e, t)
    return out
  })
}

/** missingRequired：schema.required 中尚未填写的字段（空值判断与 schemaErrors 一致），按 required 顺序。 */
export function missingRequired(schema: Schema, data: Record<string, unknown>): string[] {
  const props = schema.properties ?? {}
  const req = Array.isArray(schema.required) ? (schema.required as unknown[]) : []
  return req.filter((k): k is string => typeof k === 'string' && Object.hasOwn(props, k) && empty(data[k]))
}
